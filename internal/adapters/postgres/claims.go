package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	jet "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"
	"github.com/google/uuid"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/model"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/table"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// The entries of a Throttle or Only new that counts an item once an order of it fills
// (see domain.Claim): pending in node_memory, named by their claim, held by the run that
// made them while it is under way.

var errMixedClaims = errors.New("claims of more than one node, or key, at once")

// claimChunk is how many claims' entries one statement writes: 9 values each, within the
// 65,535 one statement takes.
const claimChunk = 5000

func (r *NodeMemory) AdmitClaims(ctx context.Context, run domain.ExecutionID, claims []domain.Claim, limit int, since, now time.Time) ([]domain.ClaimID, error) {
	if len(claims) == 0 {
		return nil, nil
	}

	first := claims[0]
	for _, c := range claims {
		if c.WorkflowID != first.WorkflowID || c.NodeID != first.NodeID || c.Key != first.Key {
			return nil, errMixedClaims
		}
	}

	wid, err := parseID(first.WorkflowID)
	if err != nil {
		return nil, err
	}

	m := table.NodeMemory

	var admitted []domain.ClaimID

	err = r.db.WithinTx(ctx, func(ctx context.Context) error {
		// One count at a time per key, so two runs at once cannot both fill the last place.
		if err := r.lockKey(ctx, first.WorkflowID, first.NodeID, first.Key); err != nil {
			return err
		}

		held, err := r.held(ctx, wid, first.NodeID, first.Key, since, now)
		if err != nil {
			return err
		}

		room := limit - held
		if room <= 0 {
			return nil
		}

		let := claims[:min(room, len(claims))]
		rows := make([]model.NodeMemory, len(let))

		for i, c := range let {
			rows[i] = pendingRow(wid, c, string(c.ID), run)
			admitted = append(admitted, c.ID)
		}

		for part := range slices.Chunk(rows, claimChunk) {
			if _, err := m.INSERT(m.AllColumns).MODELS(part).ON_CONFLICT(m.WorkflowID, m.NodeID, m.Key, m.Member).DO_NOTHING().
				ExecContext(ctx, r.db.conn(ctx)); err != nil {
				return err
			}
		}

		return r.trim(ctx, wid, first.NodeID)
	})
	if err != nil {
		return nil, err
	}

	return admitted, nil
}

func (r *NodeMemory) RememberClaims(ctx context.Context, run domain.ExecutionID, claims []domain.Claim) ([]domain.ClaimID, error) {
	if len(claims) == 0 {
		return nil, nil
	}

	first := claims[0]

	wid, err := parseID(first.WorkflowID)
	if err != nil {
		return nil, err
	}

	var (
		unique []domain.Claim
		rows   []model.NodeMemory
		seen   = make(map[string]bool, len(claims))
	)

	for _, c := range claims {
		if c.WorkflowID != first.WorkflowID || c.NodeID != first.NodeID {
			return nil, errMixedClaims
		}

		if !seen[c.Key] {
			seen[c.Key] = true
			unique = append(unique, c)
			rows = append(rows, pendingRow(wid, c, "", run))
		}
	}

	m := table.NodeMemory

	var fresh []domain.ClaimID

	err = r.db.WithinTx(ctx, func(ctx context.Context) error {
		// New keys go in; one held but expired, and not pending, is remembered again.
		var got []model.NodeMemory

		for part := range slices.Chunk(rows, claimChunk) {
			var some []model.NodeMemory

			err := m.INSERT(m.AllColumns).MODELS(part).
				ON_CONFLICT(m.WorkflowID, m.NodeID, m.Key, m.Member).
				DO_UPDATE(jet.SET(
					m.At.SET(m.EXCLUDED.At), m.ExpiresAt.SET(m.EXCLUDED.ExpiresAt), m.Claim.SET(m.EXCLUDED.Claim),
					m.Pending.SET(m.EXCLUDED.Pending), m.Run.SET(m.EXCLUDED.Run),
				).WHERE(m.ExpiresAt.LT_EQ(m.EXCLUDED.At).AND(m.Pending.IS_FALSE()))).
				RETURNING(m.Key).
				QueryContext(ctx, r.db.conn(ctx), &some)
			if err != nil && !errors.Is(err, qrm.ErrNoRows) {
				return err
			}

			got = append(got, some...)
		}

		if len(got) == 0 {
			return nil
		}

		returned := make(map[string]bool, len(got))
		for _, g := range got {
			returned[g.Key] = true
		}

		for _, c := range unique {
			if returned[c.Key] {
				fresh = append(fresh, c.ID)
			}
		}

		return r.trim(ctx, wid, first.NodeID)
	})

	return fresh, err
}

// pendingRow is a claim's entry, pending, held by run.
func pendingRow(wid uuid.UUID, c domain.Claim, member string, run domain.ExecutionID) model.NodeMemory {
	id := string(c.ID)

	row := model.NodeMemory{
		WorkflowID: wid, NodeID: string(c.NodeID), Key: c.Key, Member: member, At: c.At, ExpiresAt: c.Until,
		Claim: &id, Pending: true,
	}

	if u, err := uuid.Parse(string(run)); err == nil {
		row.Run = &u
	}

	return row
}

