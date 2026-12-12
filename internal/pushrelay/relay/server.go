// Package relay is the push relay's server: instances register with it, and it sends
// their alerts, each sealed for its phone, through Firebase Cloud Messaging. The protocol
// is package pushrelay's.
package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/lein3000zzz/polythought-go/internal/adapters/ratelimit"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
)

const (
	maxPushBody     = 8 << 10
	maxRegisterBody = 1 << 10
	maxToken        = 4096
	defaultTTL      = 24 * time.Hour
	// An installation that never sends is dropped a day after it registers, one that
	// stops sending after 90 days; looked for each hour. Its use is kept once a day.
	neverUsedFor = 24 * time.Hour
	idleFor      = 90 * 24 * time.Hour
	expireEvery  = time.Hour
	useEvery     = 24 * time.Hour
)

// Sender sends one sealed alert to one phone: FCM, or a fake in tests.
type Sender interface {
	Send(ctx context.Context, token, payload string, ttl time.Duration) (string, error)
}

// Config is how the relay limits what it takes.
type Config struct {
	// SendsPerMinute is how many alerts one installation may send a minute, after a burst
	// of SendBurst; 120 and 60 unless set.
	SendsPerMinute int
	SendBurst      int
	// RegistrationsPerIP is how many installations one address may register an hour, an
	// IPv6 address by its /64, 10 unless set; RegistrationsPerNetwork, one IPv6 /48, which
	// holds many /64s, 30 unless set. RegistrationsPerHour, where set, limits all addresses
	// together: none unless set, as one holder of many addresses could use it all up and
	// keep everyone else from registering. Installations that never send are dropped after
	// a day instead, so registering many costs the relay a little storage for a while.
	RegistrationsPerIP      int
	RegistrationsPerNetwork int
	RegistrationsPerHour    int
	// TrustedProxies may say the client's address in X-Forwarded-For.
	TrustedProxies []netip.Prefix
	// MetricsToken, where set, is the Bearer token /metrics asks for. Without one, /metrics
	// is open, unless TrustedProxies are set: behind a proxy, it is closed.
	MetricsToken string
	// Now is the clock, for tests.
	Now func() time.Time
}

// Server is the relay's HTTP server.
type Server struct {
	store   *Store
	fcm     Sender
	cfg     Config
	now     func() time.Time
	log     logging.Logger
	metrics *metrics

	sends         *ratelimit.Memory // by installation
	perIP         *ratelimit.Memory // registrations, by address
	perNetwork    *ratelimit.Memory // registrations, by IPv6 /48
	registrations *ratelimit.Memory // registrations, all together; nil for no limit
	sendEvery     time.Duration
	registerEvery time.Duration
	replays       *replays
}

// NewServer serves installations kept in store, sending through fcm.
func NewServer(store *Store, fcm Sender, cfg Config, log logging.Logger) *Server {
	cfg.SendsPerMinute = positive(cfg.SendsPerMinute, 120)
	cfg.SendBurst = positive(cfg.SendBurst, 60)
	cfg.RegistrationsPerIP = positive(cfg.RegistrationsPerIP, 10)
	cfg.RegistrationsPerNetwork = positive(cfg.RegistrationsPerNetwork, 30)

	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	sendEvery := time.Minute / time.Duration(cfg.SendsPerMinute)
	registerEvery := time.Hour / time.Duration(cfg.RegistrationsPerIP)

	s := &Server{
		store: store, fcm: fcm, cfg: cfg, now: now, log: log, metrics: newMetrics(store),
		sends:         ratelimit.NewMemory(sendEvery, cfg.SendBurst),
		perIP:         ratelimit.NewMemory(registerEvery, cfg.RegistrationsPerIP),
		perNetwork:    ratelimit.NewMemory(time.Hour/time.Duration(cfg.RegistrationsPerNetwork), cfg.RegistrationsPerNetwork),
		sendEvery:     sendEvery,
		registerEvery: registerEvery,
		replays:       newReplays(cfg),
	}

	if cfg.RegistrationsPerHour > 0 {
		s.registrations = ratelimit.NewMemory(time.Hour/time.Duration(cfg.RegistrationsPerHour), max(1, cfg.RegistrationsPerHour/10))
	}

	return s
}

