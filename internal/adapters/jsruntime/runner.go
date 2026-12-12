// Package jsruntime runs user JavaScript in a sandbox: QuickJS-NG compiled to WebAssembly
// (engine/engine.c, built by engine/build.sh) and run by wazero. Every run gets a fresh
// instance of the engine, with no files, network, environment or arguments: only the
// time, random numbers, a console and the host calls its job answers. Limits bound its
// memory, time, output and host calls, and the instance is thrown away after each run.
//
// Scripts run as bytecode the engine made of them: the prelude once, at start, and each
// job's code the first time it comes, then kept by its hash. Parsing is the slow part of
// a short run.
package jsruntime

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/metrics/redkit"
	"github.com/lein3000zzz/the-watchers/pkg/observability/tracing"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/lru"
)

//go:embed engine/engine.wasm
var engineWasm []byte

const (
	tracerName = "github.com/lein3000zzz/polythought-go/internal/adapters/jsruntime"
	opRun      = "jsruntime.Run"

	// MaxMemory is the most a run's memory limit may be; more is lowered to it.
	MaxMemory = 1 << 30

	// What JavaScript may take of the engine's C stack, 4 MiB (engine/build.sh), before a
	// call too deep is a RangeError it can catch: about 3,000 calls deep. What binds is not
	// that stack but wazero's own, which each call takes far more of, more on amd64 than
	// arm64: there, about 2 MiB of this ran it out, a crash rather than the error. Half
	// that leaves room for whatever a call does.
	jsStack = 1 << 20

	// overhead is what an instance takes outside its memory limit: the stack, the
	// engine's data, and the source and input the host writes in.
	overhead = 64 << 20

	maxLogs     = 100
	maxLogBytes = 2000
	maxReport   = 64 << 10 // bytes of an error report read back

	bytecodeCacheSize = 256 // scripts
)

// DefaultLimits are the limits without Config.Limits.
var DefaultLimits = ports.CodeLimits{Memory: 64 << 20, Time: 5 * time.Second, Output: 1 << 20, HostCalls: 100}

// What the engine's run returns, as engine.c numbers it.
const (
	runOK = iota
	runThrew
	runOutOfMemory
	runOutOfTime
	runNoEntry
	runPending
	runPreludeFailed
)

var _ ports.CodeRunner = (*Runner)(nil)

type Runner struct {
	rt       wazero.Runtime
	engine   wazero.CompiledModule
	slots    chan struct{}
	prelude  []byte                       // bytecode
	bytecode *lru.Cache[[32]byte, []byte] // of job code, by the source's SHA-256
	compiles atomic.Int64                 // scripts compiled, for tests
	limits   func() ports.CodeLimits
	kit      *redkit.Kit
	scope    tracing.Scope
	shares   Shares
}

type Config struct {
	// Concurrency is how many runs may go at once; more wait their turn. Zero means one
	// per CPU.
	Concurrency int

	// Prelude runs before every job's code, in the same instance: the host's own
	// script, such as the SDK. Its allocations count against the job's memory.
	Prelude string

	// Limits are the most a run may use, and what it gets when its job sets no limit;
	// a job may ask for less. Asked before every run, so changes apply at once. Nil, or
	// a limit at zero, means DefaultLimits.
	Limits func() ports.CodeLimits
}

// New compiles the engine, which takes a moment, once for every run to come.
func New(ctx context.Context, util *observability.Utility, cfg Config) (*Runner, error) {
	kit, err := redkit.Register(redkit.Params{
		Manager:   util.MetricsManager,
		Logger:    util.Logger.With("component", "jsruntime"),
		Subsystem: "jsruntime",
		Buckets:   redkit.MediumLongBuckets,
		Component: "code run",
	})
	if err != nil {
		return nil, fmt.Errorf("jsruntime: register metrics: %w", err)
	}

	rt := newRuntime(ctx)

	r, err := newRunner(ctx, rt, cfg)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}

	r.kit = kit
	r.scope = tracing.Scope{Manager: util.TracerManager, TracerName: tracerName}

	return r, nil
}

// creating makes runtimes one at a time: wazero caches its version in a variable,
// unguarded, the first time one is made, so two made at once race on it.
var creating sync.Mutex

func newRuntime(ctx context.Context) wazero.Runtime {
	creating.Lock()
	defer creating.Unlock()

	return wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages((MaxMemory+overhead)/65536))
}