func (r *NodeMemory) Commit(ctx context.Context, ids []domain.ClaimID, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}

	m := table.NodeMemory

	// Remembered from at for as long as it was to be from when it passed: SET reads the
	// row as it was.
	_, err := m.UPDATE().
		SET(
			m.ExpiresAt.SET(jet.RawTimestampz("#at::timestamptz + (expires_at - at)", jet.RawArgs{"#at": at})),
			m.At.SET(jet.TimestampzT(at)),
			m.Pending.SET(jet.Bool(false)),
			m.Run.SET(jet.StringExp(jet.NULL)),
		).
		WHERE(m.Claim.IN(claimIDs(ids)...).AND(m.Pending.IS_TRUE())).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *NodeMemory) Release(ctx context.Context, ids []domain.ClaimID) error {
	if len(ids) == 0 {
		return nil
	}

	m := table.NodeMemory

	_, err := m.DELETE().
		WHERE(m.Claim.IN(claimIDs(ids)...).AND(m.Pending.IS_TRUE()).AND(m.Run.IS_NULL())).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *NodeMemory) EndRun(ctx context.Context, run domain.ExecutionID) ([]domain.ClaimID, error) {
	rid, err := uuid.Parse(string(run))
	if err != nil {
		return nil, nil // a run with no ID of ours holds nothing
	}

	m := table.NodeMemory

	var got []model.NodeMemory

	err = m.UPDATE().SET(m.Run.SET(jet.StringExp(jet.NULL))).
		WHERE(m.Run.EQ(jet.UUID(rid))).
		RETURNING(m.Claim).
		QueryContext(ctx, r.db.conn(ctx), &got)
	if err != nil && !errors.Is(err, qrm.ErrNoRows) {
		return nil, err
	}

	return claimsOf(got), nil
}

func (r *NodeMemory) Orphans(ctx context.Context) ([]domain.ClaimID, error) {
	m, w := table.NodeMemory, table.Waits

	var got []model.NodeMemory

	err := r.db.WithinTx(ctx, func(ctx context.Context) error {
		_, err := m.UPDATE().SET(m.Run.SET(jet.StringExp(jet.NULL))).
			WHERE(m.Run.IS_NOT_NULL().AND(m.Run.NOT_IN(jet.SELECT(w.ExecutionID).FROM(w)))).
			ExecContext(ctx, r.db.conn(ctx))
		if err != nil {
			return err
		}

		err = m.SELECT(m.Claim).FROM(m).
			WHERE(m.Pending.IS_TRUE().AND(m.Run.IS_NULL())).
			QueryContext(ctx, r.db.conn(ctx), &got)
		if errors.Is(err, qrm.ErrNoRows) {
			return nil
		}

		return err
	})

	return claimsOf(got), err
}

func claimIDs(ids []domain.ClaimID) []jet.Expression {
	out := make([]jet.Expression, len(ids))
	for i, id := range ids {
		out[i] = jet.String(string(id))
	}

	return out
}

func claimsOf(rows []model.NodeMemory) []domain.ClaimID {
	var out []domain.ClaimID

	for _, row := range rows {
		if row.Claim != nil {
			out = append(out, domain.ClaimID(*row.Claim))
		}
	}

	return out
}

// claimsDoc is an order's claims as kept: NULL for none, and whether one is pending.
func claimsDoc(claims []domain.Claim) (*string, bool, error) {
	if len(claims) == 0 {
		return nil, false, nil
	}

	raw, err := json.Marshal(claims)
	if err != nil {
		return nil, false, err
	}

	doc := string(raw)

	return &doc, slices.ContainsFunc(claims, func(c domain.Claim) bool { return c.State == domain.ClaimPending }), nil
}

func (r *Ledger) Claiming(ctx context.Context, workflow domain.WorkflowID) ([]domain.PlacedOrder, error) {
	o := table.Orders
	where := o.ClaimsPending.IS_TRUE()

	if workflow != "" {
		wid, err := parseID(workflow)
		if err != nil {
			return nil, err
		}

		where = where.AND(o.WorkflowID.EQ(jet.UUID(wid)))
	}

	return r.ordersWhere(ctx, where, o.ID.ASC())
}

func (r *Ledger) SetClaims(ctx context.Context, id domain.OrderID, claims []domain.Claim) error {
	oid, err := parseID(id)
	if err != nil {
		return err
	}

	doc, pending, err := claimsDoc(claims)
	if err != nil {
		return err
	}

	o := table.Orders

	res, err := o.UPDATE(o.Claims, o.ClaimsPending).
		MODEL(model.Orders{Claims: doc, ClaimsPending: pending}).
		WHERE(o.ID.EQ(jet.UUID(oid))).
		ExecContext(ctx, r.db.conn(ctx))

	return affectedOne(res, err)
}
