package testruns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// The ports nodes act through, each wrapping the real one: in a test run they act on its
// sandbox, and otherwise go to the real one. One that finds a sandbox it does not know
// refuses rather than act for real.

// TradingPorts are what the trading nodes, and plugins' orders, use of the trading
// service: Place order, Place orders, Cancel orders, Order activity, and what Copy sizing
// and the Risk guard read of how the workflow trades.
type TradingPorts interface {
	ports.OrderPlacer
	ports.BatchPlacer
	ports.OrderCanceller
	ports.OrderEvents
	Mode(ctx context.Context, workflow domain.WorkflowID) (domain.TradingMode, error)
	Worth(ctx context.Context, owner domain.UserID, workflow domain.WorkflowID) (decimal.Decimal, error)
	Resting(ctx context.Context, workflow domain.WorkflowID) (map[domain.MarketID]decimal.Decimal, error)
}

// Books are what Copy sizing and the Risk guard read of a workflow's books.
type Books interface {
	Holding(ctx context.Context, key domain.HoldingKey) (domain.Holding, error)
	Holdings(ctx context.Context, workflow domain.WorkflowID) ([]domain.Holding, error)
	Spent(ctx context.Context, workflow domain.WorkflowID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error)
}

var (
	_ TradingPorts = Trading{}
	_ Books        = Trading{}
)

// Trading trades as the workflow does, or in a test run on its own paper account, which
// is all it sees: the workflow's own orders, holdings and books never.
type Trading struct {
	Real  TradingPorts
	Books Books // the ledger's
}

func (t Trading) Place(ctx context.Context, req domain.OrderRequest) (domain.PlacedOrder, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return domain.PlacedOrder{}, err
	case sb != nil:
		return sb.trading.Place(ctx, req)
	}

	return t.Real.Place(ctx, req)
}

func (t Trading) PlaceBatch(ctx context.Context, reqs []domain.OrderRequest) ([]ports.PlaceResult, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.trading.PlaceBatch(ctx, reqs)
	}

	return t.Real.PlaceBatch(ctx, reqs)
}

func (t Trading) CancelOrders(ctx context.Context, c ports.CancelRequest) ([]ports.CancelResult, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.trading.CancelOrders(ctx, c)
	}

	return t.Real.CancelOrders(ctx, c)
}

// OrderEvents in a test run has none: its orders are its own, and nobody listens.
func (t Trading) OrderEvents(ctx context.Context, w domain.WorkflowID) <-chan domain.OrderEvent {
	if sb := ports.SandboxOf(ctx); sb != nil {
		ch := make(chan domain.OrderEvent)
		close(ch)

		return ch
	}

	return t.Real.OrderEvents(ctx, w)
}

func (t Trading) Mode(ctx context.Context, w domain.WorkflowID) (domain.TradingMode, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return "", err
	case sb != nil:
		return domain.ModePaper, nil
	}

	return t.Real.Mode(ctx, w)
}

func (t Trading) Worth(ctx context.Context, owner domain.UserID, w domain.WorkflowID) (decimal.Decimal, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return decimal.Zero, err
	case sb != nil:
		return sb.trading.Worth(ctx, owner, w)
	}

	return t.Real.Worth(ctx, owner, w)
}

func (t Trading) Resting(ctx context.Context, w domain.WorkflowID) (map[domain.MarketID]decimal.Decimal, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.trading.Resting(ctx, w)
	}

	return t.Real.Resting(ctx, w)
}

func (t Trading) Holding(ctx context.Context, key domain.HoldingKey) (domain.Holding, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return domain.Holding{}, err
	case sb != nil:
		return sb.ledger.Holding(ctx, key)
	}

	return t.Books.Holding(ctx, key)
}

func (t Trading) Holdings(ctx context.Context, w domain.WorkflowID) ([]domain.Holding, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.ledger.Holdings(ctx, w)
	}

	return t.Books.Holdings(ctx, w)
}

func (t Trading) Spent(ctx context.Context, w domain.WorkflowID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return decimal.Zero, err
	case sb != nil:
		return sb.ledger.Spent(ctx, w, mode, since)
	}

	return t.Books.Spent(ctx, w, mode, since)
}

var _ ports.Exposures = Exposures{}

