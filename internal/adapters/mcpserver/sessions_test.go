package mcpserver_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/mcpserver"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// settle is how long a session's close may take to reach the ledger: the SDK closes one in
// the background.
const settle = 5 * time.Second

// ledger keeps sessions in memory, as the database does.
type ledger struct {
	mu         sync.Mutex
	rows       map[string]ports.MCPSession
	superseded []string
	opened     []string // every session it was asked to keep
	log        []string // what it was asked, in order, for a test that fails to show
}

func (l *ledger) Open(_ context.Context, s ports.MCPSession) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.opened = append(l.opened, s.ID)
	l.log = append(l.log, "open "+s.ID+" "+s.Client)

	if _, ok := l.rows[s.ID]; !ok {
		l.rows[s.ID] = s
	}

	return nil
}

func (l *ledger) Seen(_ context.Context, id string, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if s, ok := l.rows[id]; ok {
		s.SeenAt = at
		l.rows[id] = s
	}

	return nil
}

func (l *ledger) Close(_ context.Context, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.log = append(l.log, "close "+id)
	delete(l.rows, id)

	return nil
}

func (l *ledger) Supersede(_ context.Context, _ domain.UserID, holder, boot string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for id, s := range l.rows {
		if s.Holder == holder && s.Boot != boot {
			delete(l.rows, id)
			l.superseded = append(l.superseded, id)
			l.log = append(l.log, "supersede "+id)
		}
	}

	return nil
}

func (l *ledger) Of(_ context.Context, user domain.UserID, since time.Time) ([]ports.MCPSession, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []ports.MCPSession

	for _, s := range l.rows {
		if s.UserID == user && !s.SeenAt.Before(since) {
			out = append(out, s)
		}
	}

	return out, nil
}

func (*ledger) Prune(context.Context, time.Time) error { return nil }

func (l *ledger) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.rows)
}

func (l *ledger) openedIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.opened)
}

// ids are the sessions it holds.
func (l *ledger) ids() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Sorted(maps.Keys(l.rows))
}

// story is what it was asked, and what it holds now.
func (l *ledger) story() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return strings.Join(l.log, "\n") + "\nholds: " + strings.Join(slices.Sorted(maps.Keys(l.rows)), ", ")
}

// sessionServer is a server keeping its sessions in l, and a client of alice's agent.
func sessionServer(t *testing.T, l *ledger) (*mcpserver.Server, func() *mcp.ClientSession) {
	t.Helper()

	srv, open := sessionServerWith(t, l, nil)

	return srv, func() *mcp.ClientSession {
		session, err := open("claude-code")
		require.NoError(t, err)

		return session
	}
}

// sessionServerWith is sessionServer on deps as with makes them, its client named as asked.
func sessionServerWith(
	t *testing.T, l *ledger, with func(*mcpserver.Deps),
) (*mcpserver.Server, func(name string) (*mcp.ClientSession, error)) {
	t.Helper()

	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the ledger was asked:\n%s", l.story())
		}
	})

	d := deps(alice, &trades{}, []domain.Scope{domain.ScopeRead})
	d.Sessions = l

	if with != nil {
		with(&d)
	}

	srv, err := mcpserver.New(mcpserver.Config{PublicURL: publicURL}, d)
	require.NoError(t, err)

	h := httptest.NewServer(srv)
	t.Cleanup(h.Close)

	return srv, func(name string) (*mcp.ClientSession, error) {
		session, err := mcp.NewClient(&mcp.Implementation{Name: name, Version: "2.1.300"}, nil).
			Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: h.URL, HTTPClient: &http.Client{Transport: bearer("poa_agent")}}, nil)
		if err == nil {
			t.Cleanup(func() { _ = session.Close() }) // before the server closes, which waits for its stream
		}

		return session, err
	}
}

// discover is a client's probe of the protocol versions spoken, which the SDK's client sends
// before it opens a session.
func discover() *http.Request {
	const version = "2026-07-28"

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"server/discover",`+
		`"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"`+version+`","io.modelcontextprotocol/clientCapabilities":{},`+
		`"io.modelcontextprotocol/clientInfo":{"name":"claude-code","version":"2.1.300"}}}}`))
	req.Header.Set("Authorization", "Bearer poa_agent")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", version)
	req.Header.Set("Mcp-Method", "server/discover")

	return req
}

