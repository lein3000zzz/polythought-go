package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	jet "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/model"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/gen/public/table"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var (
	_ ports.WorkflowRepository  = (*Workflows)(nil)
	_ ports.ExecutionRepository = (*Executions)(nil)
)

// definitionDoc is how a workflow's graph is stored in the definition column.
type definitionDoc struct {
	Nodes       []nodeDoc       `json:"nodes"`
	Connections []connectionDoc `json:"connections"`
	// Borrowed is what of a workflow another user wrote (A21): with its graph, as it
	// changes with it.
	Borrowed *borrowedDoc `json:"borrowed,omitempty"`
}

type borrowedDoc struct {
	Name  bool     `json:"name,omitempty"`
	Nodes []string `json:"nodes,omitempty"`
}

type nodeDoc struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	Name           string         `json:"name,omitempty"`
	Params         map[string]any `json:"params,omitempty"`
	ContinueOnFail bool           `json:"continueOnFail,omitempty"`
	Retry          *int           `json:"retry,omitempty"`
	Position       positionDoc    `json:"position,omitzero"`
	Notes          string         `json:"notes,omitempty"`
}

type positionDoc struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type connectionDoc struct {
	From     string `json:"from"`
	FromPort string `json:"fromPort"`
	To       string `json:"to"`
	ToPort   string `json:"toPort"`
}

// encodeDefinition stores a graph: a workflow's, or a shared template's.
func encodeDefinition(nodes []domain.NodeSpec, connections []domain.Connection) (string, error) {
	return encodeWorkflowDefinition(nodes, connections, domain.Borrowed{})
}

// encodeWorkflowDefinition stores a workflow's graph, with what of it another user wrote.
func encodeWorkflowDefinition(nodes []domain.NodeSpec, connections []domain.Connection, borrowed domain.Borrowed) (string, error) {
	doc := definitionDoc{
		Nodes:       make([]nodeDoc, len(nodes)),
		Connections: make([]connectionDoc, len(connections)),
	}

	for i, n := range nodes {
		doc.Nodes[i] = nodeDoc{
			ID: string(n.ID), Type: n.Type, Name: n.Name, Params: n.Params, ContinueOnFail: n.ContinueOnFail, Retry: n.Retry,
			Position: positionDoc{X: n.Position.X, Y: n.Position.Y}, Notes: n.Notes,
		}
	}

	for i, c := range connections {
		doc.Connections[i] = connectionDoc{From: string(c.From), FromPort: c.FromPort, To: string(c.To), ToPort: c.ToPort}
	}

	if borrowed.Name || len(borrowed.Nodes) > 0 {
		doc.Borrowed = &borrowedDoc{Name: borrowed.Name}
		for _, n := range borrowed.Nodes {
			doc.Borrowed.Nodes = append(doc.Borrowed.Nodes, string(n))
		}
	}

	b, err := json.Marshal(doc)

	return string(b), err
}

// decodeDefinition keeps numbers as json.Number, so parameters like 0.02 stay exact.
func decodeDefinition(raw string) ([]domain.NodeSpec, []domain.Connection, error) {
	nodes, conns, _, err := decodeWorkflowDefinition(raw)
	return nodes, conns, err
}

// decodeWorkflowDefinition is decodeDefinition with what of it another user wrote.
func decodeWorkflowDefinition(raw string) ([]domain.NodeSpec, []domain.Connection, domain.Borrowed, error) {
	var doc definitionDoc

	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()

	if err := dec.Decode(&doc); err != nil {
		return nil, nil, domain.Borrowed{}, fmt.Errorf("postgres: decode workflow definition: %w", err)
	}

	var borrowed domain.Borrowed
	if doc.Borrowed != nil {
		borrowed.Name = doc.Borrowed.Name
		for _, n := range doc.Borrowed.Nodes {
			borrowed.Nodes = append(borrowed.Nodes, domain.NodeID(n))
		}
	}

	nodes := make([]domain.NodeSpec, len(doc.Nodes))
	for i, n := range doc.Nodes {
		nodes[i] = domain.NodeSpec{
			ID: domain.NodeID(n.ID), Type: n.Type, Name: n.Name, Params: n.Params, ContinueOnFail: n.ContinueOnFail,
			Retry: n.Retry, Position: domain.CanvasPosition{X: n.Position.X, Y: n.Position.Y}, Notes: n.Notes,
		}
	}

	conns := make([]domain.Connection, len(doc.Connections))
	for i, c := range doc.Connections {
		conns[i] = domain.Connection{From: domain.NodeID(c.From), FromPort: c.FromPort, To: domain.NodeID(c.To), ToPort: c.ToPort}
	}

	return nodes, conns, borrowed, nil
}

type Workflows struct {
	db *DB
}

func NewWorkflows(db *DB) *Workflows {
	return &Workflows{db: db}
}

func (r *Workflows) Create(ctx context.Context, w domain.Workflow) error {
	m, err := toWorkflowModel(w)
	if err != nil {
		return err
	}

	_, err = table.Workflows.INSERT(table.Workflows.AllColumns).MODEL(m).ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *Workflows) Get(ctx context.Context, owner domain.UserID, id domain.WorkflowID) (domain.Workflow, error) {
	where, err := ownedWorkflow(owner, id)
	if err != nil {
		return domain.Workflow{}, err
	}

	var m model.Workflows

	err = jet.SELECT(table.Workflows.AllColumns).FROM(table.Workflows).WHERE(where).QueryContext(ctx, r.db.conn(ctx), &m)
	if err != nil {
		return domain.Workflow{}, notFound(err)
	}

	return toWorkflow(m)
}

