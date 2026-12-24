package stats_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/stats"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// marks keeps every sample, whose workflows are whose as owners says.
type marks struct {
	mu     sync.Mutex
	kept   []domain.PnLSample
	owners map[domain.WorkflowID]domain.UserID // alice's unless said
	fail   bool
}

func (m *marks) Record(_ context.Context, samples []domain.PnLSample) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.kept = append(m.kept, samples...)

	return nil
}

func (m *marks) Between(_ context.Context, owner domain.UserID, from, to time.Time) ([]domain.PnLSample, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.fail {
		return nil, errors.New("database down")
	}

	var out []domain.PnLSample

	for _, s := range m.kept {
		of, said := m.owners[s.WorkflowID]
		if !said {
			of = "alice"
		}

		if of == owner && !s.At.Before(from) && !s.At.After(to) {
			out = append(out, s)
		}
	}

	return out, nil
}

func (m *marks) DeleteBefore(_ context.Context, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.kept = slices.DeleteFunc(m.kept, func(s domain.PnLSample) bool { return s.At.Before(before) })

	return nil
}

func on(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}

	return t.UTC()
}

func paperMark(id domain.WorkflowID, since time.Time, profit string, at time.Time) domain.PnLSample {
	return domain.PnLSample{WorkflowID: id, Mode: domain.ModePaper, Since: since, Profit: d(profit), At: at}
}

// overviewOn is alice's overview at a time, of one workflow whose results are r.
func overviewOn(t *testing.T, at time.Time, zone string, r trading.Result, kept ...domain.PnLSample) stats.Overview {
	t.Helper()

	svc := stats.New(stats.Deps{
		Workflows: workflows{{ID: "wf", Name: "wf"}}, Runs: &runs{}, Trading: results{"wf": r},
		Marks: &marks{kept: kept}, Now: func() time.Time { return at },
	})

	o, err := svc.Overview(context.Background(), alice, zone)
	require.NoError(t, err)
	require.Len(t, o.Workflows, 1)
	require.NotNil(t, o.Workflows[0].Today)

	return o
}

func TestTodayStartsAtMidnightInTheZone(t *testing.T) {
	tests := []struct {
		name, zone, now, want string
	}{
		{"UTC unless said", "", "2026-10-28T12:00:00Z", "2026-10-28T00:00:00Z"},
		{"a moment before midnight, still the day before", "UTC", "2026-10-27T23:59:59Z", "2026-10-27T00:00:00Z"},
		{"at midnight, the new day", "UTC", "2026-10-28T00:00:00Z", "2026-10-28T00:00:00Z"},
		{"west, a day behind", "America/Los_Angeles", "2026-10-28T06:30:00Z", "2026-10-27T07:00:00Z"},
		{"east, a day ahead", "Asia/Tokyo", "2026-10-27T16:00:00Z", "2026-10-27T15:00:00Z"},
		{"on a quarter of an hour", "Asia/Kathmandu", "2026-10-28T12:00:00Z", "2026-10-27T18:15:00Z"},
		{"the clocks go forward: 23 hours", "America/New_York", "2026-03-09T03:30:00Z", "2026-03-08T05:00:00Z"},
		{"the clocks go back: 25 hours", "America/New_York", "2026-11-02T04:30:00Z", "2026-11-01T04:00:00Z"},
		{"the day after they went back", "America/New_York", "2026-11-02T05:30:00Z", "2026-11-02T05:00:00Z"},
		{"no 00:00, the clocks skipping it", "Africa/Cairo", "2026-04-24T12:00:00Z", "2026-04-23T22:00:00Z"},
		{"00:00 twice, the first", "America/Havana", "2026-11-01T18:00:00Z", "2026-11-01T04:00:00Z"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			midnight, started := on(tt.want), on("2026-01-01T00:00:00Z")
			o := overviewOn(t, on(tt.now), tt.zone, trading.Result{Mode: domain.ModePaper, Since: started, Profit: d("12.4")},
				paperMark("wf", started, "1", midnight.Add(-20*time.Minute)),
				paperMark("wf", started, "10.1", midnight.Add(time.Second)),
				paperMark("wf", started, "11", midnight.Add(10*time.Minute)),
			)

			assert.Equal(t, midnight, o.DayStart)
			assert.Equal(t, stats.Today{Known: true, Profit: d("2.3"), From: midnight.Add(time.Second)}, *o.Workflows[0].Today,
				"now less the sample closest to midnight")
			assert.Equal(t, "2.3", o.Paper.Today.Profit.String())
			assert.True(t, o.Paper.Today.Known())
		})
	}

	t.Run("no such zone", func(t *testing.T) {
		svc := stats.New(stats.Deps{})

		for _, zone := range []string{"Mars/Olympus", "Local", "../etc/passwd"} {
			_, err := svc.Overview(context.Background(), alice, zone)
			require.ErrorIs(t, err, domain.ErrInvalidInput, zone)
		}
	})
}