// Exposures are what code reads of what the owner's workflows hold across markets, and
// their cap on one. In a test run, code sees the run's own paper account alone, on paper,
// with no cap: a test run is neither checked against the cap nor counted toward it.
type Exposures struct{ Real ports.Exposures }

func (e Exposures) Mode(ctx context.Context, w domain.WorkflowID) (domain.TradingMode, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return "", err
	case sb != nil:
		return domain.ModePaper, nil
	}

	return e.Real.Mode(ctx, w)
}

func (e Exposures) HoldingsAcross(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) ([]ports.MarketHolding, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.trading.HoldingsAcross(ctx, owner, mode, market)
	}

	return e.Real.HoldingsAcross(ctx, owner, mode, market)
}

func (e Exposures) MarketRoom(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (ports.MarketRoom, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return ports.MarketRoom{}, err
	case sb != nil:
		return sb.trading.MarketRoom(ctx, owner, mode, market)
	}

	return e.Real.MarketRoom(ctx, owner, mode, market)
}

// yourTelegram is where a message to the owner goes.
const yourTelegram = "your Telegram"

var _ ports.UserMessenger = Messenger{}

// Messenger writes to users, or in a test run keeps the message.
type Messenger struct{ Real ports.UserMessenger }

func (m Messenger) MessageUser(ctx context.Context, user domain.UserID, msg ports.UserMessage) error {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return err
	case sb != nil:
		sb.Capture(domain.Sent{
			NodeID: ports.NodeAt(ctx), Kind: domain.SentTelegram, To: yourTelegram,
			Payload: payload(map[string]any{"html": msg.HTML, "buttons": msg.Buttons, "silent": msg.Silent}),
		})

		return nil
	}

	return m.Real.MessageUser(ctx, user, msg)
}

var _ ports.UserAsker = Asker{}

// Asker asks users questions, or in a test run keeps the question: what answers it is the
// test run's to say.
type Asker struct{ Real ports.UserAsker }

func (a Asker) AskUser(ctx context.Context, user domain.UserID, q ports.Question) (int, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return 0, err
	case sb != nil:
		sb.Capture(domain.Sent{
			NodeID: ports.NodeAt(ctx), Kind: domain.SentQuestion, To: yourTelegram,
			Payload: payload(map[string]any{"html": q.HTML, "options": q.Options}),
		})

		return 0, nil
	}

	return a.Real.AskUser(ctx, user, q)
}

// CloseQuestion in a test run closes nothing: it sent no question.
func (a Asker) CloseQuestion(ctx context.Context, user domain.UserID, messageID int, html string) error {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return err
	case sb != nil:
		return nil
	}

	return a.Real.CloseQuestion(ctx, user, messageID, html)
}

var _ ports.QuestionReminder = Reminder{}

// Reminder reminds users of open questions; a test run has none open.
type Reminder struct{ Real ports.QuestionReminder }

func (r Reminder) RemindQuestion(ctx context.Context, user domain.UserID, wf domain.WorkflowID, messageID int, left time.Duration) error {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return err
	case sb != nil:
		return nil
	}

	return r.Real.RemindQuestion(ctx, user, wf, messageID, left)
}

var _ ports.WebhookSender = Webhooks{}

// Webhooks posts JSON to users' addresses, or in a test run keeps what it would post. Its
// headers come from a credential: their names are kept, never their values.
type Webhooks struct{ Real ports.WebhookSender }

func (w Webhooks) Post(ctx context.Context, address string, body []byte, header map[string]string) error {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return err
	case sb != nil:
		sb.Capture(domain.Sent{
			NodeID: ports.NodeAt(ctx), Kind: domain.SentWebhook, To: address, Personal: true, Method: http.MethodPost,
			Headers: slices.Sorted(maps.Keys(header)), Payload: bodyJSON(body),
		})

		return nil
	}

	return w.Real.Post(ctx, address, body, header)
}

var _ ports.HTTPRequester = HTTP{}

// HTTP makes the HTTP request node's requests. In a test run those that only read go out,
// GET, HEAD and OPTIONS; the rest are kept, and answered 204 No Content.
type HTTP struct{ Real ports.HTTPRequester }