func (r *Workflows) List(ctx context.Context, owner domain.UserID, f ports.WorkflowFilter) (ports.Page[domain.Workflow], error) {
	uid, err := parseID(owner)
	if err != nil {
		return ports.Page[domain.Workflow]{}, err
	}

	t := table.Workflows
	limit := pageLimit(f.Limit)
	where := t.OwnerID.EQ(jet.UUID(uid))

	if q := strings.TrimSpace(f.Query); q != "" {
		like := jet.String("%" + likeEscaper.Replace(strings.ToLower(q)) + "%")
		where = where.AND(jet.LOWER(t.Name).LIKE(like).OR(jet.LOWER(t.Description).LIKE(like)))
	}

	if f.Active != nil {
		where = where.AND(t.Active.EQ(jet.Bool(*f.Active)))
	}

	// The pinned in their order, all of them; the rest the newest first, a page at a time.
	order := t.ID.DESC()

	switch {
	case f.Pinned == nil:
	case *f.Pinned:
		where, order, limit = where.AND(t.Pin.IS_NOT_NULL()), t.Pin.ASC(), maxPageSize
	default:
		where = where.AND(t.Pin.IS_NULL())
	}

	if f.Cursor != "" && (f.Pinned == nil || !*f.Pinned) {
		before, err := uuid.Parse(f.Cursor)
		if err != nil {
			return ports.Page[domain.Workflow]{}, domain.ErrInvalidInput
		}

		where = where.AND(t.ID.LT(jet.UUID(before)))
	}

	var rows []model.Workflows

	err = jet.SELECT(t.AllColumns).
		FROM(t).
		WHERE(where).
		ORDER_BY(order).
		LIMIT(int64(limit)).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil {
		return ports.Page[domain.Workflow]{}, err
	}

	page := ports.Page[domain.Workflow]{Items: make([]domain.Workflow, len(rows))}

	for i, m := range rows {
		if page.Items[i], err = toWorkflow(m); err != nil {
			return ports.Page[domain.Workflow]{}, err
		}
	}

	if len(rows) == limit && (f.Pinned == nil || !*f.Pinned) {
		page.NextCursor = rows[len(rows)-1].ID.String()
	}

	return page, nil
}

// likeEscaper escapes what LIKE reads as a pattern, so a search finds it as typed.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// SetPin pins a workflow after the owner's others, or unpins it, closing the gap it
// leaves. Neither changes its version.
func (r *Workflows) SetPin(ctx context.Context, owner domain.UserID, id domain.WorkflowID, pinned bool) error {
	where, err := ownedWorkflow(owner, id)
	if err != nil {
		return err
	}

	uid, _ := parseID(owner)

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		t := table.Workflows
		owned := t.OwnerID.EQ(jet.UUID(uid))

		// The owner's workflows held while the pins move, so two pins never take one place.
		var all []model.Workflows

		err := jet.SELECT(t.ID, t.Pin).FROM(t).WHERE(owned).FOR(jet.UPDATE()).QueryContext(ctx, r.db.conn(ctx), &all)
		if err != nil {
			return err
		}

		var (
			this  *model.Workflows
			after int32
		)

		for i, m := range all {
			if m.ID.String() == string(id) {
				this = &all[i]
			}

			if m.Pin != nil && *m.Pin > after {
				after = *m.Pin
			}
		}

		if this == nil {
			return domain.ErrNotFound
		}

		switch {
		case pinned && this.Pin == nil:
			_, err = t.UPDATE(t.Pin).SET(jet.Int32(after+1)).WHERE(where).ExecContext(ctx, r.db.conn(ctx))
		case !pinned && this.Pin != nil:
			m := this
			if _, err = t.UPDATE(t.Pin).SET(jet.NULL).WHERE(where).ExecContext(ctx, r.db.conn(ctx)); err == nil {
				_, err = t.UPDATE(t.Pin).SET(t.Pin.SUB(jet.Int(1))).
					WHERE(owned.AND(t.Pin.GT(jet.Int32(*m.Pin)))).ExecContext(ctx, r.db.conn(ctx))
			}
		}

		return err
	})
}

// SetPinOrder puts the owner's pinned workflows in the order of ids, which must be every
// one of them, else domain.ErrConflict: they changed meanwhile.
func (r *Workflows) SetPinOrder(ctx context.Context, owner domain.UserID, ids []domain.WorkflowID) error {
	uid, err := parseID(owner)
	if err != nil {
		return err
	}

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		t := table.Workflows

		var rows []model.Workflows

		err := jet.SELECT(t.ID).FROM(t).WHERE(t.OwnerID.EQ(jet.UUID(uid)).AND(t.Pin.IS_NOT_NULL())).
			FOR(jet.UPDATE()).QueryContext(ctx, r.db.conn(ctx), &rows)
		if err != nil {
			return err
		}

		pinned := map[string]bool{}
		for _, m := range rows {
			pinned[m.ID.String()] = true
		}

		if len(ids) != len(pinned) {
			return domain.ErrConflict
		}

		for i, id := range ids {
			if !pinned[string(id)] {
				return domain.ErrConflict
			}

			delete(pinned, string(id)) // each once

			wid, err := uuid.Parse(string(id))
			if err != nil {
				return domain.ErrInvalidInput
			}

			_, err = t.UPDATE(t.Pin).SET(jet.Int32(int32(i+1))).
				WHERE(t.OwnerID.EQ(jet.UUID(uid)).AND(t.ID.EQ(jet.UUID(wid)))).ExecContext(ctx, r.db.conn(ctx))
			if err != nil {
				return err
			}
		}

		return nil
	})
}