// Run drops installations that went unused, until ctx is done: those that never sent a
// day after they registered, and those that sent nothing for 90 days. An instance whose
// installation is gone registers again by itself as it next sends.
func (s *Server) Run(ctx context.Context) {
	t := time.NewTicker(expireEvery)
	defer t.Stop()

	for {
		now := s.now()

		if n, err := s.store.Expire(now.Add(-neverUsedFor), now.Add(-idleFor)); err != nil {
			s.log.Warn(ctx, "Unused installations not dropped", logging.Err(err))
		} else if n > 0 {
			s.log.Info(ctx, "Unused installations dropped", "count", n)
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func positive(v, fallback int) int {
	if v > 0 {
		return v
	}

	return fallback
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET "+pushrelay.PathHealth, s.serveHealth)
	mux.Handle("GET "+pushrelay.PathMetrics, s.metricsHandler())
	mux.HandleFunc("POST "+pushrelay.PathRegister, s.serveRegister)
	mux.HandleFunc("POST "+pushrelay.PathPush, s.servePush)

	return mux
}

func (s *Server) serveHealth(w http.ResponseWriter, _ *http.Request) {
	if _, err := s.store.Count(); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, pushrelay.ErrorBody{Error: pushrelay.CodeUnavailable, Message: "the store cannot be read"})
		return
	}

	_, _ = io.WriteString(w, "ok\n")
}

func (s *Server) metricsHandler() http.Handler {
	h := promhttp.HandlerFor(s.metrics.registry, promhttp.HandlerOpts{})

	if s.cfg.MetricsToken == "" && len(s.cfg.TrustedProxies) > 0 {
		// Behind a proxy, what reaches the relay may be the internet: closed without a token.
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusUnauthorized, pushrelay.ErrorBody{
				Error: pushrelay.CodeBadSignature, Message: "behind a proxy, metrics need a token: set PUSHRELAY_METRICS_TOKEN",
			})
		})
	}

	if s.cfg.MetricsToken == "" {
		return h
	}

	want := sha256.Sum256([]byte(s.cfg.MetricsToken))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		given, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(given))

		// Hashed first, so the comparison takes as long whatever the length.
		if subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			writeJSON(w, http.StatusUnauthorized, pushrelay.ErrorBody{Error: pushrelay.CodeBadSignature, Message: "metrics need the token"})
			return
		}

		h.ServeHTTP(w, r)
	})
}

// serveRegister registers an installation: an ID and a key, the key shown this once.
func (s *Server) serveRegister(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxRegisterBody))

	// JSON alone, which a web page cannot send to another site without asking first, and
	// the relay never says yes: so no page can register through its visitors' browsers.
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		s.metrics.registrations.WithLabelValues("bad_request").Inc()
		writeJSON(w, http.StatusUnsupportedMediaType, pushrelay.ErrorBody{Error: pushrelay.CodeBadRequest, Message: "a registration is sent as application/json"})

		return
	}

	if !s.allowRegistration(r) {
		s.metrics.registrations.WithLabelValues("limited").Inc()
		w.Header().Set("Retry-After", seconds(s.registerEvery))
		writeJSON(w, http.StatusTooManyRequests, pushrelay.ErrorBody{Error: pushrelay.CodeRateLimited, Message: "too many registrations: try again later"})

		return
	}

	id := make([]byte, pushrelay.IDSize)
	key := make([]byte, pushrelay.KeySize)
	_, _ = rand.Read(id) // never fails, as of Go 1.24
	_, _ = rand.Read(key)

	in := Installation{ID: base64.RawURLEncoding.EncodeToString(id), Key: key, CreatedAt: s.now().UTC()}

	if err := s.store.Add(in); err != nil {
		s.metrics.registrations.WithLabelValues("failed").Inc()
		s.log.Error(r.Context(), "Installation not kept", logging.Err(err))
		writeJSON(w, http.StatusInternalServerError, pushrelay.ErrorBody{Error: pushrelay.CodeUnavailable, Message: "the installation could not be kept"})

		return
	}

	s.metrics.registrations.WithLabelValues("registered").Inc()
	s.log.Info(r.Context(), "Installation registered", "installation", in.ID)

	writeJSON(w, http.StatusCreated, pushrelay.Registration{InstallationID: in.ID, Key: base64.RawURLEncoding.EncodeToString(key)})
}

