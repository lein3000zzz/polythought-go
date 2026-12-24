package postgres

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	jet "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"
	"github.com/google/uuid"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/model"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/table"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.DeviceRepository = (*Devices)(nil)

// Devices keeps the phones signed in to accounts.
type Devices struct {
	db *DB
}

func NewDevices(db *DB) *Devices {
	return &Devices{db: db}
}

// Create counts the user's devices signed in with the user's row locked, so two sign-ins
// racing for the last place cannot both have it.
func (r *Devices) Create(ctx context.Context, d domain.Device, most int, activeSince time.Time, tokens []ports.HashedDeviceToken) error {
	id, err := uuid.Parse(string(d.ID))
	if err != nil {
		return err
	}

	uid, err := uuid.Parse(string(d.UserID))
	if err != nil {
		return err
	}

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		var users []model.Users

		err := jet.SELECT(table.Users.ID).FROM(table.Users).WHERE(table.Users.ID.EQ(jet.UUID(uid))).
			FOR(jet.UPDATE()).QueryContext(ctx, r.db.conn(ctx), &users)
		if err != nil {
			return err
		}

		if len(users) == 0 {
			return domain.ErrNotFound
		}

		t := table.Devices

		var count struct {
			N int64 `alias:"n"`
		}

		err = jet.SELECT(jet.COUNT(jet.STAR).AS("n")).FROM(t).
			WHERE(t.UserID.EQ(jet.UUID(uid)).AND(t.RevokedAt.IS_NULL()).AND(t.RefreshedAt.GT(jet.TimestampzT(activeSince)))).
			QueryContext(ctx, r.db.conn(ctx), &count)
		if err != nil {
			return err
		}

		if count.N >= int64(most) {
			return domain.ErrDeviceLimit
		}

		_, err = t.INSERT(t.AllColumns).MODEL(model.Devices{
			ID: id, UserID: uid, Name: d.Name, Platform: string(d.Platform), SigningKey: d.SigningKey,
			CreatedAt: d.CreatedAt, LastSeenAt: d.LastSeenAt, RefreshedAt: d.RefreshedAt,
		}).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		return r.saveTokens(ctx, tokens)
	})
}

func (r *Devices) saveTokens(ctx context.Context, tokens []ports.HashedDeviceToken) error {
	if len(tokens) == 0 {
		return nil
	}

	t := table.DeviceTokens
	insert := t.INSERT(t.AllColumns)

	for _, tok := range tokens {
		did, err := uuid.Parse(string(tok.Token.DeviceID))
		if err != nil {
			return err
		}

		m := model.DeviceTokens{
			Hash: tok.Hash, DeviceID: did, Kind: string(tok.Token.Kind), CreatedAt: tok.Token.CreatedAt, ExpiresAt: tok.Token.ExpiresAt,
		}

		if tok.Token.Parent != nil {
			m.Parent = &tok.Token.Parent
		}

		insert = insert.MODEL(m)
	}

	_, err := insert.ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *Devices) Get(ctx context.Context, id domain.DeviceID) (domain.Device, error) {
	did, err := parseID(id)
	if err != nil {
		return domain.Device{}, err
	}

	var m model.Devices

	err = jet.SELECT(table.Devices.AllColumns).FROM(table.Devices).WHERE(table.Devices.ID.EQ(jet.UUID(did))).
		QueryContext(ctx, r.db.conn(ctx), &m)
	if err != nil {
		return domain.Device{}, notFound(err)
	}

	return toDevice(m), nil
}

func (r *Devices) ForUser(ctx context.Context, user domain.UserID) ([]domain.Device, error) {
	uid, err := parseID(user)
	if err != nil {
		return nil, err
	}

	t, pt := table.Devices, table.PushTargets

	var rows []struct {
		model.Devices

		Push *string `alias:"push_targets.kind"`
	}

	err = jet.SELECT(t.AllColumns, pt.Kind).
		FROM(t.LEFT_JOIN(pt, pt.DeviceID.EQ(t.ID))).
		WHERE(t.UserID.EQ(jet.UUID(uid)).AND(t.RevokedAt.IS_NULL())).
		ORDER_BY(t.CreatedAt.DESC(), t.ID.DESC()).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil {
		return nil, err
	}

	out := make([]domain.Device, len(rows))
	for i, m := range rows {
		out[i] = toDevice(m.Devices)

		if m.Push != nil {
			out[i].Push = domain.PushKind(*m.Push)
		}
	}

	return out, nil
}