// Update is a compare-and-swap on the version column.
func (r *Workflows) Update(ctx context.Context, w domain.Workflow, expectedVersion int) error {
	where, err := ownedWorkflow(w.OwnerID, w.ID)
	if err != nil {
		return err
	}

	def, err := encodeWorkflowDefinition(w.Nodes, w.Connections, w.Borrowed)
	if err != nil {
		return err
	}

	t := table.Workflows

	a := w.ActedBy

	res, err := t.UPDATE(t.Name, t.Description, t.Definition, t.Version, t.UpdatedAt, t.ActedHow, t.ActedGrant, t.ActedToken, t.ActedName, t.ActedConfirmed).
		SET(w.Name, w.Description, def, w.Version, w.UpdatedAt, string(a.How), string(a.GrantID), string(a.TokenID), a.Name, a.Confirmed).
		WHERE(where.AND(t.Version.EQ(jet.Int(int64(expectedVersion))))).
		ExecContext(ctx, r.db.conn(ctx))

	if err := affectedOne(res, err); !errors.Is(err, domain.ErrNotFound) {
		return err
	}

	// Nothing matched: either the workflow is gone or someone saved first.
	if _, getErr := r.Get(ctx, w.OwnerID, w.ID); getErr == nil {
		return domain.ErrConflict
	}

	return domain.ErrNotFound
}

func (r *Workflows) SetActive(ctx context.Context, owner domain.UserID, id domain.WorkflowID, active bool, at time.Time, by domain.Actor) error {
	where, err := ownedWorkflow(owner, id)
	if err != nil {
		return err
	}

	t := table.Workflows

	return affectedOne(t.
		UPDATE(t.Active, t.UpdatedAt, t.ActedHow, t.ActedGrant, t.ActedToken, t.ActedName, t.ActedConfirmed).
		SET(active, at, string(by.How), string(by.GrantID), string(by.TokenID), by.Name, by.Confirmed).
		WHERE(where).
		ExecContext(ctx, r.db.conn(ctx)))
}

func (r *Workflows) SetHold(ctx context.Context, owner domain.UserID, id domain.WorkflowID, hold *domain.Hold) error {
	where, err := ownedWorkflow(owner, id)
	if err != nil {
		return err
	}

	t := table.Workflows

	if hold == nil {
		return affectedOne(t.UPDATE(t.HeldAt, t.HeldBy, t.HeldReason).SET(jet.NULL, jet.NULL, "").WHERE(where).
			ExecContext(ctx, r.db.conn(ctx)))
	}

	// The admin, while their account lasts.
	var by *uuid.UUID

	if hold.By != "" {
		admin, err := uuid.Parse(string(hold.By))
		if err != nil {
			return domain.ErrInvalidInput
		}

		by = &admin
	}

	at := hold.At.UTC()

	return affectedOne(t.UPDATE(t.HeldAt, t.HeldBy, t.HeldReason).MODEL(model.Workflows{HeldAt: &at, HeldBy: by, HeldReason: hold.Reason}).
		WHERE(where).ExecContext(ctx, r.db.conn(ctx)))
}

func (r *Workflows) Delete(ctx context.Context, owner domain.UserID, id domain.WorkflowID) error {
	where, err := ownedWorkflow(owner, id)
	if err != nil {
		return err
	}

	return affectedOne(table.Workflows.DELETE().WHERE(where).ExecContext(ctx, r.db.conn(ctx)))
}

func (r *Workflows) Count(ctx context.Context, owner domain.UserID) (total, active int, err error) {
	uid, err := parseID(owner)
	if err != nil {
		return 0, 0, err
	}

	var out struct {
		Total  int64
		Active int64
	}

	err = jet.SELECT(
		jet.COUNT(jet.STAR).AS("total"),
		jet.RawInt("COUNT(*) FILTER (WHERE workflows.active)").AS("active"),
	).
		FROM(table.Workflows).
		WHERE(table.Workflows.OwnerID.EQ(jet.UUID(uid))).
		QueryContext(ctx, r.db.conn(ctx), &out)

	return int(out.Total), int(out.Active), err
}

func (r *Workflows) DeactivateAll(ctx context.Context, owner domain.UserID, at time.Time) ([]domain.WorkflowID, error) {
	uid, err := parseID(owner)
	if err != nil {
		return nil, err
	}

	var rows []model.Workflows

	t := table.Workflows

	// Off, no one is behind its runs any more (D407).
	err = t.
		UPDATE(t.Active, t.UpdatedAt, t.ActedHow, t.ActedGrant, t.ActedToken, t.ActedName, t.ActedConfirmed).
		SET(false, at, "", "", "", "", false).
		WHERE(table.Workflows.OwnerID.EQ(jet.UUID(uid)).AND(table.Workflows.Active.IS_TRUE())).
		RETURNING(table.Workflows.ID).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil {
		return nil, err
	}

	ids := make([]domain.WorkflowID, len(rows))
	for i, m := range rows {
		ids[i] = domain.WorkflowID(m.ID.String())
	}

	return ids, nil
}

// ListActive leaves out workflows of disabled users, should any still be marked active:
// disabling a user deactivates them, but this way a failure there cannot restart them.
func (r *Workflows) ListActive(ctx context.Context) ([]domain.Workflow, error) {
	var rows []model.Workflows

	err := jet.SELECT(table.Workflows.AllColumns).
		FROM(table.Workflows.INNER_JOIN(table.Users, table.Users.ID.EQ(table.Workflows.OwnerID))).
		WHERE(table.Workflows.Active.IS_TRUE().AND(table.Users.DisabledAt.IS_NULL())).
		ORDER_BY(table.Workflows.ID.ASC()).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil {
		return nil, err
	}

	out := make([]domain.Workflow, len(rows))

	for i, m := range rows {
		if out[i], err = toWorkflow(m); err != nil {
			return nil, err
		}
	}

	return out, nil
}