func (h HTTP) Do(ctx context.Context, req ports.HTTPRequest) (ports.HTTPResponse, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return ports.HTTPResponse{}, err
	case sb != nil && !ports.OnlyReads(req.Method):
		Kept(sb, ports.NodeAt(ctx), req.Method, req.URL, req.Header, req.Secret, req.Body)

		return ports.HTTPResponse{Status: http.StatusNoContent}, nil
	}

	return h.Real.Do(ctx, req)
}

// Kept keeps a request a test run did not send, its secret query values hidden and its
// headers by name only, and notes the answer it got instead.
func Kept(sb ports.Sandbox, node domain.NodeID, method, address string, header map[string]string, secret []string, body []byte) {
	sb.Capture(domain.Sent{
		NodeID: node, Kind: domain.SentHTTP, To: hidden(address, secret), Method: method,
		Headers: slices.Sorted(maps.Keys(header)), Payload: bodyJSON(body),
	})

	sb.Note(node, fmt.Sprintf("Its %s was not sent: a test run sends only requests that read. It went on as if "+
		"answered 204 No Content.", method))
}

// hidden is an address with the values of its secret query parameters hidden.
func hidden(address string, secret []string) string {
	u, err := url.Parse(address)
	if err != nil || len(secret) == 0 || u.RawQuery == "" {
		return address
	}

	q := u.Query()
	for _, name := range secret {
		if q.Has(name) {
			q.Set(name, "(hidden)")
		}
	}

	u.RawQuery = q.Encode()

	return u.String()
}

// bodyJSON is a body as JSON: itself when it is JSON, its text otherwise, nothing for none.
func bodyJSON(body []byte) json.RawMessage {
	trimmed := bytes.TrimSpace(body)

	switch {
	case len(trimmed) == 0:
		return json.RawMessage("null")
	case json.Valid(trimmed):
		return json.RawMessage(trimmed)
	}

	return payload(string(body))
}

// RowChecker says which rows a dataset would refuse, as recording them does, without
// recording them.
type RowChecker func(d domain.Dataset, rows []json.RawMessage) map[int]error

var _ ports.DatasetStore = Datasets{}

// Datasets records rows to datasets and reads them, or in a test run keeps the rows it
// would record, refusing those recording would. Reads read the dataset as it is.
type Datasets struct {
	Real  ports.DatasetStore
	Check RowChecker // optional: without it, every row is kept
}

func (d Datasets) Get(ctx context.Context, owner domain.UserID, name string) (domain.Dataset, error) {
	return d.Real.Get(ctx, owner, name)
}

func (d Datasets) Record(ctx context.Context, set domain.Dataset, rows []json.RawMessage) (map[int]error, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb == nil:
		return d.Real.Record(ctx, set, rows)
	}

	refused := map[int]error{}
	if d.Check != nil {
		refused = d.Check(set, rows)
	}

	kept := make([]json.RawMessage, 0, len(rows))

	for i, r := range rows {
		if refused[i] == nil {
			kept = append(kept, r)
		}
	}

	if len(kept) > 0 {
		sb.Capture(domain.Sent{NodeID: ports.NodeAt(ctx), Kind: domain.SentDataset, To: set.Name, Payload: payload(kept)})
	}

	return refused, nil
}

// Latest and Newest read the dataset as it is, or in a backtest as it was: the rows recorded
// before its clock.
func (d Datasets) Latest(ctx context.Context, set domain.Dataset, key string) (domain.DatasetRow, error) {
	r, err := d.reads(ctx)
	if err != nil {
		return domain.DatasetRow{}, err
	}

	return r.Latest(ctx, set, key)
}

func (d Datasets) Newest(ctx context.Context, set domain.Dataset, n int) ([]domain.DatasetRow, error) {
	r, err := d.reads(ctx)
	if err != nil {
		return nil, err
	}

	return r.Newest(ctx, set, n)
}

func (d Datasets) reads(ctx context.Context) (DatasetReads, error) {
	return reader[DatasetReads](ctx, d.Real, func(p Past) DatasetReads { return p.Datasets }, "datasets")
}

var _ ports.NodeMemory = Memory{}

// Memory is what nodes remember, or in a test run the run's own, which starts empty: the
// workflow's is neither read nor changed.
type Memory struct{ Real ports.NodeMemory }

func (m Memory) of(ctx context.Context) (ports.NodeMemory, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.memory, nil
	}

	return m.Real, nil
}