// Revoke marks the device revoked and drops its tokens, nonces and push target in one
// transaction: a token of a revoked device is never found again, and no alert goes to it.
func (r *Devices) Revoke(ctx context.Context, user domain.UserID, id domain.DeviceID, at time.Time) error {
	uid, err := parseID(user)
	if err != nil {
		return err
	}

	did, err := parseID(id)
	if err != nil {
		return err
	}

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		t := table.Devices

		err := affectedOne(t.UPDATE(t.RevokedAt).SET(jet.TimestampzT(at)).
			WHERE(t.ID.EQ(jet.UUID(did)).AND(t.UserID.EQ(jet.UUID(uid))).AND(t.RevokedAt.IS_NULL())).
			ExecContext(ctx, r.db.conn(ctx)))
		if err != nil {
			return err
		}

		_, err = table.DeviceTokens.DELETE().WHERE(table.DeviceTokens.DeviceID.EQ(jet.UUID(did))).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		_, err = table.DeviceNonces.DELETE().WHERE(table.DeviceNonces.DeviceID.EQ(jet.UUID(did))).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		_, err = table.PushTargets.DELETE().WHERE(table.PushTargets.DeviceID.EQ(jet.UUID(did))).ExecContext(ctx, r.db.conn(ctx))

		return err
	})
}

// RevokeAll locks the user's row first, as Create does: a sign-in that is still adding its
// device finishes first, and is revoked here too, or starts after. It drops the user's
// pairing code with the devices, so no phone signs in by a code made before.
func (r *Devices) RevokeAll(ctx context.Context, user domain.UserID, at time.Time) ([]domain.DeviceID, error) {
	uid, err := parseID(user)
	if err != nil {
		return nil, err
	}

	var ids []domain.DeviceID

	err = r.db.WithinTx(ctx, func(ctx context.Context) error {
		var users []model.Users

		err := jet.SELECT(table.Users.ID).FROM(table.Users).WHERE(table.Users.ID.EQ(jet.UUID(uid))).
			FOR(jet.UPDATE()).QueryContext(ctx, r.db.conn(ctx), &users)
		if err != nil {
			return err
		}

		_, err = table.DevicePairingCodes.DELETE().WHERE(table.DevicePairingCodes.UserID.EQ(jet.UUID(uid))).
			ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		t := table.Devices

		var rows []model.Devices

		err = t.UPDATE(t.RevokedAt).SET(jet.TimestampzT(at)).
			WHERE(t.UserID.EQ(jet.UUID(uid)).AND(t.RevokedAt.IS_NULL())).
			RETURNING(t.ID).
			QueryContext(ctx, r.db.conn(ctx), &rows)
		if err != nil && !errors.Is(err, qrm.ErrNoRows) {
			return err
		}

		if len(rows) == 0 {
			return nil
		}

		revoked := make([]jet.Expression, len(rows))
		for i, m := range rows {
			revoked[i] = jet.UUID(m.ID)
			ids = append(ids, domain.DeviceID(m.ID.String()))
		}

		_, err = table.DeviceTokens.DELETE().WHERE(table.DeviceTokens.DeviceID.IN(revoked...)).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		_, err = table.DeviceNonces.DELETE().WHERE(table.DeviceNonces.DeviceID.IN(revoked...)).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		_, err = table.PushTargets.DELETE().WHERE(table.PushTargets.DeviceID.IN(revoked...)).ExecContext(ctx, r.db.conn(ctx))

		return err
	})

	return ids, err
}

func (r *Devices) Touch(ctx context.Context, id domain.DeviceID, at time.Time) error {
	did, err := parseID(id)
	if err != nil {
		return err
	}

	t := table.Devices

	return affectedOne(t.UPDATE(t.LastSeenAt).SET(jet.TimestampzT(at)).WHERE(t.ID.EQ(jet.UUID(did))).
		ExecContext(ctx, r.db.conn(ctx)))
}

// Rotate keeps the new tokens only while the device is not revoked, so a refresh racing a
// revocation leaves no token behind.
func (r *Devices) Rotate(ctx context.Context, id domain.DeviceID, at time.Time, tokens []ports.HashedDeviceToken) error {
	did, err := parseID(id)
	if err != nil {
		return err
	}

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		t := table.Devices

		var locked []model.Devices

		// Locked, so a revocation waits for the rotation to end, or the rotation for it.
		err := jet.SELECT(t.ID).FROM(t).WHERE(t.ID.EQ(jet.UUID(did)).AND(t.RevokedAt.IS_NULL())).
			FOR(jet.UPDATE()).QueryContext(ctx, r.db.conn(ctx), &locked)
		if err != nil {
			return err
		}

		if len(locked) == 0 {
			return domain.ErrNotFound
		}

		_, err = t.UPDATE(t.RefreshedAt, t.LastSeenAt).SET(jet.TimestampzT(at), jet.TimestampzT(at)).
			WHERE(t.ID.EQ(jet.UUID(did))).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		return r.saveTokens(ctx, tokens)
	})
}

