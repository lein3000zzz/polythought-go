package notify_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/webpush"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/notify"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay/relay"
)

// fcmFake is FCM behind a real relay: what each token got, and the tokens it no longer
// knows.
type fcmFake struct {
	mu   sync.Mutex
	got  map[string][]string
	gone map[string]bool
}

func (f *fcmFake) Send(_ context.Context, token, payload string, _ time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.gone[token] {
		return "", &relay.SendError{Status: http.StatusNotFound, Code: "UNREGISTERED", Gone: true}
	}

	f.got[token] = append(f.got[token], payload)

	return "projects/p/messages/1", nil
}

func (f *fcmFake) payloads(token string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.got[token])
}

// distributor is a UnifiedPush distributor: what each endpoint got; an endpoint of a phone
// that unregistered answers 410.
type distributor struct {
	mu  sync.Mutex
	got map[string][][]byte
}

func (d *distributor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/up/old" {
		w.WriteHeader(http.StatusGone)
		return
	}

	body, _ := io.ReadAll(r.Body)

	d.mu.Lock()
	d.got[r.URL.Path] = append(d.got[r.URL.Path], body)
	d.mu.Unlock()

	w.WriteHeader(http.StatusCreated)
}

func (d *distributor) bodies(path string) [][]byte {
	d.mu.Lock()
	defer d.mu.Unlock()

	return slices.Clone(d.got[path])
}

type phoneKeys struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newPhoneKeys(t *testing.T) phoneKeys {
	t.Helper()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	auth := make([]byte, 16)
	_, _ = rand.Read(auth)

	return phoneKeys{key: key, auth: auth}
}

func (k phoneKeys) target(device domain.DeviceID, kind domain.PushKind, address string) domain.PushTarget {
	return domain.PushTarget{DeviceID: device, UserID: "alice", Kind: kind, Address: address, P256DH: k.key.PublicKey().Bytes(), Auth: k.auth}
}

func (k phoneKeys) read(t *testing.T, sealed []byte) notify.Alert {
	t.Helper()

	plain, err := webpush.Decrypt(sealed, k.key, k.auth)
	require.NoError(t, err)

	var a notify.Alert
	require.NoError(t, json.Unmarshal(plain, &a))

	return a
}

// TestPhoneDelivery sends through the real sender: to FCM by a relay, and to a UnifiedPush
// endpoint, each phone reading its own; the phones whose addresses are gone are dropped.
func TestPhoneDelivery(t *testing.T) {
	store, err := relay.OpenStore(filepath.Join(t.TempDir(), "relay.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	fcm := &fcmFake{got: map[string][]string{}, gone: map[string]bool{"tok-gone": true}}
	relaySrv := httptest.NewServer(relay.NewServer(store, fcm, relay.Config{}, logging.Noop()).Handler())
	t.Cleanup(relaySrv.Close)

	dist := &distributor{got: map[string][][]byte{}}
	distSrv := httptest.NewServer(dist)
	t.Cleanup(distSrv.Close)

	var (
		mu         sync.Mutex
		registered string
		key        string
	)

	sender, err := webpush.New(observability.NoopUtility(), webpush.Config{
		RelayURL: func() string { return relaySrv.URL },
		Registration: func() string {
			mu.Lock()
			defer mu.Unlock()

			return registered
		},
		Key: func() string {
			mu.Lock()
			defer mu.Unlock()

			return key
		},
		SaveKey: func(_ context.Context, made string) error {
			mu.Lock()
			defer mu.Unlock()

			key = made

			return nil
		},
		Save: func(_ context.Context, saved string) error {
			mu.Lock()
			defer mu.Unlock()

			registered = saved

			return nil
		},
		AllowPrivate: func() bool { return true }, // the distributor is on this machine, in plain http
	})
	require.NoError(t, err)

	phone, tablet, old, stale := newPhoneKeys(t), newPhoneKeys(t), newPhoneKeys(t), newPhoneKeys(t)
	repo := &targets{all: []domain.PushTarget{
		phone.target("phone", domain.PushFCM, "tok-1"),
		tablet.target("tablet", domain.PushUnifiedPush, distSrv.URL+"/up/tablet"),
		old.target("old-tablet", domain.PushUnifiedPush, distSrv.URL+"/up/old"),
		stale.target("old-phone", domain.PushFCM, "tok-gone"),
	}}

	_, d := newService(t, "https://poly.example")
	s := notify.New(d.messenger, d.prefs, d.workflows, "https://poly.example", logging.Noop(),
		notify.WithClock(d.clock.Now), notify.WithPhone(notify.PhoneDeps{
			Targets: repo, Sender: sender, Users: users{},
			Backoff: func(int, time.Duration) time.Duration { return time.Millisecond },
		}))

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go s.Run(ctx)

	s.ExecutionFinished("alice", failed)

	require.Eventually(t, func() bool {
		return len(fcm.payloads("tok-1")) == 1 && len(dist.bodies("/up/tablet")) == 1 && len(repo.left()) == 2
	}, 3*time.Second, 5*time.Millisecond)

	sealed, err := base64.RawURLEncoding.DecodeString(fcm.payloads("tok-1")[0])
	require.NoError(t, err)

	byFCM := phone.read(t, sealed)
	assert.Equal(t, "Spreads <tight> failed", byFCM.Title)
	assert.Equal(t, "alice@example.com", byFCM.Account)

	byUnifiedPush := tablet.read(t, dist.bodies("/up/tablet")[0])
	assert.Equal(t, byFCM, byUnifiedPush, "the same alert, sealed for each")

	_, err = webpush.Decrypt(dist.bodies("/up/tablet")[0], phone.key, phone.auth)
	require.Error(t, err, "one phone cannot read another's")

	assert.ElementsMatch(t, []string{"phone", "tablet"}, repo.left(), "the gone ones dropped")

	n, err := store.Count()
	require.NoError(t, err)
	assert.Equal(t, 1, n, "registered with the relay once")

	mu.Lock()
	defer mu.Unlock()
	assert.NotEmpty(t, registered, "and kept")
}