func TestToday(t *testing.T) {
	var (
		midnight = on("2026-10-28T00:00:00Z")
		paper    = trading.Result{Mode: domain.ModePaper, Since: started, Profit: d("-3")}
		live     = trading.Result{Mode: domain.ModeLive, First: started, Profit: d("5")}
	)

	liveMark := func(profit string, at time.Time) domain.PnLSample {
		return domain.PnLSample{WorkflowID: "wf", Mode: domain.ModeLive, Profit: d(profit), At: at}
	}
	with := func(r trading.Result, change func(*trading.Result)) trading.Result {
		change(&r)
		return r
	}

	tests := []struct {
		name string
		r    trading.Result
		kept []domain.PnLSample
		want stats.Today
	}{
		{"a loss", paper, []domain.PnLSample{paperMark("wf", started, "1.5", midnight)}, stats.Today{Known: true, Profit: d("-4.5"), From: midnight}},
		{"live", live, []domain.PnLSample{liveMark("5", midnight)}, stats.Today{Known: true, Profit: d("0"), From: midnight}},
		{"nothing kept, as after an upgrade: not known", paper, nil, stats.Today{}},
		{"nothing kept near midnight, the server off: not known", paper,
			[]domain.PnLSample{paperMark("wf", started, "1", midnight.Add(-61*time.Minute)), paperMark("wf", started, "1", midnight.Add(8*time.Hour))}, stats.Today{}},
		{"the closest within the hour", paper,
			[]domain.PnLSample{paperMark("wf", started, "1", midnight.Add(-time.Hour)), paperMark("wf", started, "2", midnight.Add(50*time.Minute))},
			stats.Today{Known: true, Profit: d("-5"), From: midnight.Add(50 * time.Minute)}},
		{"a holding with no price now: not known", with(paper, func(r *trading.Result) { r.Positions, r.Unpriced = 2, 1 }),
			[]domain.PnLSample{paperMark("wf", started, "1", midnight)}, stats.Today{}},
		{"kept in the other mode alone: not known", live, []domain.PnLSample{paperMark("wf", started, "1", midnight)}, stats.Today{}},
		{"a paper account reset today counts from the reset", with(paper, func(r *trading.Result) { r.Since = midnight.Add(3 * time.Hour) }),
			[]domain.PnLSample{paperMark("wf", started, "40", midnight)}, stats.Today{Known: true, Profit: d("-3"), From: midnight.Add(3 * time.Hour)}},
		{"reset just before midnight, what was kept before it is of another account", with(paper, func(r *trading.Result) { r.Since = midnight.Add(-5 * time.Minute) }),
			[]domain.PnLSample{paperMark("wf", started, "40", midnight.Add(-time.Minute)), paperMark("wf", midnight.Add(-5*time.Minute), "-1", midnight.Add(10*time.Minute))},
			stats.Today{Known: true, Profit: d("-2"), From: midnight.Add(10 * time.Minute)}},
		{"live since today counts from its first order", with(live, func(r *trading.Result) { r.First = midnight.Add(9 * time.Hour) }),
			nil, stats.Today{Known: true, Profit: d("5"), From: midnight.Add(9 * time.Hour)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := *overviewOn(t, now, "", tt.r, tt.kept...).Workflows[0].Today
			assert.Equal(t, tt.want.Known, got.Known)
			assert.Equal(t, tt.want.Profit.String(), got.Profit.String())
			assert.Equal(t, tt.want.From, got.From)
		})
	}

	t.Run("exact, whatever the decimals", func(t *testing.T) {
		r := with(paper, func(r *trading.Result) { r.Profit = d("0.3") })
		got := overviewOn(t, now, "", r, paperMark("wf", started, "0.1", midnight)).Workflows[0].Today
		assert.Equal(t, "0.2", got.Profit.String())
	})
}

