package auth_test

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// fakeDevices keeps devices in memory, as the database does.
type fakeDevices struct {
	mu       sync.Mutex
	devices  map[domain.DeviceID]domain.Device
	tokens   map[string]domain.DeviceToken // by hash
	pairings map[string]pairing            // by hash
	nonces   map[string]nonce              // by hash

	rotateFails error // the next Rotate says this, keeping nothing
}

// fakeTx is the database's transactions over a fakeDevices: what a failed one did to the
// devices is undone.
type fakeTx struct {
	devices *fakeDevices
}

var _ ports.Transactor = fakeTx{}

func (x fakeTx) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	saved := x.devices.save()

	err := fn(ctx)
	if err != nil {
		x.devices.restore(saved)
	}

	return err
}

func (f *fakeDevices) save() *fakeDevices {
	f.mu.Lock()
	defer f.mu.Unlock()

	return &fakeDevices{
		devices: maps.Clone(f.devices), tokens: maps.Clone(f.tokens), pairings: maps.Clone(f.pairings), nonces: maps.Clone(f.nonces),
	}
}

func (f *fakeDevices) restore(saved *fakeDevices) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.devices, f.tokens, f.pairings, f.nonces = saved.devices, saved.tokens, saved.pairings, saved.nonces
}

type pairing struct {
	user    domain.UserID
	expires time.Time
}

type nonce struct {
	device  domain.DeviceID
	expires time.Time
}

var _ ports.DeviceRepository = (*fakeDevices)(nil)

func newFakeDevices() *fakeDevices {
	return &fakeDevices{
		devices: map[domain.DeviceID]domain.Device{}, tokens: map[string]domain.DeviceToken{},
		pairings: map[string]pairing{}, nonces: map[string]nonce{},
	}
}

func (f *fakeDevices) Create(_ context.Context, d domain.Device, most int, activeSince time.Time, tokens []ports.HashedDeviceToken) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := 0

	for _, o := range f.devices {
		if o.UserID == d.UserID && !o.Revoked() && o.RefreshedAt.After(activeSince) {
			n++
		}
	}

	if n >= most {
		return domain.ErrDeviceLimit
	}

	f.devices[d.ID] = d
	f.keep(tokens)

	return nil
}

func (f *fakeDevices) keep(tokens []ports.HashedDeviceToken) {
	for _, t := range tokens {
		f.tokens[string(t.Hash)] = t.Token
	}
}

func (f *fakeDevices) Get(_ context.Context, id domain.DeviceID) (domain.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	d, ok := f.devices[id]
	if !ok {
		return domain.Device{}, domain.ErrNotFound
	}

	return d, nil
}

func (f *fakeDevices) ForUser(_ context.Context, user domain.UserID) ([]domain.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []domain.Device

	for _, d := range f.devices {
		if d.UserID == user && !d.Revoked() {
			out = append(out, d)
		}
	}

	slices.SortFunc(out, func(a, b domain.Device) int { return b.CreatedAt.Compare(a.CreatedAt) })

	return out, nil
}

func (f *fakeDevices) Revoke(_ context.Context, user domain.UserID, id domain.DeviceID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	d, ok := f.devices[id]
	if !ok || d.UserID != user || d.Revoked() {
		return domain.ErrNotFound
	}

	f.revoke(d, at)

	return nil
}

func (f *fakeDevices) revoke(d domain.Device, at time.Time) {
	d.RevokedAt = at
	f.devices[d.ID] = d

	for h, t := range f.tokens {
		if t.DeviceID == d.ID {
			delete(f.tokens, h)
		}
	}

	for h, n := range f.nonces {
		if n.device == d.ID {
			delete(f.nonces, h)
		}
	}
}

func (f *fakeDevices) RevokeAll(_ context.Context, user domain.UserID, at time.Time) ([]domain.DeviceID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []domain.DeviceID

	for _, d := range f.devices {
		if d.UserID == user && !d.Revoked() {
			f.revoke(d, at)
			ids = append(ids, d.ID)
		}
	}

	for h, p := range f.pairings {
		if p.user == user {
			delete(f.pairings, h)
		}
	}

	return ids, nil
}

func (f *fakeDevices) Touch(_ context.Context, id domain.DeviceID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	d, ok := f.devices[id]
	if !ok {
		return domain.ErrNotFound
	}

	d.LastSeenAt = at
	f.devices[id] = d

	return nil
}

func (f *fakeDevices) Rotate(_ context.Context, id domain.DeviceID, at time.Time, tokens []ports.HashedDeviceToken) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.rotateFails; err != nil {
		f.rotateFails = nil
		return err
	}

	d, ok := f.devices[id]
	if !ok || d.Revoked() {
		return domain.ErrNotFound
	}

	d.RefreshedAt, d.LastSeenAt = at, at
	f.devices[id] = d
	f.keep(tokens)

	return nil
}

func (f *fakeDevices) TakeRefresh(_ context.Context, hash []byte, at time.Time) (domain.DeviceToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	t, ok := f.tokens[string(hash)]
	if !ok || t.Kind != domain.DeviceRefresh {
		return domain.DeviceToken{}, domain.ErrNotFound
	}

	was := t

	if t.UsedAt.IsZero() {
		t.UsedAt = at
		f.tokens[string(hash)] = t
	}

	return was, nil
}

func (f *fakeDevices) Repeat(_ context.Context, hash []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var given []string

	for h, t := range f.tokens {
		if !bytes.Equal(t.Parent, hash) {
			continue
		}

		if !t.UsedAt.IsZero() {
			return false, nil
		}

		given = append(given, h)
	}

	for _, h := range given {
		if t := f.tokens[h]; t.Kind == domain.DeviceAccess {
			delete(f.tokens, h)
		} else {
			t.Superseded = true
			f.tokens[h] = t
		}
	}

	return len(given) > 0, nil
}

func (f *fakeDevices) Access(_ context.Context, hash []byte, at time.Time) (domain.DeviceToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	t, ok := f.tokens[string(hash)]
	if !ok || t.Kind != domain.DeviceAccess {
		return domain.DeviceToken{}, domain.ErrNotFound
	}

	if t.UsedAt.IsZero() {
		t.UsedAt = at
		f.tokens[string(hash)] = t
	}

	return t, nil
}

func (f *fakeDevices) SavePairing(_ context.Context, user domain.UserID, hash []byte, expires time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	for h, p := range f.pairings {
		if p.user == user {
			delete(f.pairings, h)
		}
	}

	f.pairings[string(hash)] = pairing{user: user, expires: expires}

	return nil
}

func (f *fakeDevices) TakePairing(_ context.Context, hash []byte, now time.Time) (domain.UserID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.pairings[string(hash)]
	delete(f.pairings, string(hash))

	if !ok || !p.expires.After(now) {
		return "", domain.ErrNotFound
	}

	return p.user, nil
}

func (f *fakeDevices) SaveNonce(_ context.Context, id domain.DeviceID, hash []byte, expires time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nonces[string(hash)] = nonce{device: id, expires: expires}

	return nil
}

func (f *fakeDevices) TakeNonce(_ context.Context, id domain.DeviceID, hash []byte, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, ok := f.nonces[string(hash)]
	if !ok || n.device != id {
		return domain.ErrNotFound
	}

	delete(f.nonces, string(hash))

	if !n.expires.After(now) {
		return domain.ErrNotFound
	}

	return nil
}

func (f *fakeDevices) Prune(context.Context, time.Time, time.Time) (int64, error) { return 0, nil }

func (f *fakeDevices) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.devices)
}
