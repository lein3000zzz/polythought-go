package postgres

import (
	"context"
	"errors"

	jet "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"
	"github.com/google/uuid"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/model"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/table"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.PushTargetRepository = (*PushTargets)(nil)

// PushTargets keeps where phones take alerts. A target's auth secret, with its key enough
// to send the phone alerts it would show, is sealed by the box, bound to its device.
type PushTargets struct {
	db  *DB
	box ports.SecretBox
}

func NewPushTargets(db *DB, box ports.SecretBox) *PushTargets {
	return &PushTargets{db: db, box: box}
}

// authAAD binds a sealed auth secret to its device.
func authAAD(device uuid.UUID) []byte {
	return []byte("push_target:" + device.String() + ":auth")
}

func (r *PushTargets) PushTargets(ctx context.Context, user domain.UserID) ([]domain.PushTarget, error) {
	uid, err := parseID(user)
	if err != nil {
		return nil, err
	}

	pt := table.PushTargets

	var rows []model.PushTargets

	err = jet.SELECT(pt.AllColumns).
		FROM(pt).
		WHERE(pt.UserID.EQ(jet.UUID(uid))).
		ORDER_BY(pt.CreatedAt, pt.DeviceID).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil {
		return nil, err
	}

	out := make([]domain.PushTarget, 0, len(rows))

	for _, m := range rows {
		auth, err := r.box.Open(ctx, m.AuthSealed, authAAD(m.DeviceID))
		if err != nil {
			return nil, err
		}

		out = append(out, domain.PushTarget{
			DeviceID: domain.DeviceID(m.DeviceID.String()), UserID: domain.UserID(m.UserID.String()), Kind: domain.PushKind(m.Kind),
			Address: m.Address, P256DH: m.P256dh, Auth: auth, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
		})
	}

	return out, nil
}

// SavePushTarget holds the device's row while it saves, as Rotate does: a revocation
// waits for the save to end, and then drops the target with the device's tokens, or the
// save waits for the revocation, and finds no device. The user's row comes first, as
// RevokeAll takes it: the insert's foreign key needs it too, and taken after the device's
// the two would wait for each other.
func (r *PushTargets) SavePushTarget(ctx context.Context, t domain.PushTarget) error {
	uid, err := parseID(t.UserID)
	if err != nil {
		return err
	}

	did, err := parseID(t.DeviceID)
	if err != nil {
		return err
	}

	sealed, err := r.box.Seal(ctx, t.Auth, authAAD(did))
	if err != nil {
		return err
	}

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		u, d := table.Users, table.Devices

		var (
			users   []model.Users
			devices []model.Devices
		)

		err := jet.SELECT(u.ID).FROM(u).WHERE(u.ID.EQ(jet.UUID(uid))).
			FOR(jet.KEY_SHARE()).
			QueryContext(ctx, r.db.conn(ctx), &users)
		if err != nil && !errors.Is(err, qrm.ErrNoRows) {
			return err
		}

		err = jet.SELECT(d.ID).FROM(d).
			WHERE(d.ID.EQ(jet.UUID(did)).AND(d.UserID.EQ(jet.UUID(uid))).AND(d.RevokedAt.IS_NULL())).
			FOR(jet.SHARE()).
			QueryContext(ctx, r.db.conn(ctx), &devices)
		if err != nil && !errors.Is(err, qrm.ErrNoRows) {
			return err
		}

		if len(devices) == 0 {
			return domain.ErrNotFound // revoked, or another user's
		}

		pt := table.PushTargets

		_, err = pt.INSERT(pt.AllColumns).
			MODEL(model.PushTargets{
				DeviceID: did, UserID: uid, Kind: string(t.Kind), Address: t.Address, P256dh: t.P256DH,
				AuthSealed: sealed, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
			}).
			ON_CONFLICT(pt.DeviceID).
			DO_UPDATE(jet.SET(
				pt.Kind.SET(pt.EXCLUDED.Kind),
				pt.Address.SET(pt.EXCLUDED.Address),
				pt.P256dh.SET(pt.EXCLUDED.P256dh),
				pt.AuthSealed.SET(pt.EXCLUDED.AuthSealed),
				pt.UpdatedAt.SET(pt.EXCLUDED.UpdatedAt),
			)).
			ExecContext(ctx, r.db.conn(ctx))

		return err
	})
}

func (r *PushTargets) DeletePushTarget(ctx context.Context, device domain.DeviceID, address string) error {
	did, err := parseID(device)
	if err != nil {
		return nil // no such device, so no target of it
	}

	pt := table.PushTargets

	_, err = pt.DELETE().
		WHERE(pt.DeviceID.EQ(jet.UUID(did)).AND(pt.Address.EQ(jet.String(address)))).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *PushTargets) RemovePushTarget(ctx context.Context, user domain.UserID, device domain.DeviceID) error {
	uid, err := parseID(user)
	if err != nil {
		return nil // no such user, so no target of theirs
	}

	did, err := parseID(device)
	if err != nil {
		return nil // no such device, so no target of it
	}

	pt := table.PushTargets

	_, err = pt.DELETE().
		WHERE(pt.DeviceID.EQ(jet.UUID(did)).AND(pt.UserID.EQ(jet.UUID(uid)))).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}