func ownedWorkflow(owner domain.UserID, id domain.WorkflowID) (jet.BoolExpression, error) {
	uid, err := parseID(owner)
	if err != nil {
		return nil, err
	}

	wid, err := parseID(id)
	if err != nil {
		return nil, err
	}

	return table.Workflows.ID.EQ(jet.UUID(wid)).AND(table.Workflows.OwnerID.EQ(jet.UUID(uid))), nil
}

func toWorkflowModel(w domain.Workflow) (model.Workflows, error) {
	id, err := uuid.Parse(string(w.ID))
	if err != nil {
		return model.Workflows{}, err
	}

	owner, err := uuid.Parse(string(w.OwnerID))
	if err != nil {
		return model.Workflows{}, err
	}

	def, err := encodeWorkflowDefinition(w.Nodes, w.Connections, w.Borrowed)
	if err != nil {
		return model.Workflows{}, err
	}

	return model.Workflows{
		ID:          id,
		OwnerID:     owner,
		Name:        w.Name,
		Description: w.Description,
		Active:      w.Active,
		Definition:  def,
		Pin:         pinOf(w.Pin),
		Version:     int32(w.Version),
		CreatedAt:   w.CreatedAt,
		UpdatedAt:   w.UpdatedAt,

		ActedHow: string(w.ActedBy.How), ActedGrant: string(w.ActedBy.GrantID), ActedToken: string(w.ActedBy.TokenID),
		ActedName: w.ActedBy.Name, ActedConfirmed: w.ActedBy.Confirmed,
	}, nil
}

// holdOf is a hold as kept: none while held_at is null (D435).
func holdOf(m model.Workflows) *domain.Hold {
	if m.HeldAt == nil {
		return nil
	}

	h := &domain.Hold{Reason: m.HeldReason, At: m.HeldAt.UTC()}
	if m.HeldBy != nil {
		h.By = domain.UserID(m.HeldBy.String())
	}

	return h
}

func toWorkflow(m model.Workflows) (domain.Workflow, error) {
	nodes, conns, borrowed, err := decodeWorkflowDefinition(m.Definition)
	if err != nil {
		return domain.Workflow{}, err
	}

	pin := 0
	if m.Pin != nil {
		pin = int(*m.Pin)
	}

	return domain.Workflow{
		ID:          domain.WorkflowID(m.ID.String()),
		OwnerID:     domain.UserID(m.OwnerID.String()),
		Name:        m.Name,
		Description: m.Description,
		Pin:         pin,
		Active:      m.Active,
		Nodes:       nodes,
		Connections: conns,
		Version:     int(m.Version),
		CreatedAt:   m.CreatedAt.UTC(),
		UpdatedAt:   m.UpdatedAt.UTC(),
		Borrowed:    borrowed,
		ActedBy: domain.Actor{
			GrantID: domain.GrantID(m.ActedGrant), TokenID: domain.APITokenID(m.ActedToken), Name: m.ActedName,
			How: domain.ActorHow(m.ActedHow), Confirmed: m.ActedConfirmed,
		},
		Hold: holdOf(m),
	}, nil
}

// pinOf is a pin as kept: none for 0.
func pinOf(pin int) *int32 {
	if pin <= 0 {
		return nil
	}

	p := int32(pin)

	return &p
}

func pageLimit(limit int) int {
	if limit <= 0 {
		return defaultPageSize
	}

	return min(limit, maxPageSize)
}

// runDoc is how a node run is stored in the runs column.
type runDoc struct {
	NodeID     string         `json:"nodeId"`
	Status     string         `json:"status"`
	StartedAt  time.Time      `json:"startedAt"`
	FinishedAt time.Time      `json:"finishedAt"`
	Input      map[string]int `json:"input,omitempty"`
	Output     map[string]int `json:"output,omitempty"`
	Error      string         `json:"error,omitempty"`
	Tries      int            `json:"tries,omitempty"`

	Samples map[string][]sampleDoc `json:"samples,omitempty"`
	Logs    []logDoc               `json:"logs,omitempty"`
}

type sampleDoc struct {
	JSON  json.RawMessage `json:"json,omitempty"`
	Error string          `json:"error,omitempty"`
}

type logDoc struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// testDoc is how a test run's record is stored in the test column: what it did instead of
// acting. Orders and holdings are kept as the domain has them.
type testDoc struct {
	Draft       bool                 `json:"draft,omitempty"`
	StartedWith decimal.Decimal      `json:"startedWith"`
	Cash        decimal.Decimal      `json:"cash"`
	Orders      []domain.PlacedOrder `json:"orders,omitempty"`
	Holdings    []domain.Holding     `json:"holdings,omitempty"`
	Sent        []sentDoc            `json:"sent,omitempty"`
	Notes       []noteDoc            `json:"notes,omitempty"`
	Personal    []string             `json:"personal,omitempty"`
}

type sentDoc struct {
	NodeID   string          `json:"nodeId"`
	Kind     string          `json:"kind"`
	To       string          `json:"to"`
	Personal bool            `json:"personal,omitempty"`
	Method   string          `json:"method,omitempty"`
	Headers  []string        `json:"headers,omitempty"`
	Payload  json.RawMessage `json:"payload,omitempty"`
	At       time.Time       `json:"at"`
}