// TakeRefresh marks a refresh token used only if it was not, in one statement, as the
// OAuth tokens' does: a token raced by two refreshes is rotated once, and the other finds
// it used. It locks the token's device first, as Revoke does before it drops the tokens,
// so a refresh in a transaction and a revocation never each wait for the other.
func (r *Devices) TakeRefresh(ctx context.Context, hash []byte, at time.Time) (domain.DeviceToken, error) {
	t, d := table.DeviceTokens, table.Devices
	refresh := t.Hash.EQ(jet.Bytea(hash)).AND(t.Kind.EQ(jet.String(string(domain.DeviceRefresh))))

	var m model.DeviceTokens

	err := r.db.WithinTx(ctx, func(ctx context.Context) error {
		var locked []model.Devices

		err := jet.SELECT(d.ID).FROM(d.INNER_JOIN(t, t.DeviceID.EQ(d.ID))).WHERE(refresh).
			FOR(jet.UPDATE().OF(d)).QueryContext(ctx, r.db.conn(ctx), &locked)
		if err != nil {
			return err
		}

		if len(locked) == 0 {
			return domain.ErrNotFound
		}

		err = t.UPDATE(t.UsedAt).SET(jet.TimestampzT(at)).
			WHERE(refresh.AND(t.UsedAt.IS_NULL())).
			RETURNING(t.AllColumns).
			QueryContext(ctx, r.db.conn(ctx), &m)
		if err == nil {
			m.UsedAt = nil // unused until now

			return nil
		}

		if !errors.Is(err, qrm.ErrNoRows) {
			return err
		}

		return notFound(jet.SELECT(t.AllColumns).FROM(t).WHERE(refresh).QueryContext(ctx, r.db.conn(ctx), &m))
	})
	if err != nil {
		return domain.DeviceToken{}, err
	}

	return toDeviceToken(m), nil
}

func (r *Devices) Access(ctx context.Context, hash []byte, at time.Time) (domain.DeviceToken, error) {
	t := table.DeviceTokens
	access := t.Hash.EQ(jet.Bytea(hash)).AND(t.Kind.EQ(jet.String(string(domain.DeviceAccess))))

	read := func() (model.DeviceTokens, error) {
		var m model.DeviceTokens

		err := jet.SELECT(t.AllColumns).FROM(t).WHERE(access).QueryContext(ctx, r.db.conn(ctx), &m)

		return m, notFound(err)
	}

	m, err := read()
	if err != nil || m.UsedAt != nil {
		return toDeviceToken(m), err
	}

	// Its first use, noted before it counts: Repeat, which would drop it, waits for this or
	// has dropped it, and then it is not there to read again.
	_, err = t.UPDATE(t.UsedAt).SET(jet.TimestampzT(at)).WHERE(access.AND(t.UsedAt.IS_NULL())).
		ExecContext(ctx, r.db.conn(ctx))
	if err != nil {
		return domain.DeviceToken{}, err
	}

	m, err = read()

	return toDeviceToken(m), err
}

func (r *Devices) Repeat(ctx context.Context, hash []byte) (bool, error) {
	t := table.DeviceTokens
	given := t.Parent.EQ(jet.Bytea(hash))
	repeated := false

	err := r.db.WithinTx(ctx, func(ctx context.Context) error {
		var tokens []model.DeviceTokens

		// Locked, so an access token's first use is seen here, or finds the token gone.
		err := jet.SELECT(t.AllColumns).FROM(t).WHERE(given).FOR(jet.UPDATE()).QueryContext(ctx, r.db.conn(ctx), &tokens)
		if err != nil {
			return err
		}

		if len(tokens) == 0 || slices.ContainsFunc(tokens, func(m model.DeviceTokens) bool { return m.UsedAt != nil }) {
			return nil
		}

		_, err = t.DELETE().WHERE(given.AND(t.Kind.EQ(jet.String(string(domain.DeviceAccess))))).ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		_, err = t.UPDATE(t.Superseded).SET(jet.Bool(true)).WHERE(given).ExecContext(ctx, r.db.conn(ctx))
		repeated = err == nil

		return err
	})

	return repeated, err
}