func newRunner(ctx context.Context, rt wazero.Runtime, cfg Config) (*Runner, error) {
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return nil, fmt.Errorf("jsruntime: wasi: %w", err)
	}

	_, err := rt.NewHostModuleBuilder("polythought").
		NewFunctionBuilder().WithFunc(hostCall).Export("host_call").
		NewFunctionBuilder().WithFunc(hostRead).Export("host_read").
		NewFunctionBuilder().WithFunc(interrupted).Export("interrupted").
		NewFunctionBuilder().WithFunc(hostLog).Export("log").
		Instantiate(ctx)
	if err != nil {
		return nil, fmt.Errorf("jsruntime: host functions: %w", err)
	}

	engine, err := rt.CompileModule(ctx, engineWasm)
	if err != nil {
		return nil, fmt.Errorf("jsruntime: compile the engine: %w", err)
	}

	n := cfg.Concurrency
	if n <= 0 {
		n = runtime.NumCPU()
	}

	limits := cfg.Limits
	if limits == nil {
		limits = func() ports.CodeLimits { return DefaultLimits }
	}

	r := &Runner{
		rt: rt, engine: engine, slots: make(chan struct{}, n), limits: limits,
		bytecode: lru.New[[32]byte, []byte](bytecodeCacheSize),
	}

	if cfg.Prelude != "" {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()

		st := &state{limits: DefaultLimits}

		code, err := r.compile(ctx, cfg.Prelude, "prelude.js", st)
		if err == nil && code == nil {
			err = thrown(st.result)
		}

		if err != nil {
			return nil, fmt.Errorf("jsruntime: the prelude does not compile: %v", err) //nolint:errorlint // ours, not code's
		}

		r.prelude = code
	}

	return r, nil
}

// Close releases the engine. Runs still going end.
func (r *Runner) Close(ctx context.Context) error {
	return r.rt.Close(ctx)
}

func (r *Runner) Run(ctx context.Context, job ports.CodeJob) (res ports.CodeResult, err error) {
	done := r.kit.Start(ctx, opRun)

	defer func() {
		var codeErr *domain.CodeError
		done(err == nil || errors.As(err, &codeErr)) // the code failing is not the runner failing
	}()

	return tracing.InScope(ctx, r.scope, opRun, func(ctx context.Context, span trace.Span) (ports.CodeResult, error) {
		res, err := r.run(ctx, job)

		span.SetAttributes(attribute.Int("code.size", len(job.Source)), attribute.Int("code.host_calls", res.HostCalls))

		var codeErr *domain.CodeError
		if errors.As(err, &codeErr) {
			span.SetAttributes(attribute.String("code.failure", string(codeErr.Kind)))
		}

		return res, err
	})
}

// Shares keeps each owner of code to their share of the slots there are, half of them and
// one at least, so one cannot keep everyone else's code waiting (R12). The zero value is
// ready.
type Shares struct {
	mu      sync.Mutex
	running map[domain.UserID]int // runs going, by owner
	freed   chan struct{}         // closed as a run ends, then a new one
}