// allowing lets n through, then none.
type allowing struct {
	mu   sync.Mutex
	n    int
	keys []string
}

func (a *allowing) Allow(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.keys = append(a.keys, key)
	a.n--

	return a.n >= 0
}

// holding holds the first call it is asked about until freed, and lets the rest through.
type holding struct {
	asked atomic.Bool
	held  chan struct{} // closed once the first call is held
	freed chan struct{}
	once  sync.Once
}

func newHolding() *holding {
	return &holding{held: make(chan struct{}), freed: make(chan struct{})}
}

func (h *holding) Allow(string) bool {
	if h.asked.CompareAndSwap(false, true) {
		close(h.held)
		<-h.freed
	}

	return true
}

func (h *holding) free() { h.once.Do(func() { close(h.freed) }) }

// A user's agents and tokens keep only so many sessions open, and open only so many a
// minute, each with a small first request (A10): each lasts, and costs, until it goes idle.
func TestSessionLimits(t *testing.T) {
	ctx := context.Background()

	t.Run("past the agent's limit, its oldest closes", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		_, open := sessionServerWith(t, l, func(d *mcpserver.Deps) {
			d.SessionLimits = func() mcpserver.SessionLimits { return mcpserver.SessionLimits{PerHolder: 2, PerUser: 10} }
		})

		var sessions []*mcp.ClientSession

		for range 3 {
			s, err := open("claude-code")
			require.NoError(t, err)

			_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
			require.NoError(t, err)

			sessions = append(sessions, s)
		}

		require.Eventually(t, func() bool { return l.count() == 2 }, settle, 5*time.Millisecond)

		_, err := sessions[0].CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.Error(t, err, "the oldest is closed")

		for _, s := range sessions[1:] {
			_, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
			require.NoError(t, err, "the newer stay")
		}
	})

	t.Run("past the user's, too", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		_, open := sessionServerWith(t, l, func(d *mcpserver.Deps) {
			d.SessionLimits = func() mcpserver.SessionLimits { return mcpserver.SessionLimits{PerUser: 1} }
		})

		first, err := open("claude-code")
		require.NoError(t, err)
		second, err := open("codex")
		require.NoError(t, err)

		_, err = second.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)

		require.Eventually(t, func() bool { return l.count() == 1 }, settle, 5*time.Millisecond)

		_, err = first.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.Error(t, err)
	})

	// A session closed for a limit still answers the calls it took: one of them, ending
	// after, must not track it again as the newest and close the one that replaced it.
	t.Run("a call the oldest answers as it closes, not taken for a new session", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		h := newHolding()
		_, open := sessionServerWith(t, l, func(d *mcpserver.Deps) {
			d.SessionLimits = func() mcpserver.SessionLimits { return mcpserver.SessionLimits{PerUser: 1} }
			d.UserLimiter = h
		})
		t.Cleanup(h.free) // before the server closes, which waits for the call

		first, err := open("claude-code")
		require.NoError(t, err)

		calling, stop := context.WithCancel(ctx)
		t.Cleanup(stop)

		go func() { _, _ = first.CallTool(calling, &mcp.CallToolParams{Name: "whoami"}) }()

		select {
		case <-h.held:
		case <-time.After(settle):
			t.Fatal("the first's call never came")
		}

		second, err := open("codex") // the first closes, its call still running
		require.NoError(t, err)

		h.free()
		require.Eventually(t, func() bool { return !slices.Contains(l.ids(), first.ID()) }, settle, 5*time.Millisecond,
			"the first ended")

		assert.Equal(t, []string{first.ID(), second.ID()}, l.openedIDs(), "the first's call did not keep it again")

		_, err = second.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err, "nor close the second for it")
		assert.Equal(t, []string{second.ID()}, l.ids())
	})

	t.Run("a client's probe before it opens one, neither kept nor counted", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		srv, open := sessionServerWith(t, l, func(d *mcpserver.Deps) {
			d.SessionLimits = func() mcpserver.SessionLimits { return mcpserver.SessionLimits{PerHolder: 1} }
		})

		s, err := open("claude-code")
		require.NoError(t, err)

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)

		// The SDK answers it on a session of its own, and closes that once it has.
		probe := httptest.NewRecorder()
		srv.ServeHTTP(probe, discover())
		require.Equal(t, http.StatusOK, probe.Code, probe.Body.String())
		require.Contains(t, probe.Body.String(), "supportedVersions")

		assert.Equal(t, []string{s.ID()}, l.openedIDs(), "only the session the client opened")

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err, "not closed for the agent's limit")
	})

	t.Run("so many new ones a minute, per user", func(t *testing.T) {
		limiter := &allowing{n: 1}
		_, open := sessionServerWith(t, &ledger{rows: map[string]ports.MCPSession{}}, func(d *mcpserver.Deps) {
			d.NewSessions = limiter
		})

		s, err := open("claude-code")
		require.NoError(t, err)

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err, "calls in a session open are not counted")

		_, err = open("claude-code")
		require.ErrorContains(t, err, "Too Many Requests")
		assert.Equal(t, []string{"mcp-open:" + string(alice.ID), "mcp-open:" + string(alice.ID)}, limiter.keys,
			"each initialize, and nothing more")
	})

	t.Run("a revoked holder's, closed at once (A16)", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		srv, open := sessionServerWith(t, l, nil)

		s, err := open("claude-code")
		require.NoError(t, err)

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return l.count() == 1 }, settle, 5*time.Millisecond)

		srv.EndedToken("t-1") // another holder's: nothing closes

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)

		srv.EndedGrant("g-1")

		require.Eventually(t, func() bool { return l.count() == 0 }, settle, 5*time.Millisecond)

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.Error(t, err)
	})

	t.Run("a small first request, and the client's name cut", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		srv, open := sessionServerWith(t, l, nil)

		_, err := open(strings.Repeat("x", 100_000))
		require.Error(t, err, "too big to open a session with")

		s, err := open(strings.Repeat("y", 300))
		require.NoError(t, err)

		_, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return l.count() == 1 }, settle, 5*time.Millisecond)

		got, err := srv.Connected(ctx, alice.ID)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, 128, utf8.RuneCountInString(got[0].Client))
		assert.True(t, strings.HasSuffix(got[0].Client, "y…"))
	})
}