func (r *Devices) SavePairing(ctx context.Context, user domain.UserID, hash []byte, expires time.Time) error {
	uid, err := parseID(user)
	if err != nil {
		return err
	}

	t := table.DevicePairingCodes

	_, err = t.INSERT(t.AllColumns).
		MODEL(model.DevicePairingCodes{CodeHash: hash, UserID: uid, ExpiresAt: expires}).
		ON_CONFLICT(t.UserID).
		DO_UPDATE(jet.SET(t.CodeHash.SET(t.EXCLUDED.CodeHash), t.ExpiresAt.SET(t.EXCLUDED.ExpiresAt))).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *Devices) TakePairing(ctx context.Context, hash []byte, now time.Time) (domain.UserID, error) {
	t := table.DevicePairingCodes

	var m model.DevicePairingCodes

	// Deleted whether or not it expired: either way it cannot be used again.
	err := t.DELETE().WHERE(t.CodeHash.EQ(jet.Bytea(hash))).RETURNING(t.AllColumns).
		QueryContext(ctx, r.db.conn(ctx), &m)
	if err != nil {
		return "", notFound(err)
	}

	if !m.ExpiresAt.After(now) {
		return "", domain.ErrNotFound
	}

	return domain.UserID(m.UserID.String()), nil
}

func (r *Devices) SaveNonce(ctx context.Context, id domain.DeviceID, hash []byte, expires time.Time) error {
	did, err := parseID(id)
	if err != nil {
		return err
	}

	t := table.DeviceNonces

	_, err = t.INSERT(t.AllColumns).MODEL(model.DeviceNonces{NonceHash: hash, DeviceID: did, ExpiresAt: expires}).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *Devices) TakeNonce(ctx context.Context, id domain.DeviceID, hash []byte, now time.Time) error {
	did, err := parseID(id)
	if err != nil {
		return err
	}

	t := table.DeviceNonces

	var m model.DeviceNonces

	// Deleted whether or not it expired, and only the device's own.
	err = t.DELETE().WHERE(t.NonceHash.EQ(jet.Bytea(hash)).AND(t.DeviceID.EQ(jet.UUID(did)))).RETURNING(t.AllColumns).
		QueryContext(ctx, r.db.conn(ctx), &m)
	if err != nil {
		return notFound(err)
	}

	if !m.ExpiresAt.After(now) {
		return domain.ErrNotFound
	}

	return nil
}

func (r *Devices) Prune(ctx context.Context, now, before time.Time) (int64, error) {
	var total int64

	count := func(res sql.Result, err error) error {
		if err != nil {
			return err
		}

		n, err := res.RowsAffected()
		total += n

		return err
	}

	at, old, conn := jet.TimestampzT(now), jet.TimestampzT(before), r.db.conn(ctx)
	t := table.DeviceTokens

	// A used refresh token is kept only to tell a copy, and only as long as its phone.
	if err := count(t.DELETE().WHERE(t.ExpiresAt.LT_EQ(at).OR(t.UsedAt.LT(old))).ExecContext(ctx, conn)); err != nil {
		return total, err
	}

	if err := count(table.DevicePairingCodes.DELETE().WHERE(table.DevicePairingCodes.ExpiresAt.LT_EQ(at)).ExecContext(ctx, conn)); err != nil {
		return total, err
	}

	if err := count(table.DeviceNonces.DELETE().WHERE(table.DeviceNonces.ExpiresAt.LT_EQ(at)).ExecContext(ctx, conn)); err != nil {
		return total, err
	}

	d := table.Devices
	err := count(d.DELETE().WHERE(d.RevokedAt.LT(old).OR(d.RefreshedAt.LT(old))).ExecContext(ctx, conn))

	return total, err
}

func toDevice(m model.Devices) domain.Device {
	return domain.Device{
		ID: domain.DeviceID(m.ID.String()), UserID: domain.UserID(m.UserID.String()), Name: m.Name,
		Platform: domain.DevicePlatform(m.Platform), SigningKey: m.SigningKey, CreatedAt: m.CreatedAt.UTC(),
		LastSeenAt: m.LastSeenAt.UTC(), RefreshedAt: m.RefreshedAt.UTC(), RevokedAt: timeOf(m.RevokedAt),
	}
}

func toDeviceToken(m model.DeviceTokens) domain.DeviceToken {
	out := domain.DeviceToken{
		DeviceID: domain.DeviceID(m.DeviceID.String()), Kind: domain.DeviceTokenKind(m.Kind),
		CreatedAt: m.CreatedAt.UTC(), ExpiresAt: m.ExpiresAt.UTC(), UsedAt: timeOf(m.UsedAt), Superseded: m.Superseded,
	}

	if m.Parent != nil {
		out.Parent = *m.Parent
	}

	return out
}