// allowRegistration takes a registration from r's address, its IPv6 /48 and all
// together, where there is room for one in each.
func (s *Server) allowRegistration(r *http.Request) bool {
	addr := s.clientAddr(r)

	if addr.Is6() {
		host, _ := addr.Prefix(64)
		network, _ := addr.Prefix(48)

		if !s.perIP.Allow(host.String()) || !s.perNetwork.Allow(network.String()) {
			return false
		}
	} else if !s.perIP.Allow(addr.String()) {
		return false
	}

	return s.registrations == nil || s.registrations.Allow("all")
}

// servePush sends one alert, for a request its installation signed.
func (s *Server) servePush(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPushBody))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, pushrelay.ErrorBody{Error: pushrelay.CodeBadRequest, Message: "the request is too large"})
		return
	}

	in, nonce, ok := s.authenticate(w, r, body)
	if !ok {
		return
	}

	s.used(r.Context(), in)

	// Limited before the nonce is kept, so what one installation sends bounds what is kept
	// for it.
	if !s.sends.Allow(in.ID) {
		s.metrics.sends.WithLabelValues("limited").Inc()
		w.Header().Set("Retry-After", seconds(s.sendEvery))
		writeJSON(w, http.StatusTooManyRequests, pushrelay.ErrorBody{Error: pushrelay.CodeRateLimited, Message: "too many sends: try again later"})

		return
	}

	switch s.replays.first(in.ID, nonce, s.now()) {
	case replayFull:
		s.metrics.sends.WithLabelValues("limited").Inc()
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, pushrelay.ErrorBody{Error: pushrelay.CodeRateLimited, Message: "too many sends: try again later"})

		return
	case replaySeen:
		s.refused(w, pushrelay.CodeReplayed, "the request was sent already")
		return
	case replayFirst:
	}

	req, ttl, problem := readPush(body)
	if problem != "" {
		s.metrics.sends.WithLabelValues("bad_request").Inc()
		writeJSON(w, http.StatusBadRequest, pushrelay.ErrorBody{Error: pushrelay.CodeBadRequest, Message: problem})

		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), fcmTimeout)
	defer cancel()

	started := time.Now()
	name, err := s.fcm.Send(ctx, req.Token, req.Payload, ttl)
	s.metrics.fcmSeconds.Observe(time.Since(started).Seconds())

	s.answer(w, r, in, name, err)
}

// answer says how FCM took a send.
func (s *Server) answer(w http.ResponseWriter, r *http.Request, in Installation, name string, err error) {
	var sendErr *SendError

	switch {
	case err == nil:
		s.metrics.sends.WithLabelValues("sent").Inc()
		writeJSON(w, http.StatusOK, pushrelay.PushResponse{MessageID: name})
	case errors.As(err, &sendErr) && sendErr.Gone:
		s.metrics.sends.WithLabelValues("gone").Inc()
		writeJSON(w, http.StatusGone, pushrelay.ErrorBody{Error: pushrelay.CodeTokenGone, Message: "FCM no longer knows the token: drop it"})
	case errors.As(err, &sendErr) && !sendErr.Temporary:
		s.metrics.sends.WithLabelValues("rejected").Inc()
		s.log.Warn(r.Context(), "FCM refused a message", "installation", in.ID, "status", sendErr.Status, "code", sendErr.Code)
		writeJSON(w, http.StatusUnprocessableEntity, pushrelay.ErrorBody{Error: pushrelay.CodeRejected, Message: "FCM refused it: " + sendErr.Code})
	default:
		s.metrics.sends.WithLabelValues("failed").Inc()
		s.log.Warn(r.Context(), "FCM did not take a message", "installation", in.ID, logging.Err(err))

		after := time.Minute
		if errors.As(err, &sendErr) && sendErr.RetryAfter > 0 {
			after = sendErr.RetryAfter
		}

		w.Header().Set("Retry-After", seconds(after))
		writeJSON(w, http.StatusServiceUnavailable, pushrelay.ErrorBody{Error: pushrelay.CodeUnavailable, Message: "FCM did not take it for now: try again later"})
	}
}