// sent is what the doc keeps, its payload compacted.
func (d sentDoc) sent() domain.Sent {
	var buf bytes.Buffer
	if err := json.Compact(&buf, d.Payload); err == nil {
		d.Payload = buf.Bytes()
	}

	return domain.Sent{
		NodeID: domain.NodeID(d.NodeID), Kind: d.Kind, To: d.To, Personal: d.Personal, Method: d.Method,
		Headers: d.Headers, Payload: d.Payload, At: d.At.UTC(),
	}
}

type noteDoc struct {
	NodeID string `json:"nodeId"`
	Text   string `json:"text"`
}

// testOf is a test run's record as stored: nil for a real run.
func testOf(t *domain.TestRun) (*string, error) {
	if t == nil {
		return nil, nil
	}

	doc := testDoc{
		Draft: t.Draft, StartedWith: t.Account.StartedWith, Cash: t.Account.Cash, Orders: t.Account.Orders,
		Holdings: t.Account.Holdings, Personal: t.Personal,
	}

	for _, sent := range t.Sent {
		doc.Sent = append(doc.Sent, sentDoc{
			NodeID: string(sent.NodeID), Kind: sent.Kind, To: sent.To, Personal: sent.Personal, Method: sent.Method,
			Headers: sent.Headers, Payload: sent.Payload, At: sent.At,
		})
	}

	for _, n := range t.Notes {
		doc.Notes = append(doc.Notes, noteDoc{NodeID: string(n.NodeID), Text: n.Text})
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}

	text := string(raw)

	return &text, nil
}

// fromTestDoc is a test run's record as kept, nil for a real run's.
func fromTestDoc(raw *string) (*domain.TestRun, error) {
	if raw == nil {
		return nil, nil
	}

	dec := json.NewDecoder(strings.NewReader(*raw))
	dec.UseNumber()

	var doc testDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("postgres: decode a test run: %w", err)
	}

	t := &domain.TestRun{
		Draft: doc.Draft, Personal: doc.Personal,
		Account: domain.TestAccount{
			StartedWith: doc.StartedWith, Cash: doc.Cash, Orders: doc.Orders, Holdings: doc.Holdings,
		},
	}

	for _, sent := range doc.Sent {
		t.Sent = append(t.Sent, sent.sent())
	}

	for _, n := range doc.Notes {
		t.Notes = append(t.Notes, domain.TestNote{NodeID: domain.NodeID(n.NodeID), Text: n.Text})
	}

	return t, nil
}

type Executions struct {
	db *DB
}

func NewExecutions(db *DB) *Executions {
	return &Executions{db: db}
}

func (r *Executions) Save(ctx context.Context, e domain.Execution) error {
	id, err := uuid.Parse(string(e.ID))
	if err != nil {
		return err
	}

	wid, err := uuid.Parse(string(e.WorkflowID))
	if err != nil {
		return err
	}

	runs := make([]runDoc, len(e.Runs))
	for i, run := range e.Runs {
		runs[i] = runDoc{
			NodeID: string(run.NodeID), Status: string(run.Status), StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
			Input: run.Input, Output: run.Output, Error: run.Error, Tries: run.Tries, Samples: toSampleDocs(run.Samples),
			Logs: toLogDocs(run.Logs),
		}
	}

	raw, err := json.Marshal(runs)
	if err != nil {
		return err
	}

	test, err := testOf(e.Test)
	if err != nil {
		return err
	}

	// A backtest's run is marked as its, and goes with it.
	var backtest *uuid.UUID

	if e.Test != nil && e.Test.Backtest != "" {
		bid, err := uuid.Parse(string(e.Test.Backtest))
		if err != nil {
			return err
		}

		backtest = &bid
	}

	ex := table.Executions

	// An execution that waits is saved again when it carries on.
	_, err = ex.INSERT(ex.AllColumns).MODEL(model.Executions{
		ID:              id,
		WorkflowID:      wid,
		WorkflowVersion: int32(e.WorkflowVersion),
		TriggeredBy:     string(e.TriggeredBy),
		Status:          string(e.Status),
		StartedAt:       e.StartedAt,
		FinishedAt:      timePtr(e.FinishedAt),
		Error:           e.Error,
		Runs:            string(raw),
		WaitingOn:       string(e.WaitingOn),
		WaitingUntil:    timePtr(e.WaitingUntil),
		ByHow:           string(e.By.How),
		ByGrant:         string(e.By.GrantID),
		ByToken:         string(e.By.TokenID),
		ByName:          e.By.Name,
		ByConfirmed:     e.By.Confirmed,
		Test:            test,
		BacktestID:      backtest,
	}).
		ON_CONFLICT(ex.ID).
		DO_UPDATE(jet.SET(
			ex.Status.SET(ex.EXCLUDED.Status),
			ex.FinishedAt.SET(ex.EXCLUDED.FinishedAt),
			ex.Error.SET(ex.EXCLUDED.Error),
			ex.Runs.SET(ex.EXCLUDED.Runs),
			ex.WaitingOn.SET(ex.EXCLUDED.WaitingOn),
			ex.WaitingUntil.SET(ex.EXCLUDED.WaitingUntil),
			ex.Test.SET(ex.EXCLUDED.Test),
		)).
		ExecContext(ctx, r.db.conn(ctx))

	return err
}