// Take waits until owner runs fewer than their share of slots, and counts this run; the
// func ends it. Code nobody owns shares nothing.
func (s *Shares) Take(ctx context.Context, owner domain.UserID, slots int) (func(), error) {
	if owner == "" {
		return func() {}, nil
	}

	most := max(1, slots/2)

	for {
		s.mu.Lock()
		if s.running == nil {
			s.running = map[domain.UserID]int{}
		}

		if s.running[owner] < most {
			s.running[owner]++
			s.mu.Unlock()

			return func() {
				s.mu.Lock()
				if s.running[owner]--; s.running[owner] <= 0 {
					delete(s.running, owner)
				}

				freed := s.freed
				s.freed = nil
				s.mu.Unlock()

				if freed != nil {
					close(freed)
				}
			}, nil
		}

		if s.freed == nil {
			s.freed = make(chan struct{})
		}

		wait := s.freed
		s.mu.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// entryName is what an entry may be: a name, or a path of names like exports.run, which
// the engine evaluates to find it.
var entryName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)

func (r *Runner) run(ctx context.Context, job ports.CodeJob) (ports.CodeResult, error) {
	if !entryName.MatchString(job.Entry) {
		return ports.CodeResult{}, fmt.Errorf("jsruntime: entry %q is not a name or a path of names", job.Entry)
	}

	limits := Bound(job.Limits, r.limits())

	// No owner holds more than their share of the slots, so one cannot keep everyone
	// else's code waiting (R12); then a slot of the runner's.
	share, err := r.shares.Take(ctx, ports.CodeOwner(ctx), cap(r.slots))
	if err != nil {
		return ports.CodeResult{}, err
	}
	defer share()

	select {
	case r.slots <- struct{}{}:
	case <-ctx.Done():
		return ports.CodeResult{}, ctx.Err()
	}
	defer func() { <-r.slots }()

	// The time limit starts once the run has its slot.
	runCtx, cancel := context.WithTimeout(ctx, limits.Time)
	defer cancel()

	st := &state{host: job.Host, limits: limits}

	code, err := r.code(runCtx, job.Source, st)
	if err == nil && code != nil {
		err = r.call(context.WithValue(runCtx, stateKey{}, st), job, st, code)
	}

	res := ports.CodeResult{Logs: st.logs, HostCalls: st.calls}
	if st.droppedLogs > 0 {
		res.Logs = append(res.Logs, ports.CodeLog{Level: "info", Text: fmt.Sprintf("… and %d more lines, not kept", st.droppedLogs)})
	}

	switch {
	case ctx.Err() != nil:
		return res, ctx.Err() // the caller gave up: not the code's doing
	case st.status == runOutOfTime || runCtx.Err() != nil:
		return res, codeError(domain.CodeOutOfTime, "the code ran longer than the %s it may", limits.Time)
	case st.status == runOutOfMemory || st.noRoom:
		return res, codeError(domain.CodeOutOfMemory, "the code needed more than the %s of memory it may use", size(limits.Memory))
	case err != nil:
		return res, codeError(domain.CodeCrashed, "the code stopped the engine: %v", err)
	case st.tooManyCalls:
		return res, codeError(domain.CodeTooManyCalls, "the code asked for data more than the %d times it may", limits.HostCalls)
	}

	switch st.status {
	case runOK:
		if st.resultLen > limits.Output {
			return res, codeError(domain.CodeOutputTooBig, "the code returned %s, more than the %s it may", size(int64(st.resultLen)), size(int64(limits.Output)))
		}

		res.Output = st.result

		return res, nil
	case runThrew:
		return res, thrown(st.result)
	case runNoEntry:
		return res, codeError(domain.CodeNoEntry, "the code defines no function named %s", job.Entry)
	case runPending:
		return res, codeError(domain.CodeNeverSettled, "the code returned a promise that never settles: there are no timers or events to wait for")
	case runPreludeFailed:
		return res, fmt.Errorf("jsruntime: the prelude failed: %v", thrown(st.result)) //nolint:errorlint // the host's failure, not the code's
	default:
		return res, codeError(domain.CodeCrashed, "the engine answered %d", st.status)
	}
}

// code is the bytecode of source, made the first time it comes. Source that does not
// compile is nil, with what went wrong in st as a run would leave it.
func (r *Runner) code(ctx context.Context, source string, st *state) ([]byte, error) {
	key := sha256.Sum256([]byte(source))
	if code, ok := r.bytecode.Get(key); ok {
		return code, nil
	}

	code, err := r.compile(ctx, source, "code.js", st)
	if err == nil && code != nil {
		r.bytecode.Put(key, code)
	}

	return code, err
}

// compile makes bytecode of source in an instance of its own, named filename in stack
// traces. Source that does not compile is nil, with what went wrong in st.
func (r *Runner) compile(ctx context.Context, source, filename string, st *state) ([]byte, error) {
	r.compiles.Add(1)

	mod, err := r.instance(ctx, time.Time{})
	if err != nil {
		return nil, err
	}

	defer func() { _ = mod.Close(context.Background()) }()

	var ptrs [2]uint32

	for i, b := range [][]byte{[]byte(source), []byte(filename)} {
		if ptrs[i], err = place(ctx, mod, b); err != nil || ptrs[i] == 0 {
			st.noRoom = ptrs[i] == 0 && err == nil
			return nil, err
		}
	}

	out, err := mod.ExportedFunction("compile").Call(ctx,
		uint64(ptrs[0]), uint64(len(source)), uint64(ptrs[1]), uint64(min(st.limits.Memory, MaxMemory)), jsStack)
	if err != nil {
		return nil, err
	}

	st.status = uint32(out[0])

	if st.status != runOK {
		return nil, st.read(ctx, mod)
	}

	code, _, err := result(ctx, mod, MaxMemory)

	return code, err
}

// call runs the job's code in a fresh instance of the engine, leaving the outcome in st.
func (r *Runner) call(ctx context.Context, job ports.CodeJob, st *state, code []byte) error {
	mod, err := r.instance(ctx, job.Clock)
	if err != nil {
		return err
	}

	defer func() { _ = mod.Close(context.Background()) }()

	input := []byte(job.Input)
	if len(input) == 0 {
		input = []byte("null")
	}

	var ptrs [4]uint32

	for i, b := range [][]byte{r.prelude, code, []byte(job.Entry), input} {
		if ptrs[i], err = place(ctx, mod, b); err != nil || ptrs[i] == 0 {
			st.noRoom = ptrs[i] == 0 && err == nil
			return err
		}
	}

	out, err := mod.ExportedFunction("run").Call(ctx,
		uint64(ptrs[0]), uint64(len(r.prelude)), uint64(ptrs[1]), uint64(len(code)), uint64(ptrs[2]),
		uint64(ptrs[3]), uint64(len(input)), uint64(min(st.limits.Memory, MaxMemory)), jsStack)
	if err != nil {
		return err
	}

	st.status = uint32(out[0])

	return st.read(ctx, mod)
}

// instance is a fresh instance of the engine, for one compile or one run. Its time of
// day is the real one, or, for a backtest, starts at clock and goes on as the run does.
func (r *Runner) instance(ctx context.Context, clock time.Time) (api.Module, error) {
	cfg := wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions("_initialize").
		WithSysWalltime().
		WithSysNanotime().
		WithRandSource(rand.Reader)

	if !clock.IsZero() {
		cfg = cfg.WithWalltime(simulated(clock), sys.ClockResolution(time.Millisecond))
	}

	return r.rt.InstantiateModule(ctx, r.engine, cfg)
}

// simulated is a time of day that starts at clock and goes on as the real one does.
func simulated(clock time.Time) sys.Walltime {
	began := time.Now()

	return func() (int64, int32) {
		t := clock.Add(time.Since(began))

		return t.Unix(), int32(t.Nanosecond())
	}
}

// place copies b into the instance, with a NUL byte after it, and says where; 0 when
// there is no room.
func place(ctx context.Context, mod api.Module, b []byte) (uint32, error) {
	out, err := mod.ExportedFunction("alloc").Call(ctx, uint64(len(b)+1))
	if err != nil {
		return 0, err
	}

	ptr := uint32(out[0])
	if ptr == 0 {
		return 0, nil
	}

	if !mod.Memory().Write(ptr, b) || !mod.Memory().WriteByte(ptr+uint32(len(b)), 0) {
		return 0, errors.New("jsruntime: write outside the engine's memory")
	}

	return ptr, nil
}

type stateKey struct{}

// state is one run's, reached by the host functions through their context. They are
// called on the goroutine that runs the engine, one at a time.
type state struct {
	host   ports.CodeHost
	limits ports.CodeLimits

	calls        int
	tooManyCalls bool
	answer       []byte // the last host call's, until the engine reads it

	logs        []ports.CodeLog
	droppedLogs int

	status    uint32
	result    []byte
	resultLen int
	noRoom    bool // the source or input did not fit
}

// read copies the result out, unless it is too big to keep.
func (st *state) read(ctx context.Context, mod api.Module) error {
	most := maxReport
	if st.status == runOK {
		most = st.limits.Output
	}

	data, total, err := result(ctx, mod, most)
	st.resultLen = total

	if st.status == runOK && total > most {
		return err // too big to keep
	}

	st.result = data

	return err
}

// result copies out up to most bytes of what the engine kept, and says how long it is.
func result(ctx context.Context, mod api.Module, most int) ([]byte, int, error) {
	ptr, err := mod.ExportedFunction("result_ptr").Call(ctx)
	if err != nil {
		return nil, 0, err
	}

	n, err := mod.ExportedFunction("result_len").Call(ctx)
	if err != nil {
		return nil, 0, err
	}

	total := int(uint32(n[0]))

	b, ok := mod.Memory().Read(uint32(ptr[0]), uint32(min(total, most)))
	if !ok {
		return nil, total, errors.New("jsruntime: the result is outside the engine's memory")
	}

	return bytes.Clone(b), total, nil
}

func stateOf(ctx context.Context) *state {
	return ctx.Value(stateKey{}).(*state)
}

// hostCall answers __host(name, args): the answer's length, or -1 minus the length of
// an error message, for hostRead to copy in.
func hostCall(ctx context.Context, m api.Module, namePtr, nameLen, argsPtr, argsLen uint32) int32 {
	st := stateOf(ctx)
	st.answer = nil

	name, ok := m.Memory().Read(namePtr, nameLen)
	if !ok {
		return st.fail("a host call outside the engine's memory")
	}

	args, ok := m.Memory().Read(argsPtr, argsLen)
	if !ok {
		return st.fail("a host call outside the engine's memory")
	}

	st.calls++

	switch {
	case st.host == nil:
		return st.fail(fmt.Sprintf("%s: this code cannot ask for data", name))
	case st.calls > st.limits.HostCalls:
		st.tooManyCalls = true
		return st.fail(fmt.Sprintf("%s: asked for data more than the %d times a run may", name, st.limits.HostCalls))
	}

	answer, err := st.host(ctx, string(name), json.RawMessage(bytes.Clone(args)))
	if err != nil {
		return st.fail(err.Error())
	}

	if len(answer) == 0 {
		answer = []byte("null")
	}

	st.answer = answer

	return int32(len(answer))
}

func (st *state) fail(msg string) int32 {
	st.answer = []byte(msg)
	return -1 - int32(len(msg))
}

func hostRead(ctx context.Context, m api.Module, dst uint32) {
	st := stateOf(ctx)
	m.Memory().Write(dst, st.answer)
	st.answer = nil
}

// interrupted tells the engine to stop once the run is out of time.
func interrupted(ctx context.Context) int32 {
	if ctx.Err() != nil {
		return 1
	}

	return 0
}

var logLevels = []string{"log", "info", "warn", "error"}

func hostLog(ctx context.Context, m api.Module, level int32, ptr, n uint32) {
	st := stateOf(ctx)

	if len(st.logs) >= maxLogs {
		st.droppedLogs++
		return
	}

	b, ok := m.Memory().Read(ptr, min(n, maxLogBytes))
	if !ok {
		return
	}

	// A character cut in two at the end goes.
	text := strings.ToValidUTF8(string(b), "")
	if n > maxLogBytes {
		text += "…"
	}

	name := "log"
	if level >= 0 && int(level) < len(logLevels) {
		name = logLevels[level]
	}

	st.logs = append(st.logs, ports.CodeLog{Level: name, Text: text})
}

// thrown describes what the code threw, from the engine's report.
func thrown(report []byte) error {
	var r struct {
		Name    string `json:"name"`
		Message string `json:"message"`
		Stack   string `json:"stack"`
	}

	if err := json.Unmarshal(report, &r); err != nil {
		return codeError(domain.CodeThrew, "the code threw something that could not be read")
	}

	msg := r.Message
	if r.Name != "" {
		msg = r.Name + ": " + r.Message
	}

	return &domain.CodeError{Kind: domain.CodeThrew, Message: msg, Stack: strings.TrimRight(r.Stack, "\n")}
}

func codeError(kind domain.CodeErrorKind, format string, args ...any) *domain.CodeError {
	return &domain.CodeError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Bound are the limits a job gets: those it asks for, at most the runner's, and the
// runner's for what it does not ask; DefaultLimits' for what the runner leaves unset.
func Bound(asked, most ports.CodeLimits) ports.CodeLimits {
	most.Memory = min(limit(most.Memory, DefaultLimits.Memory), MaxMemory)
	most.Time = limit(most.Time, DefaultLimits.Time)
	most.Output = limit(most.Output, DefaultLimits.Output)
	most.HostCalls = limit(most.HostCalls, DefaultLimits.HostCalls)

	return ports.CodeLimits{
		Memory:    limit(min(asked.Memory, most.Memory), most.Memory),
		Time:      limit(min(asked.Time, most.Time), most.Time),
		Output:    limit(min(asked.Output, most.Output), most.Output),
		HostCalls: limit(min(asked.HostCalls, most.HostCalls), most.HostCalls),
	}
}

// limit is n, or otherwise when n is not set.
func limit[T int | int64 | time.Duration](n, otherwise T) T {
	if n <= 0 {
		return otherwise
	}

	return n
}

// size writes bytes for people: 64 MiB, 512 KiB, 300 bytes.
func size(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KiB", n>>10)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}