// authenticate checks a request's signature, its time, and its installation.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request, body []byte) (Installation, string, bool) {
	id, ts := r.Header.Get(pushrelay.HeaderInstallation), r.Header.Get(pushrelay.HeaderTimestamp)
	nonce, sig := r.Header.Get(pushrelay.HeaderNonce), r.Header.Get(pushrelay.HeaderSignature)

	if !pushrelay.Encoded(id, pushrelay.IDSize) || !pushrelay.Encoded(nonce, pushrelay.NonceSize) || !pushrelay.Encoded(sig, sha256.Size) {
		s.refused(w, pushrelay.CodeBadSignature, "the request is not signed as the relay's protocol says")
		return Installation{}, "", false
	}

	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || strconv.FormatInt(sec, 10) != ts {
		s.refused(w, pushrelay.CodeBadSignature, "the request's time is not Unix seconds")
		return Installation{}, "", false
	}

	if skew := s.now().Sub(time.Unix(sec, 0)); skew > pushrelay.MaxSkew || skew < -pushrelay.MaxSkew {
		s.refused(w, pushrelay.CodeStale, "the request's time is more than 5 minutes from the relay's: check the server's clock")
		return Installation{}, "", false
	}

	in, found, err := s.store.Get(id)
	if err != nil {
		s.log.Error(r.Context(), "Installation not read", logging.Err(err))
		writeJSON(w, http.StatusInternalServerError, pushrelay.ErrorBody{Error: pushrelay.CodeUnavailable, Message: "the relay cannot read its installations"})

		return Installation{}, "", false
	}

	if !found {
		s.refused(w, pushrelay.CodeUnknownInstallation, "the relay knows no such installation: register again")
		return Installation{}, "", false
	}

	// The protocol's path, whatever path a proxy in front of the relay took.
	if !pushrelay.Verify(in.Key, sig, http.MethodPost, pushrelay.PathPush, id, ts, nonce, body) {
		s.refused(w, pushrelay.CodeBadSignature, "the signature is not the installation's")
		return Installation{}, "", false
	}

	return in, nonce, true
}

// used keeps that in sent now, at most once a day, so it is not dropped as unused.
func (s *Server) used(ctx context.Context, in Installation) {
	now := s.now()
	if !in.UsedAt.IsZero() && now.Sub(in.UsedAt) < useEvery {
		return
	}

	if err := s.store.Used(in.ID, now); err != nil {
		s.log.Warn(ctx, "Installation's use not kept", "installation", in.ID, logging.Err(err))
	}
}

func (s *Server) refused(w http.ResponseWriter, code, message string) {
	s.metrics.refused.WithLabelValues(code).Inc()
	writeJSON(w, http.StatusUnauthorized, pushrelay.ErrorBody{Error: code, Message: message})
}

// readPush reads and checks a push: what is wrong with it, empty when nothing is.
func readPush(body []byte) (pushrelay.PushRequest, time.Duration, string) {
	var req pushrelay.PushRequest

	if err := json.Unmarshal(body, &req); err != nil {
		return req, 0, "the body is not a push: {\"token\", \"payload\", \"ttl\"}"
	}

	if !tokenLike(req.Token) {
		return req, 0, "the token is not an FCM registration token"
	}

	payload, err := base64.RawURLEncoding.DecodeString(req.Payload)

	switch {
	case err != nil:
		return req, 0, "the payload is not base64url, without padding"
	case len(payload) < pushrelay.MinPayload || len(payload) > pushrelay.MaxPayload:
		return req, 0, "the payload is not a sealed alert of at most " + strconv.Itoa(pushrelay.MaxPayload) + " octets"
	case payload[20] != 65 || payload[21] != 4:
		// An aes128gcm header whose key ID is the sender's P-256 key, as RFC 8291 has it.
		return req, 0, "the payload is not sealed as Web Push seals"
	}

	if req.TTL < 0 {
		return req, 0, "the ttl is negative"
	}

	ttl := defaultTTL
	if req.TTL > 0 {
		ttl = min(time.Duration(req.TTL)*time.Second, pushrelay.MaxTTL)
	}

	return req, ttl, ""
}

