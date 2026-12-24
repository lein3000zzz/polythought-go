//go:build db

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// Each workflow's profit now and then, for today's to count from midnight.
func TestPnLMarks(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	store := postgres.NewPnLMarks(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)
	bob := seedUser(t, db, "bob@example.com", domain.RoleUser)

	hers, his := newWorkflow(alice.ID, "hers"), newWorkflow(bob.ID, "his")
	for _, w := range []domain.Workflow{hers, his} {
		require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w))
	}

	midnight := time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)
	record := func(w domain.Workflow, mode domain.TradingMode, profit string, when time.Duration) {
		t.Helper()
		require.NoError(t, store.Record(ctx, []domain.PnLSample{{WorkflowID: w.ID, Mode: mode, Since: at, Profit: num(profit), At: midnight.Add(when)}}))
	}
	between := func(owner domain.UserID, from, to time.Duration) []string {
		t.Helper()

		got, err := store.Between(ctx, owner, midnight.Add(from), midnight.Add(to))
		require.NoError(t, err)

		out := []string{}
		for _, s := range got {
			assert.True(t, s.Since.Equal(at))
			out = append(out, string(s.Mode)+" "+s.Profit.String()+" "+s.At.Format("15:04:05"))
		}

		return out
	}

	record(hers, domain.ModePaper, "1", -10*time.Minute)
	record(hers, domain.ModePaper, "2.000000000000000001", time.Second)
	record(hers, domain.ModePaper, "3", 10*time.Minute)
	record(hers, domain.ModePaper, "4", 20*time.Minute)
	record(hers, domain.ModeLive, "5", 5*time.Minute)
	record(his, domain.ModePaper, "6", 0)
	require.NoError(t, store.Record(ctx, nil))

	assert.Equal(t, []string{"paper 1 23:50:00", "live 5 00:05:00", "paper 2.000000000000000001 00:00:01", "paper 4 00:20:00"},
		between(alice.ID, -time.Hour, time.Hour), "the first of each quarter of an hour, exact, hers alone")
	assert.Equal(t, []string{"paper 1 23:50:00"}, between(alice.ID, -11*time.Minute, 0), "by when each was taken, not its quarter")
	assert.Equal(t, []string{"paper 6 00:00:00"}, between(bob.ID, -time.Hour, time.Hour))

	require.NoError(t, store.DeleteBefore(ctx, midnight))
	assert.Len(t, between(alice.ID, -time.Hour, time.Hour), 3, "the quarter before midnight is gone")

	require.NoError(t, postgres.NewWorkflows(db).Delete(ctx, alice.ID, hers.ID))
	assert.Empty(t, between(alice.ID, -time.Hour, time.Hour), "gone with the workflow")
	assert.Len(t, between(bob.ID, -time.Hour, time.Hour), 1)
}