func TestTodayTotals(t *testing.T) {
	midnight := on("2026-10-28T00:00:00Z")
	root := auth.Principal{User: domain.User{ID: "root", Role: domain.RoleAdmin}}
	store := &marks{
		kept: []domain.PnLSample{
			paperMark("wf-1", started, "1", midnight), paperMark("wf-2", started, "2", midnight),
			{WorkflowID: "wf-3", Mode: domain.ModeLive, Profit: d("1"), At: midnight},
			paperMark("wf-2", started, "-100", midnight.Add(time.Second)),
		},
	}
	svc := stats.New(stats.Deps{
		Workflows: workflows{{ID: "wf-1", Name: "a"}, {ID: "wf-2", Name: "b"}, {ID: "wf-3", Name: "c"}, {ID: "wf-4", Name: "d"}},
		Runs:      &runs{},
		Trading: results{
			"wf-1": {Mode: domain.ModePaper, Since: started, Profit: d("2.5")},
			"wf-2": {Mode: domain.ModePaper, Since: started, Profit: d("1")},
			"wf-3": {Mode: domain.ModeLive, First: started, Profit: d("8")},
			"wf-4": {Mode: domain.ModeLive, First: started, Profit: d("3")},
		},
		Marks: store, Users: users{alice.User, {ID: "bob"}}, Now: func() time.Time { return now },
	})

	o, err := svc.Overview(context.Background(), alice, "")
	require.NoError(t, err)

	assert.Equal(t, "0.5", o.Paper.Today.Profit.String(), "1.5 made and 1 lost")
	assert.True(t, o.Paper.Today.Known())
	assert.Equal(t, 1, o.Live.Today.Unknown, "nothing was kept of one of them")
	assert.False(t, o.Live.Today.Known(), "so what they made together is not known")
	assert.Equal(t, "UTC", o.Zone)

	in, err := svc.Instance(context.Background(), root, "Asia/Tokyo")
	require.NoError(t, err)
	assert.Equal(t, on("2026-10-27T15:00:00Z"), in.DayStart)
	assert.Equal(t, "Asia/Tokyo", in.Zone)
	assert.Equal(t, 2, in.Paper.Today.Unknown, "every user's added up: nothing near Tokyo's midnight")

	in, err = svc.Instance(context.Background(), root, "")
	require.NoError(t, err)
	assert.Equal(t, "0.5", in.Paper.Today.Profit.String())
	assert.Equal(t, 1, in.Live.Today.Unknown)

	_, err = svc.Instance(context.Background(), root, "Nowhere")
	require.ErrorIs(t, err, domain.ErrInvalidInput)
	_, _, err = svc.OverviewOf(context.Background(), root, "alice", "Nowhere")
	require.ErrorIs(t, err, domain.ErrInvalidInput)

	t.Run("another user's marks are not hers", func(t *testing.T) {
		store.owners = map[domain.WorkflowID]domain.UserID{"wf-1": "bob"}

		o, err := svc.Overview(context.Background(), alice, "")
		require.NoError(t, err)
		assert.Equal(t, 1, o.Paper.Today.Unknown)

		bobs, err := svc.Overview(context.Background(), auth.Principal{User: domain.User{ID: "bob"}}, "")
		require.NoError(t, err)
		assert.Empty(t, bobs.Workflows)
		assert.Equal(t, "0", bobs.Paper.Today.Profit.String(), "nothing traded, nothing made: known")
		assert.True(t, bobs.Paper.Today.Known())
	})

	t.Run("marks that cannot be read fail the stats", func(t *testing.T) {
		store.fail = true

		_, err := svc.Overview(context.Background(), alice, "")
		assert.ErrorContains(t, err, "database down")
	})
}

