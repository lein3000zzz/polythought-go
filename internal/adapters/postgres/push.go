package postgres

import (
	"context"
	"errors"

	jet "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"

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
func authAAD(deviceID string) []byte {
	return []byte("push_target:" + deviceID + ":auth")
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
			DeviceID: m.DeviceID, UserID: domain.UserID(m.UserID.String()), Kind: domain.PushKind(m.Kind),
			Address: m.Address, P256DH: m.P256dh, Auth: auth, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
		})
	}

	return out, nil
}

func (r *PushTargets) SavePushTarget(ctx context.Context, t domain.PushTarget) error {
	uid, err := parseID(t.UserID)
	if err != nil {
		return err
	}

	sealed, err := r.box.Seal(ctx, t.Auth, authAAD(t.DeviceID))
	if err != nil {
		return err
	}

	pt := table.PushTargets

	// A device is one user's: the upsert changes a target only of the same user.
	var saved []model.PushTargets

	err = pt.INSERT(pt.AllColumns).
		MODEL(model.PushTargets{
			DeviceID: t.DeviceID, UserID: uid, Kind: string(t.Kind), Address: t.Address, P256dh: t.P256DH,
			AuthSealed: sealed, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		}).
		ON_CONFLICT(pt.DeviceID).
		DO_UPDATE(jet.SET(
			pt.Kind.SET(pt.EXCLUDED.Kind),
			pt.Address.SET(pt.EXCLUDED.Address),
			pt.P256dh.SET(pt.EXCLUDED.P256dh),
			pt.AuthSealed.SET(pt.EXCLUDED.AuthSealed),
			pt.UpdatedAt.SET(pt.EXCLUDED.UpdatedAt),
		).WHERE(pt.UserID.EQ(pt.EXCLUDED.UserID))).
		RETURNING(pt.DeviceID).
		QueryContext(ctx, r.db.conn(ctx), &saved)
	if err != nil && !errors.Is(err, qrm.ErrNoRows) {
		return err
	}

	if len(saved) == 0 {
		return domain.ErrNotFound // another user's device
	}

	return nil
}

func (r *PushTargets) DeletePushTarget(ctx context.Context, deviceID, address string) error {
	pt := table.PushTargets

	_, err := pt.DELETE().
		WHERE(pt.DeviceID.EQ(jet.String(deviceID)).AND(pt.Address.EQ(jet.String(address)))).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}
