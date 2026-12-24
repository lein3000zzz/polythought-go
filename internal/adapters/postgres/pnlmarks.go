package postgres

import (
	"context"
	"errors"
	"time"

	jet "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/model"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/table"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.PnLMarks = (*PnLMarks)(nil)

// markSlot is how long one mark stands for: the first sample in it is kept. Every time
// zone's midnight starts one.
const markSlot = 15 * time.Minute

// PnLMarks keeps each workflow's profit and loss at each quarter of an hour, for today's.
type PnLMarks struct {
	db *DB
}

func NewPnLMarks(db *DB) *PnLMarks {
	return &PnLMarks{db: db}
}

func (r *PnLMarks) Record(ctx context.Context, samples []domain.PnLSample) error {
	if len(samples) == 0 {
		return nil
	}

	rows := make([]model.PnlMarks, 0, len(samples))

	for _, s := range samples {
		wid, err := parseID(s.WorkflowID)
		if err != nil {
			return err
		}

		at := s.At.UTC()
		rows = append(rows, model.PnlMarks{
			WorkflowID: wid, Slot: at.Truncate(markSlot), Mode: string(s.Mode), Since: s.Since.UTC(), Profit: s.Profit, At: at,
		})
	}

	t := table.PnlMarks

	_, err := t.INSERT(t.AllColumns).MODELS(rows).
		ON_CONFLICT(t.WorkflowID, t.Slot, t.Mode).DO_NOTHING().
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *PnLMarks) Between(ctx context.Context, owner domain.UserID, from, to time.Time) ([]domain.PnLSample, error) {
	oid, err := parseID(owner)
	if err != nil {
		return nil, nil
	}

	t, w := table.PnlMarks, table.Workflows

	var rows []model.PnlMarks

	// The slot bounds what is read, the first one starting before from; at says which count.
	err = jet.SELECT(t.AllColumns).FROM(t.INNER_JOIN(w, w.ID.EQ(t.WorkflowID))).
		WHERE(w.OwnerID.EQ(jet.UUID(oid)).
			AND(t.Slot.BETWEEN(jet.TimestampzT(from.UTC().Truncate(markSlot)), jet.TimestampzT(to.UTC()))).
			AND(t.At.BETWEEN(jet.TimestampzT(from.UTC()), jet.TimestampzT(to.UTC())))).
		ORDER_BY(t.WorkflowID, t.Slot, t.Mode).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil && !errors.Is(err, qrm.ErrNoRows) {
		return nil, err
	}

	out := make([]domain.PnLSample, len(rows))
	for i, m := range rows {
		out[i] = domain.PnLSample{
			WorkflowID: domain.WorkflowID(m.WorkflowID.String()), Mode: domain.TradingMode(m.Mode), Since: m.Since.UTC(),
			Profit: m.Profit, At: m.At.UTC(),
		}
	}

	return out, nil
}

func (r *PnLMarks) DeleteBefore(ctx context.Context, before time.Time) error {
	t := table.PnlMarks
	_, err := t.DELETE().WHERE(t.Slot.LT(jet.TimestampzT(before.UTC()))).ExecContext(ctx, r.db.conn(ctx))

	return err
}