// tokenLike reports whether s looks like an FCM registration token.
func tokenLike(s string) bool {
	if s == "" || len(s) > maxToken {
		return false
	}

	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:_-") == ""
}

// clientAddr is who asks: the client's address, by the trusted proxies.
func (s *Server) clientAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.IPv4Unspecified()
	}

	addr = addr.Unmap()
	if !s.trusted(addr) {
		return addr
	}

	// From the right, the first address no trusted proxy added.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return addr
		}

		if hop = hop.Unmap(); !s.trusted(hop) {
			return hop
		}
	}

	return addr
}

func (s *Server) trusted(a netip.Addr) bool {
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(a) {
			return true
		}
	}

	return false
}

func seconds(d time.Duration) string {
	return strconv.Itoa(max(1, int(math.Ceil(d.Seconds()))))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// replays remembers the nonces of each installation's sends, until their time is too
// old to take again anyway. What is kept for one installation is bounded by what it may
// send in that time, so no installation, nor any number of them, can fill it for the
// others.
type replays struct {
	mu    sync.Mutex
	seen  map[string]map[string]time.Time // by installation, by nonce: until when it is kept
	most  int                             // nonces kept for one installation
	swept time.Time
}

// keepFor is how long a nonce is kept. A request is taken while its time is within
// MaxSkew of the relay's: kept for twice that, it is refused as replayed until it would be
// refused as stale.
const keepFor = 2 * pushrelay.MaxSkew

func newReplays(cfg Config) *replays {
	cfg.SendsPerMinute = positive(cfg.SendsPerMinute, 120)
	cfg.SendBurst = positive(cfg.SendBurst, 60)

	return &replays{
		seen: make(map[string]map[string]time.Time),
		most: cfg.SendBurst + cfg.SendsPerMinute*int(keepFor/time.Minute),
	}
}

type replay int

const (
	replayFirst replay = iota
	replaySeen
	replayFull
)

func (r *replays) first(installation, nonce string, now time.Time) replay {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Swept once a minute, never on every request.
	if now.Sub(r.swept) > time.Minute {
		for id, nonces := range r.seen {
			if expire(nonces, now) == 0 {
				delete(r.seen, id)
			}
		}

		r.swept = now
	}

	nonces := r.seen[installation]
	if until, ok := nonces[nonce]; ok && !now.After(until) {
		return replaySeen
	}

	if len(nonces) >= r.most && expire(nonces, now) >= r.most {
		return replayFull // past what it may send, kept from it alone
	}

	if nonces == nil {
		nonces = make(map[string]time.Time)
		r.seen[installation] = nonces
	}

	nonces[nonce] = now.Add(keepFor)

	return replayFirst
}

// expire drops the nonces too old to take again, and says how many are left.
func expire(nonces map[string]time.Time, now time.Time) int {
	for n, until := range nonces {
		if now.After(until) {
			delete(nonces, n)
		}
	}

	return len(nonces)
}

type metrics struct {
	registry      *prometheus.Registry
	registrations *prometheus.CounterVec
	sends         *prometheus.CounterVec
	refused       *prometheus.CounterVec
	fcmSeconds    prometheus.Histogram
}

func newMetrics(store *Store) *metrics {
	m := &metrics{
		registry: prometheus.NewRegistry(),
		registrations: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pushrelay_registrations_total", Help: "Registrations asked for, by result.",
		}, []string{"result"}),
		sends: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pushrelay_sends_total", Help: "Signed sends, by result.",
		}, []string{"result"}),
		refused: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pushrelay_refused_total", Help: "Sends refused before they were read, by why.",
		}, []string{"reason"}),
		fcmSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "pushrelay_fcm_seconds", Help: "How long FCM took to answer a send.", Buckets: prometheus.DefBuckets,
		}),
	}

	m.registry.MustRegister(m.registrations, m.sends, m.refused, m.fcmSeconds,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "pushrelay_installations", Help: "Installations registered."}, func() float64 {
			n, _ := store.Count()
			return float64(n)
		}),
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	return m
}
