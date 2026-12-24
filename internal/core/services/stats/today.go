package stats

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/zones"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// Today's profit is a workflow's profit now less its profit as the day started. Its profit
// already leaves out money put in or taken out: on paper it is the worth less what the
// account started with, live it is what the holdings made, no wallet read. So the
// difference leaves it out too. What it was as the day started comes from the samples the
// sampling keeps (ports.PnLMarks), the one closest to midnight. Where there is none, today's
// is not known, and says so.

const (
	// markNear is how far from midnight a sample may be to stand for it: past that, today's
	// profit would be of some other stretch of time.
	markNear = time.Hour
	// marksKept is how long samples are kept: a day of 25 hours, as the clocks go back, and
	// markNear before it, with room to spare.
	marksKept = 36 * time.Hour
)

// Today is what a workflow made since the day started.
type Today struct {
	// Known is false where its profit as the day started is not known, or a holding has no
	// price now: Profit and From are then nothing.
	Known  bool
	Profit decimal.Decimal
	// From is when it counts from: when the sample at midnight was taken, or when the
	// workflow started trading or its paper account was reset, if that was today.
	From time.Time
}

// TodayTotal adds up the workflows' profits today. One not known leaves the total not
// known: part of a sum would pass for all of it.
type TodayTotal struct {
	Profit  decimal.Decimal // of those known
	Unknown int             // the workflows whose profit today is not known
}

// Known says every workflow's is.
func (t TodayTotal) Known() bool { return t.Unknown == 0 }

func (t *TodayTotal) add(day Today) {
	if !day.Known {
		t.Unknown++
		return
	}

	t.Profit = t.Profit.Add(day.Profit)
}

func (t *TodayTotal) sum(more TodayTotal) {
	t.Profit = t.Profit.Add(more.Profit)
	t.Unknown += more.Unknown
}

// today is what a workflow whose results are r made since midnight, mark being where it
// stood then, if marked.
func today(r trading.Result, midnight time.Time, mark domain.PnLSample, marked bool) Today {
	// A holding at its cost, no price known now, is no profit to compare with.
	if r.Unpriced > 0 {
		return Today{}
	}

	// Started or reset today, it counts from nothing: on paper from the account's start or
	// reset, live from its first order.
	from := r.Since
	if r.Mode == domain.ModeLive {
		from = r.First
	}

	switch {
	case !from.IsZero() && !from.Before(midnight):
		return Today{Known: true, Profit: r.Profit, From: from}
	case marked:
		return Today{Known: true, Profit: r.Profit.Sub(mark.Profit), From: mark.At}
	default:
		return Today{}
	}
}

// marksAt are where owner's workflows stood at midnight: for each, the sample taken closest
// to it, in the mode it trades in now and counting from the same start.
func (s *Service) marksAt(ctx context.Context, owner domain.UserID, midnight time.Time, results trading.Results) (map[domain.WorkflowID]domain.PnLSample, error) {
	closest := map[domain.WorkflowID]domain.PnLSample{}

	if s.d.Marks == nil || len(results.Workflows) == 0 {
		return closest, nil
	}

	all, err := s.d.Marks.Between(ctx, owner, midnight.Add(-markNear), midnight.Add(markNear))
	if err != nil {
		return nil, err
	}

	for _, m := range all {
		r, ok := results.Workflows[m.WorkflowID]
		if !ok || r.Mode != m.Mode || !r.Since.Equal(m.Since) {
			continue
		}

		if c, ok := closest[m.WorkflowID]; !ok || m.At.Sub(midnight).Abs() < c.At.Sub(midnight).Abs() {
			closest[m.WorkflowID] = m
		}
	}

	return closest, nil
}

// loadZone is the time zone named, UTC for none.
func loadZone(name string) (*time.Location, error) {
	loc, err := zones.Load(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalidInput, err)
	}

	return loc, nil
}

// dayStart is when the day it is in loc at now started: its first moment, which is not
// 00:00 where the clocks skip that, and is the first 00:00 where they go through it twice.
func dayStart(now time.Time, loc *time.Location) time.Time {
	y, m, d := now.In(loc).Date()

	// Where 00:00 is skipped or repeated, Date may give another moment close by, so the first
	// quarter of an hour of the day is looked for: time zones change on one.
	t := time.Date(y, m, d, 0, 0, 0, 0, loc).Add(-3 * time.Hour)
	for t.Day() != d {
		t = t.Add(15 * time.Minute)
	}

	return t.UTC()
}