func (r *Executions) RunStats(ctx context.Context, owner domain.UserID, hour, day, week time.Time) ([]domain.RunStats, error) {
	oid, err := parseID(owner)
	if err != nil {
		return nil, nil
	}

	e, w := table.Executions, table.Workflows
	theirs := w.OwnerID.EQ(jet.UUID(oid)).AND(e.Test.IS_NULL()) // test runs are kept apart
	failed := e.Status.EQ(jet.String(string(domain.ExecutionFailed)))
	inHour, inDay := e.StartedAt.GT_EQ(jet.TimestampzT(hour)), e.StartedAt.GT_EQ(jet.TimestampzT(day))
	// The rows where cond holds: CASE gives null elsewhere, which COUNT passes over. A
	// column, not a literal, as a parameter there would have no type to count.
	counted := func(cond jet.BoolExpression) jet.Expression {
		return jet.COUNT(jet.CASE().WHEN(cond).THEN(e.ID))
	}

	var counts []struct {
		Workflow   uuid.UUID `alias:"workflow"`
		HourRuns   int64     `alias:"hour_runs"`
		HourFailed int64     `alias:"hour_failed"`
		DayRuns    int64     `alias:"day_runs"`
		DayFailed  int64     `alias:"day_failed"`
		WeekRuns   int64     `alias:"week_runs"`
		WeekFailed int64     `alias:"week_failed"`
	}

	err = jet.SELECT(e.WorkflowID.AS("workflow"),
		counted(inHour).AS("hour_runs"), counted(inHour.AND(failed)).AS("hour_failed"),
		counted(inDay).AS("day_runs"), counted(inDay.AND(failed)).AS("day_failed"),
		jet.COUNT(jet.STAR).AS("week_runs"), counted(failed).AS("week_failed")).
		FROM(e.INNER_JOIN(w, w.ID.EQ(e.WorkflowID))).
		WHERE(theirs.AND(e.StartedAt.GT_EQ(jet.TimestampzT(week)))).
		GROUP_BY(e.WorkflowID).
		QueryContext(ctx, r.db.conn(ctx), &counts)
	if err != nil && !errors.Is(err, qrm.ErrNoRows) {
		return nil, err
	}

	// Each workflow's latest, by its ID, which grows with time (UUIDv7).
	var last []struct {
		Workflow   uuid.UUID  `alias:"workflow"`
		ID         uuid.UUID  `alias:"id"`
		Status     string     `alias:"status"`
		StartedAt  time.Time  `alias:"started_at"`
		FinishedAt *time.Time `alias:"finished_at"`
	}

	err = jet.SELECT(e.WorkflowID.AS("workflow"), e.ID.AS("id"), e.Status.AS("status"), e.StartedAt.AS("started_at"),
		e.FinishedAt.AS("finished_at")).
		DISTINCT(e.WorkflowID).
		FROM(e.INNER_JOIN(w, w.ID.EQ(e.WorkflowID))).
		WHERE(theirs).
		ORDER_BY(e.WorkflowID, e.ID.DESC()).
		QueryContext(ctx, r.db.conn(ctx), &last)
	if err != nil && !errors.Is(err, qrm.ErrNoRows) {
		return nil, err
	}

	by := make(map[uuid.UUID]*domain.RunStats, len(last))
	for _, l := range last {
		finished := l.FinishedAt
		if finished != nil {
			t := finished.UTC()
			finished = &t
		}

		by[l.Workflow] = &domain.RunStats{WorkflowID: domain.WorkflowID(l.Workflow.String()), Last: &domain.LastRun{
			ID: domain.ExecutionID(l.ID.String()), Status: domain.ExecutionStatus(l.Status), StartedAt: l.StartedAt.UTC(),
			FinishedAt: finished,
		}}
	}

	for _, c := range counts {
		st, ok := by[c.Workflow]
		if !ok { // deleted between the queries, or kept no latest
			st = &domain.RunStats{WorkflowID: domain.WorkflowID(c.Workflow.String())}
			by[c.Workflow] = st
		}

		st.Hour = domain.RunCounts{Runs: int(c.HourRuns), Failed: int(c.HourFailed)}
		st.Day = domain.RunCounts{Runs: int(c.DayRuns), Failed: int(c.DayFailed)}
		st.Week = domain.RunCounts{Runs: int(c.WeekRuns), Failed: int(c.WeekFailed)}
	}

	out := make([]domain.RunStats, 0, len(by))
	for _, st := range by {
		out = append(out, *st)
	}

	slices.SortFunc(out, func(a, b domain.RunStats) int { return strings.Compare(string(a.WorkflowID), string(b.WorkflowID)) })

	return out, nil
}

// List returns the newest executions first, test runs left out.
func (r *Executions) List(ctx context.Context, workflowID domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Execution], error) {
	return r.list(ctx, workflowID, f, table.Executions.Test.IS_NULL())
}

// ListTests returns the newest test runs first, backtests' runs left out.
func (r *Executions) ListTests(ctx context.Context, workflowID domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Execution], error) {
	return r.list(ctx, workflowID, f, table.Executions.Test.IS_NOT_NULL().AND(table.Executions.BacktestID.IS_NULL()))
}