// The agents connected now are their sessions open on /mcp, kept so a restart does not
// forget them (D414).
func TestSessionsKept(t *testing.T) {
	ctx := context.Background()

	t.Run("one open, then closed by its client", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		srv, connectAgent := sessionServer(t, l)
		agent := connectAgent()

		_, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)

		require.Eventually(t, func() bool { return l.count() == 1 }, settle, 5*time.Millisecond)

		got, err := srv.Connected(ctx, alice.ID)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, agent.ID(), got[0].ID)
		assert.Equal(t, "grant:g-1", got[0].Holder)
		assert.Equal(t, "Claude Code", got[0].Name)
		assert.Equal(t, "claude-code 2.1.300", got[0].Client)
		assert.False(t, got[0].BeforeRestart)

		require.NoError(t, agent.Close())
		require.Eventually(t, func() bool { return l.count() == 0 }, settle, 5*time.Millisecond, "ended by its client")
	})

	t.Run("one from before a restart, until its agent comes back", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{
			"old": {ID: "old", UserID: alice.ID, Holder: "grant:g-1", Name: "Claude Code", Boot: "before", OpenedAt: at, SeenAt: time.Now()},
		}}
		srv, connectAgent := sessionServer(t, l)

		got, err := srv.Connected(ctx, alice.ID)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.True(t, got[0].BeforeRestart, "not forgotten")

		agent := connectAgent()
		_, err = agent.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			got, _ := srv.Connected(ctx, alice.ID)
			return len(got) == 1 && !got[0].BeforeRestart
		}, settle, 5*time.Millisecond, "its new session replaces it")
		assert.Equal(t, []string{"old"}, l.superseded)
	})

	t.Run("kept as the server stops", func(t *testing.T) {
		l := &ledger{rows: map[string]ports.MCPSession{}}
		srv, connectAgent := sessionServer(t, l)
		agent := connectAgent()

		_, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return l.count() == 1 }, settle, 5*time.Millisecond)

		require.NoError(t, srv.Shutdown(ctx))
		require.NoError(t, agent.Close())

		time.Sleep(50 * time.Millisecond)
		assert.Equal(t, 1, l.count(), "for its agent to come back to")
	})
}