// clocked are results that follow a clock.
type clocked struct {
	at func() trading.Result
}

func (c clocked) Results(context.Context, domain.UserID) (trading.Results, error) {
	return trading.Results{Workflows: map[domain.WorkflowID]trading.Result{"wf": c.at()}}, nil
}

// The sampling keeps what today counts from, as the clock goes through midnight, and lets
// go of what no day needs.
func TestSamplingKeepsWhatTodayCountsFrom(t *testing.T) {
	clock, profit := on("2026-10-27T23:50:00Z"), "10"
	store := &marks{kept: []domain.PnLSample{paperMark("wf", started, "1", clock.Add(-37*time.Hour)), paperMark("wf", started, "2", clock.Add(-26*time.Hour))}}
	svc := stats.New(stats.Deps{
		Workflows: workflows{{ID: "wf", Name: "wf"}}, Runs: &runs{}, Owners: owners{"alice"},
		Trading: clocked{func() trading.Result {
			return trading.Result{Mode: domain.ModePaper, Since: started, Profit: d(profit)}
		}},
		Extremes: &extremes{recorded: map[domain.WorkflowID]domain.PnLSample{}}, Marks: store,
		Now: func() time.Time { return clock },
	})

	sample := func() {
		ctx, cancel := context.WithCancel(context.Background())
		svc.SampleEvery(ctx, func() time.Duration {
			cancel()
			return 10 * time.Minute
		})
	}

	sample()
	require.Len(t, store.kept, 2, "the one a day and a half old is gone")

	clock, profit = on("2026-10-28T00:00:00Z"), "11"
	sample()

	clock, profit = on("2026-10-28T09:00:00Z"), "15.5"
	o, err := svc.Overview(context.Background(), alice, "")
	require.NoError(t, err)
	assert.Equal(t, "4.5", o.Paper.Today.Profit.String(), "since midnight, not ten minutes before")
}

func TestMode(t *testing.T) {
	svc := stats.New(stats.Deps{
		Workflows: workflows{
			{ID: "wf-1", Name: "a", Nodes: []domain.NodeSpec{{Type: "order"}}},
			{ID: "wf-2", Name: "b", Active: true, Nodes: []domain.NodeSpec{{Type: "order"}}},
			{ID: "wf-3", Name: "c", Nodes: []domain.NodeSpec{{Type: "log"}}},
			{ID: "wf-4", Name: "d", Nodes: []domain.NodeSpec{{Type: "order"}}},
		},
		Runs: &runs{},
		Trading: modes{
			Modes:     map[domain.WorkflowID]domain.TradingMode{"wf-2": domain.ModeLive, "wf-3": domain.ModeLive, "wf-4": domain.ModePaper},
			Workflows: map[domain.WorkflowID]trading.Result{"wf-3": {Mode: domain.ModeLive, Profit: d("1")}},
		},
		PlacesOrders: func(w domain.Workflow) bool { return w.Nodes[0].Type == "order" },
		Now:          func() time.Time { return now },
	})

	o, err := svc.Overview(context.Background(), alice, "")
	require.NoError(t, err)

	assert.Equal(t, domain.ModePaper, o.Workflows[0].Mode, "nothing said: on paper")
	assert.Equal(t, domain.ModeLive, o.Workflows[1].Mode)
	assert.Nil(t, o.Workflows[1].Trading, "live before its first order")
	assert.Nil(t, o.Workflows[1].Today)
	assert.Empty(t, o.Workflows[2].Mode, "no node of it places orders, whatever it made before")
	assert.NotNil(t, o.Workflows[2].Trading)
	assert.Equal(t, domain.ModePaper, o.Workflows[3].Mode)
}

type modes trading.Results

func (m modes) Results(context.Context, domain.UserID) (trading.Results, error) {
	return trading.Results(m), nil
}