// BacktestRuns returns a backtest's runs that f keeps, the newest first.
func (r *Executions) BacktestRuns(ctx context.Context, workflowID domain.WorkflowID, backtest domain.BacktestID, f ports.RunFilter) (ports.Page[domain.Execution], error) {
	bid, err := parseID(backtest)
	if err != nil {
		return ports.Page[domain.Execution]{}, err
	}

	ex := table.Executions
	where := ex.BacktestID.EQ(jet.UUID(bid))

	if f.Status != "" {
		where = where.AND(ex.Status.EQ(jet.String(string(f.Status))))
	}

	if !f.From.IsZero() {
		where = where.AND(ex.StartedAt.GT_EQ(jet.TimestampzT(f.From.UTC())))
	}

	if !f.To.IsZero() {
		where = where.AND(ex.StartedAt.LT(jet.TimestampzT(f.To.UTC())))
	}

	if len(f.Skipped) > 0 {
		// A node a backtest skips is recorded as having gone through, its items unchanged.
		var anyOf jet.BoolExpression

		for _, node := range f.Skipped {
			doc, err := json.Marshal([]map[string]string{{"nodeId": string(node), "status": string(domain.NodeRunSucceeded)}})
			if err != nil {
				return ports.Page[domain.Execution]{}, err
			}

			has := jet.RawBool("executions.runs @> #doc::jsonb", jet.RawArgs{"#doc": string(doc)})
			if anyOf == nil {
				anyOf = has
			} else {
				anyOf = anyOf.OR(has)
			}
		}

		where = where.AND(anyOf)
	}

	return r.list(ctx, workflowID, f.PageFilter, where)
}

// BacktestSent returns what a backtest's runs would have sent that f keeps, the oldest
// first: a run's in the order it sent them.
func (r *Executions) BacktestSent(ctx context.Context, workflowID domain.WorkflowID, backtest domain.BacktestID, f ports.SentFilter) (ports.Page[ports.SentRow], error) {
	wid, err := parseID(workflowID)
	if err != nil {
		return ports.Page[ports.SentRow]{}, err
	}

	bid, err := parseID(backtest)
	if err != nil {
		return ports.Page[ports.SentRow]{}, err
	}

	limit := pageLimit(f.Limit)
	args := []any{wid, bid, limit}
	where := `e.workflow_id = $1 AND e.backtest_id = $2`

	if f.NodeID != "" {
		args = append(args, string(f.NodeID))
		where += fmt.Sprintf(` AND s.value->>'nodeId' = $%d`, len(args))
	}

	if f.Kind != "" {
		args = append(args, f.Kind)
		where += fmt.Sprintf(` AND s.value->>'kind' = $%d`, len(args))
	}

	// The cursor is the last one's run and place in it.
	if f.Cursor != "" {
		run, at, ok := strings.Cut(f.Cursor, ".")
		after, err := uuid.Parse(run)
		place, perr := strconv.ParseInt(at, 10, 64)

		if !ok || err != nil || perr != nil {
			return ports.Page[ports.SentRow]{}, domain.ErrInvalidInput
		}

		args = append(args, after, place)
		where += fmt.Sprintf(` AND (e.id, s.place) > ($%d, $%d)`, len(args)-1, len(args))
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, `
		SELECT e.id, s.place, s.value, COALESCE(e.test->'personal', '[]'::jsonb)
		FROM executions e
		CROSS JOIN LATERAL jsonb_array_elements(COALESCE(e.test->'sent', '[]'::jsonb)) WITH ORDINALITY AS s(value, place)
		WHERE `+where+`
		ORDER BY e.id, s.place
		LIMIT $3`, args...)
	if err != nil {
		return ports.Page[ports.SentRow]{}, err
	}
	defer func() { _ = rows.Close() }()

	page := ports.Page[ports.SentRow]{Items: []ports.SentRow{}}

	var (
		last  uuid.UUID
		place int64
	)

	for rows.Next() {
		var (
			value, personal string
			doc             sentDoc
			row             ports.SentRow
		)

		if err := rows.Scan(&last, &place, &value, &personal); err != nil {
			return ports.Page[ports.SentRow]{}, err
		}

		if err := json.Unmarshal([]byte(value), &doc); err != nil {
			return ports.Page[ports.SentRow]{}, fmt.Errorf("postgres: decode what a run would have sent: %w", err)
		}

		if err := json.Unmarshal([]byte(personal), &row.Personal); err != nil {
			return ports.Page[ports.SentRow]{}, fmt.Errorf("postgres: decode a run's personal values: %w", err)
		}

		row.Run, row.Sent = domain.ExecutionID(last.String()), doc.sent()
		page.Items = append(page.Items, row)
	}

	if err := rows.Err(); err != nil {
		return ports.Page[ports.SentRow]{}, err
	}

	if len(page.Items) == limit {
		page.NextCursor = fmt.Sprintf("%s.%d", last, place)
	}

	return page, nil
}

func (r *Executions) list(ctx context.Context, workflowID domain.WorkflowID, f ports.PageFilter, kind jet.BoolExpression) (ports.Page[domain.Execution], error) {
	wid, err := parseID(workflowID)
	if err != nil {
		return ports.Page[domain.Execution]{}, err
	}

	limit := pageLimit(f.Limit)
	where := table.Executions.WorkflowID.EQ(jet.UUID(wid)).AND(kind)

	if f.Cursor != "" {
		before, err := uuid.Parse(f.Cursor)
		if err != nil {
			return ports.Page[domain.Execution]{}, domain.ErrInvalidInput
		}

		where = where.AND(table.Executions.ID.LT(jet.UUID(before)))
	}

	var rows []model.Executions

	err = jet.SELECT(table.Executions.AllColumns).
		FROM(table.Executions).
		WHERE(where).
		ORDER_BY(table.Executions.ID.DESC()).
		LIMIT(int64(limit)).
		QueryContext(ctx, r.db.conn(ctx), &rows)
	if err != nil {
		return ports.Page[domain.Execution]{}, err
	}

	page := ports.Page[domain.Execution]{Items: make([]domain.Execution, len(rows))}

	for i, m := range rows {
		if page.Items[i], err = toExecution(m); err != nil {
			return ports.Page[domain.Execution]{}, err
		}
	}

	if len(rows) == limit {
		page.NextCursor = rows[len(rows)-1].ID.String()
	}

	return page, nil
}

