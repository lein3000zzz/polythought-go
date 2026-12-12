package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// TradeArchiveService is the trade archive, markets' past trades, and what it holds, for
// admins.
type TradeArchiveService interface {
	ports.TradeArchive
	Status(ctx context.Context) (ports.ArchiveStatus, error)
}

// maxArchiveWait is the longest a request waits for the archive to fill a market.
const maxArchiveWait = 30

type archivedTradesDTO struct {
	// Trades are the oldest first. Trades of the same second come in no particular order.
	Trades []marketTradeDTO `json:"trades"`
	// NextCursor is where the next page starts; absent on the last.
	NextCursor string `json:"nextCursor,omitempty" validate:"optional"`
	// Since and Until are the window served: since no further back than the archive
	// goes, until no later than a minute ago, as Polymarket takes some seconds to list a
	// trade. Sent back as they are, they keep the window put while asking again or paging.
	Since time.Time `json:"since" format:"date-time"`
	Until time.Time `json:"until" format:"date-time"`
	// Complete says every trade of the window is held. Until it is, the pages may miss
	// trades still being filled: ask again, or wait.
	Complete bool `json:"complete"`
	// Filling says the archive is reading the market from Polymarket, or waiting for its
	// turn to.
	Filling bool `json:"filling"`
	// HeldFrom is where the trades held without a gap up to until start: how far back the
	// fill has got. Absent while none are held.
	HeldFrom *time.Time `json:"heldFrom,omitempty" validate:"optional" format:"date-time"`
	// Failed says why the market's last fill stopped short, if it did: asking again tries
	// again.
	Failed string `json:"failed,omitempty" validate:"optional"`
} // @name ArchivedTrades

type tradeArchiveStatusDTO struct {
	Markets int64 `json:"markets"`
	Trades  int64 `json:"trades"`
	// Bytes is what the trades take as the cap counts them; Disk what the archive's
	// tables take on disk, space freed but not yet reused included.
	Bytes int64 `json:"bytes"`
	Disk  int64 `json:"disk"`
	Cap   int64 `json:"cap"`
	// Running and Queued are the markets being read from Polymarket now, and those waiting
	// for their turn.
	Running int `json:"running"`
	Queued  int `json:"queued"`
} // @name TradeArchiveStatus

// getArchivedTrades are a market's past trades from the trade archive, which an admin turns
// on. What it does not hold yet it reads from Polymarket in the background.
//
//	@Summary		A market's past trades
//	@Description	A market's trades from since to until, the oldest first, a page at a time, from the trade archive. What the archive does not hold yet it reads from Polymarket in the background: the answer comes at once, or after wait seconds, with what it holds, complete saying whether that is all of them. Page through once complete is true.
//	@ID				getArchivedTrades
//	@Tags			market-data
//	@Param			market	path		string	true	"Its condition ID, 0x…"
//	@Param			since	query		string	true	"From when, RFC 3339: no further back than the archive goes, 12 months unless an admin set otherwise"	format(date-time)
//	@Param			until	query		string	false	"To when, RFC 3339: a minute ago unless said, and no later"	format(date-time)
//	@Param			limit	query		int		false	"At most this many: 1000 unless said, 10000 at most"
//	@Param			cursor	query		string	false	"Where a page before ended, its nextCursor"
//	@Param			wait	query		int		false	"Seconds to wait for trades not held yet, 30 at most: 0 unless said"
//	@Success		200		{object}	archivedTradesDTO
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"unauthenticated"
//	@Failure		403		{object}	errorBody	"trade_archive_off: an admin has not turned the archive on"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/market-data/markets/{market}/archived-trades [get]
func (s *Server) getArchivedTrades(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	q := ports.ArchiveQuery{Market: domain.MarketID(c.Param("market")), Cursor: string(c.Query("cursor"))}

	var err error

	if q.Since, err = queryTime(c, "since"); err != nil {
		s.fail(ctx, c, err)
		return
	}

	if q.Until, err = queryTime(c, "until"); err != nil {
		s.fail(ctx, c, err)
		return
	}

	if q.Limit, err = listLimit(c); err != nil {
		s.fail(ctx, c, err)
		return
	}

	if raw := string(c.Query("wait")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > maxArchiveWait {
			s.fail(ctx, c, invalidInput("wait: seconds, from 0 to 30"))
			return
		}

		q.Wait = time.Duration(n) * time.Second
	}

	page, err := s.tradeArchive.ArchivedTrades(ports.WithUser(ctx, p.User.ID), q)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := archivedTradesDTO{
		Trades: make([]marketTradeDTO, len(page.Trades)), NextCursor: page.Next, Since: page.Since, Until: page.Until,
		Complete: page.Complete, Filling: page.Filling, HeldFrom: optionalTime(page.HeldFrom), Failed: page.Failed,
	}

	for i, t := range page.Trades {
		out.Trades[i] = toMarketTradeDTO(t)
	}

	c.JSON(http.StatusOK, out)
}

// queryTime reads an RFC 3339 time from the query; zero for none.
func queryTime(c *app.RequestContext, name string) (time.Time, error) {
	raw := string(c.Query(name))
	if raw == "" {
		return time.Time{}, nil
	}

	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, invalidInput(name + ": a time like 2026-01-31T00:00:00Z")
	}

	return t, nil
}

// tradeArchiveStatus is admin only.
//
//	@Summary	What the trade archive holds
//	@ID			getTradeArchiveStatus
//	@Tags		admin
//	@Success	200	{object}	tradeArchiveStatusDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: not an admin"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/admin/trade-archive [get]
func (s *Server) tradeArchiveStatus(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)
	if !p.User.IsAdmin() {
		s.fail(ctx, c, domain.ErrForbidden)
		return
	}

	st, err := s.tradeArchive.Status(ctx)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, tradeArchiveStatusDTO{
		Markets: st.Markets, Trades: st.Trades, Bytes: st.Bytes, Disk: st.Disk, Cap: st.Cap, Running: st.Running, Queued: st.Queued,
	})
}

// hasTradeArchive answers 404 where the server has no trade archive.
func (s *Server) hasTradeArchive(ctx context.Context, c *app.RequestContext) {
	if s.tradeArchive == nil {
		s.fail(ctx, c, domain.ErrNotFound)
		c.Abort()

		return
	}

	c.Next(ctx)
}