func (m Memory) Remember(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, keys []string, now, expires time.Time) ([]string, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return nil, err
	}

	return mem.Remember(ctx, wf, node, keys, now, expires)
}

func (m Memory) Admit(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, key string, members []string, limit int, since, now, expires time.Time) ([]string, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return nil, err
	}

	return mem.Admit(ctx, wf, node, key, members, limit, since, now, expires)
}

func (m Memory) Gather(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, key, member string, since, now, expires time.Time) (int, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return 0, err
	}

	return mem.Gather(ctx, wf, node, key, member, since, now, expires)
}

func (m Memory) Count(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, now time.Time) (int, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return 0, err
	}

	return mem.Count(ctx, wf, node, now)
}

func (m Memory) Forget(ctx context.Context, wf domain.WorkflowID, node domain.NodeID) error {
	mem, err := m.of(ctx)
	if err != nil {
		return err
	}

	return mem.Forget(ctx, wf, node)
}

func (m Memory) ForgetOthers(ctx context.Context, wf domain.WorkflowID, keep []domain.NodeID) error {
	mem, err := m.of(ctx)
	if err != nil {
		return err
	}

	return mem.ForgetOthers(ctx, wf, keep)
}

func (m Memory) Sweep(ctx context.Context, now time.Time) (int, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return 0, err
	}

	return mem.Sweep(ctx, now)
}

func (m Memory) AdmitClaims(ctx context.Context, run domain.ExecutionID, claims []domain.Claim, limit int, since, now time.Time) ([]domain.ClaimID, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return nil, err
	}

	return mem.AdmitClaims(ctx, run, claims, limit, since, now)
}

func (m Memory) RememberClaims(ctx context.Context, run domain.ExecutionID, claims []domain.Claim) ([]domain.ClaimID, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return nil, err
	}

	return mem.RememberClaims(ctx, run, claims)
}

// Commit, Release, EndRun and Orphans are the trading service's, as orders fill and end:
// a test run's orders fill on its own trading service, which counts them in its own memory.

func (m Memory) Commit(ctx context.Context, ids []domain.ClaimID, at time.Time) error {
	mem, err := m.of(ctx)
	if err != nil {
		return err
	}

	return mem.Commit(ctx, ids, at)
}

func (m Memory) Release(ctx context.Context, ids []domain.ClaimID) error {
	mem, err := m.of(ctx)
	if err != nil {
		return err
	}

	return mem.Release(ctx, ids)
}

func (m Memory) EndRun(ctx context.Context, run domain.ExecutionID) ([]domain.ClaimID, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return nil, err
	}

	return mem.EndRun(ctx, run)
}

func (m Memory) Orphans(ctx context.Context) ([]domain.ClaimID, error) {
	mem, err := m.of(ctx)
	if err != nil {
		return nil, err
	}

	return mem.Orphans(ctx)
}

var _ ports.PluginStore = PluginStore{}

// PluginStore keeps what plugin nodes store, or in a test run the run's own, which starts
// empty: a plugin node's store counts as its memory.
type PluginStore struct{ Real ports.PluginStore }

func (p PluginStore) of(ctx context.Context) (ports.PluginStore, error) {
	sb, err := in(ctx)

	switch {
	case err != nil:
		return nil, err
	case sb != nil:
		return sb.store, nil
	}

	return p.Real, nil
}

func (p PluginStore) Get(ctx context.Context, n ports.PluginNode, key string) (json.RawMessage, bool, error) {
	s, err := p.of(ctx)
	if err != nil {
		return nil, false, err
	}

	return s.Get(ctx, n, key)
}

func (p PluginStore) Set(ctx context.Context, n ports.PluginNode, key string, value json.RawMessage, most int, now time.Time) error {
	s, err := p.of(ctx)
	if err != nil {
		return err
	}

	return s.Set(ctx, n, key, value, most, now)
}

func (p PluginStore) Delete(ctx context.Context, n ports.PluginNode, key string) error {
	s, err := p.of(ctx)
	if err != nil {
		return err
	}

	return s.Delete(ctx, n, key)
}

func (p PluginStore) Keys(ctx context.Context, n ports.PluginNode, prefix, after string, limit int) ([]string, error) {
	s, err := p.of(ctx)
	if err != nil {
		return nil, err
	}

	return s.Keys(ctx, n, prefix, after, limit)
}