func (r *Executions) Get(ctx context.Context, workflowID domain.WorkflowID, id domain.ExecutionID) (domain.Execution, error) {
	wid, err := parseID(workflowID)
	if err != nil {
		return domain.Execution{}, err
	}

	eid, err := parseID(id)
	if err != nil {
		return domain.Execution{}, err
	}

	var m model.Executions

	err = jet.SELECT(table.Executions.AllColumns).
		FROM(table.Executions).
		WHERE(table.Executions.ID.EQ(jet.UUID(eid)).AND(table.Executions.WorkflowID.EQ(jet.UUID(wid)))).
		QueryContext(ctx, r.db.conn(ctx), &m)
	if err != nil {
		return domain.Execution{}, notFound(err)
	}

	return toExecution(m)
}

// DeleteTestsBefore deletes test runs that finished before then. Backtests' runs go with
// their backtests: their times are simulated ones, in the past.
func (r *Executions) DeleteTestsBefore(ctx context.Context, before time.Time) (int64, error) {
	ex := table.Executions

	res, err := ex.DELETE().
		WHERE(ex.Test.IS_NOT_NULL().AND(ex.BacktestID.IS_NULL()).AND(ex.FinishedAt.LT(jet.TimestampzT(before)))).
		ExecContext(ctx, r.db.conn(ctx))
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

// DeleteFinishedBefore deletes executions that finished before then, but backtests' runs,
// which go with their backtests.
func (r *Executions) DeleteFinishedBefore(ctx context.Context, before time.Time) (int64, error) {
	res, err := table.Executions.DELETE().
		WHERE(table.Executions.FinishedAt.LT(jet.TimestampzT(before)).AND(table.Executions.BacktestID.IS_NULL())).
		ExecContext(ctx, r.db.conn(ctx))
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

func toExecution(m model.Executions) (domain.Execution, error) {
	var runs []runDoc
	if err := json.Unmarshal([]byte(m.Runs), &runs); err != nil {
		return domain.Execution{}, fmt.Errorf("postgres: decode execution runs: %w", err)
	}

	test, err := fromTestDoc(m.Test)
	if err != nil {
		return domain.Execution{}, err
	}

	if test != nil && m.BacktestID != nil {
		test.Backtest = domain.BacktestID(m.BacktestID.String())
	}

	e := domain.Execution{
		ID:              domain.ExecutionID(m.ID.String()),
		WorkflowID:      domain.WorkflowID(m.WorkflowID.String()),
		WorkflowVersion: int(m.WorkflowVersion),
		TriggeredBy:     domain.NodeID(m.TriggeredBy),
		Status:          domain.ExecutionStatus(m.Status),
		StartedAt:       m.StartedAt.UTC(),
		FinishedAt:      timeOf(m.FinishedAt),
		Error:           m.Error,
		Runs:            make([]domain.NodeRun, len(runs)),
		WaitingOn:       domain.NodeID(m.WaitingOn),
		WaitingUntil:    timeOf(m.WaitingUntil),
		By: domain.Actor{
			GrantID: domain.GrantID(m.ByGrant), TokenID: domain.APITokenID(m.ByToken), Name: m.ByName,
			How: domain.ActorHow(m.ByHow), Confirmed: m.ByConfirmed,
		},
		Test: test,
	}

	for i, r := range runs {
		e.Runs[i] = domain.NodeRun{
			NodeID: domain.NodeID(r.NodeID), Status: domain.NodeRunStatus(r.Status),
			StartedAt: r.StartedAt.UTC(), FinishedAt: r.FinishedAt.UTC(),
			Input: r.Input, Output: r.Output, Error: r.Error, Tries: r.Tries, Samples: fromSampleDocs(r.Samples),
			Logs: fromLogDocs(r.Logs),
		}
	}

	return e, nil
}

func toLogDocs(lines []domain.LogLine) []logDoc {
	if len(lines) == 0 {
		return nil
	}

	out := make([]logDoc, len(lines))
	for i, l := range lines {
		out[i] = logDoc{Level: l.Level, Text: l.Text}
	}

	return out
}

func fromLogDocs(docs []logDoc) []domain.LogLine {
	if len(docs) == 0 {
		return nil
	}

	out := make([]domain.LogLine, len(docs))
	for i, d := range docs {
		out[i] = domain.LogLine{Level: d.Level, Text: d.Text}
	}

	return out
}

func toSampleDocs(samples map[string][]domain.ItemSample) map[string][]sampleDoc {
	if samples == nil {
		return nil
	}

	out := make(map[string][]sampleDoc, len(samples))
	for port, list := range samples {
		for _, s := range list {
			out[port] = append(out[port], sampleDoc{JSON: s.JSON, Error: s.Error})
		}
	}

	return out
}

// fromSampleDocs compacts the items again: jsonb hands JSON back with spaces added.
func fromSampleDocs(docs map[string][]sampleDoc) map[string][]domain.ItemSample {
	if docs == nil {
		return nil
	}

	out := make(map[string][]domain.ItemSample, len(docs))
	for port, list := range docs {
		for _, d := range list {
			s := domain.ItemSample{Error: d.Error}

			if len(d.JSON) > 0 {
				var buf bytes.Buffer
				if err := json.Compact(&buf, d.JSON); err == nil {
					s.JSON = buf.Bytes()
				} else {
					s.JSON = d.JSON
				}
			}

			out[port] = append(out[port], s)
		}
	}

	return out
}
