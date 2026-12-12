package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
)

type positionDTO struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
} // @name CanvasPosition

type nodeDTO struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	Name           string         `json:"name,omitempty" validate:"optional"`
	Params         map[string]any `json:"params,omitempty" validate:"optional"`
	ContinueOnFail bool           `json:"continueOnFail,omitempty" validate:"optional"`
	// Retry is how many more times the node tries what failed, 0 to 5, waiting 1, 2, 4…
	// seconds; left out for its type's default: 3 for one that only reads, else none.
	Retry *int `json:"retry,omitempty" validate:"optional" minimum:"0" maximum:"5"`
	// Position is where the editor draws the node; it never affects execution.
	Position positionDTO `json:"position" validate:"optional"`
	// Notes explain the node to whoever reads the workflow; they never affect execution.
	Notes string `json:"notes,omitempty" validate:"optional"`
} // @name Node

func toNodeDTO(n domain.NodeSpec) nodeDTO {
	return nodeDTO{
		ID: string(n.ID), Type: n.Type, Name: n.Name, Params: n.Params, ContinueOnFail: n.ContinueOnFail, Retry: n.Retry,
		Position: positionDTO{X: n.Position.X, Y: n.Position.Y}, Notes: n.Notes,
	}
}

func (n nodeDTO) spec() domain.NodeSpec {
	return domain.NodeSpec{
		ID: domain.NodeID(n.ID), Type: n.Type, Name: n.Name, Params: n.Params, ContinueOnFail: n.ContinueOnFail, Retry: n.Retry,
		Position: domain.CanvasPosition{X: n.Position.X, Y: n.Position.Y}, Notes: n.Notes,
	}
}

type connectionDTO struct {
	From     string `json:"from"`
	FromPort string `json:"fromPort"`
	To       string `json:"to"`
	ToPort   string `json:"toPort"`
} // @name Connection

type workflowDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Description is what it does, in your words; searched with its name.
	Description string `json:"description"`
	// Pin is its place among your pinned workflows, from 1; absent when it is not pinned.
	Pin         int             `json:"pin,omitempty" validate:"optional"`
	Active      bool            `json:"active"`
	Version     int             `json:"version"`
	Nodes       []nodeDTO       `json:"nodes"`
	Connections []connectionDTO `json:"connections"`
	CreatedAt   time.Time       `json:"createdAt" format:"date-time"`
	UpdatedAt   time.Time       `json:"updatedAt" format:"date-time"`
	// ActedBy is the agent or token that switched it on, or changed it while on, named on
	// its runs until it is switched again (D407); absent for you.
	ActedBy *actorDTO `json:"actedBy,omitempty" validate:"optional"`
	// Hold is an admin's holding it off (D435): it is switched on again once they release
	// it. Absent while none does.
	Hold *holdDTO `json:"hold,omitempty" validate:"optional"`
} // @name Workflow

type holdDTO struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at" format:"date-time"`
} // @name WorkflowHold

// actorDTO is an agent or an API token that acted for you (D407), named as it was then.
type actorDTO struct {
	Kind string `json:"kind" enums:"agent,token"`
	// ID is the agent's grant, or the token: the orders' filter takes kind:id.
	ID   string `json:"id"`
	Name string `json:"name"`
	// How: it ran this by hand (run), switched its workflow on (switched_on), or changed it
	// while on (changed).
	How string `json:"how" enums:"run,switched_on,changed"`
	// Confirmed says you confirmed it first, as it waited for you (D406).
	Confirmed bool `json:"confirmed,omitempty" validate:"optional"`
} // @name Actor

func toActorDTO(a domain.Actor) *actorDTO {
	if a.IsUser() {
		return nil
	}

	kind, id := "agent", string(a.GrantID)
	if a.GrantID == "" {
		kind, id = "token", string(a.TokenID)
	}

	return &actorDTO{Kind: kind, ID: id, Name: a.Name, How: string(a.How), Confirmed: a.Confirmed}
}

func toWorkflowDTO(w domain.Workflow) workflowDTO {
	out := workflowDTO{
		ID: string(w.ID), Name: w.Name, Description: w.Description, Pin: w.Pin, Active: w.Active, Version: w.Version,
		Nodes:       make([]nodeDTO, len(w.Nodes)),
		Connections: make([]connectionDTO, len(w.Connections)),
		CreatedAt:   w.CreatedAt, UpdatedAt: w.UpdatedAt, ActedBy: toActorDTO(w.ActedBy),
	}

	if h := w.Hold; h != nil {
		out.Hold = &holdDTO{Reason: h.Reason, At: h.At}
	}

	for i, n := range w.Nodes {
		out.Nodes[i] = toNodeDTO(n)
	}

	for i, c := range w.Connections {
		out.Connections[i] = connectionDTO{From: string(c.From), FromPort: c.FromPort, To: string(c.To), ToPort: c.ToPort}
	}

	return out
}

type workflowPage struct {
	Workflows []workflowDTO `json:"workflows"`
	// NextCursor is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty" validate:"optional"`
} // @name WorkflowPage

// definitionRequest is the editable part of a workflow in create and update bodies.
type definitionRequest struct {
	Name string `json:"name"`
	// Description is what it does, up to 1,000 characters; left out keeps the one it has.
	Description *string         `json:"description,omitempty" validate:"optional"`
	Nodes       []nodeDTO       `json:"nodes"`
	Connections []connectionDTO `json:"connections"`
} // @name WorkflowDefinition

func (r definitionRequest) definition() workflows.Definition {
	def := workflows.Definition{
		Name:        r.Name,
		Description: r.Description,
		Nodes:       make([]domain.NodeSpec, len(r.Nodes)),
		Connections: make([]domain.Connection, len(r.Connections)),
	}

	for i, n := range r.Nodes {
		def.Nodes[i] = n.spec()
	}

	for i, c := range r.Connections {
		def.Connections[i] = domain.Connection{From: domain.NodeID(c.From), FromPort: c.FromPort, To: domain.NodeID(c.To), ToPort: c.ToPort}
	}

	return def
}

type updateWorkflowRequest struct {
	definitionRequest

	// Version is the version the edit started from; a newer one on the server is a conflict.
	Version int `json:"version"`
} // @name UpdateWorkflowRequest

type runRequest struct {
	// Trigger is the trigger node to start from; left out means the only manual trigger,
	// or else the only schedule, or else the only inbound webhook, and with a body or a
	// query, the only inbound webhook.
	Trigger string `json:"trigger" validate:"optional"`
	// Body is the body of the call an inbound webhook trigger runs as if it had: any JSON,
	// read as a real call's would be. For inbound webhook triggers only.
	Body any `json:"body,omitempty" validate:"optional"`
	// Query is that call's query, each name's values. For inbound webhook triggers only.
	Query map[string][]string `json:"query,omitempty" validate:"optional"`
} // @name RunRequest

// call is the call the run imitates: none, unless a body or a query was given.
func (r runRequest) call() (workflows.Call, error) {
	call := workflows.Call{Query: r.Query}

	if r.Body != nil {
		body, err := json.Marshal(r.Body)
		if err != nil {
			return workflows.Call{}, fmt.Errorf("%w: the body is not JSON", domain.ErrInvalidInput)
		}

		call.Body = body
	}

	return call, nil
}

type nodeRunDTO struct {
	NodeID     string         `json:"nodeId"`
	Status     string         `json:"status" enums:"succeeded,failed,skipped,waiting,cancelled"`
	StartedAt  time.Time      `json:"startedAt" format:"date-time"`
	FinishedAt *time.Time     `json:"finishedAt,omitempty" validate:"optional" format:"date-time"` // absent while it waits
	Input      map[string]int `json:"input,omitempty" validate:"optional"`                         // items per input port
	Output     map[string]int `json:"output,omitempty" validate:"optional"`                        // items per output port
	Error      string         `json:"error,omitempty" validate:"optional"`
	// Tries is how many times the node ran, its retries counted; absent for once.
	Tries int `json:"tries,omitempty" validate:"optional"`
	// Samples are the first items of each output port. Only runs started by hand keep
	// them, and execution lists leave them out.
	Samples map[string][]itemSampleDTO `json:"samples,omitempty" validate:"optional"`
	// Logs are the lines the node wrote as it ran, such as a code node's ctx.log calls:
	// the first 100, each cut short. The text is the code's, and may repeat what it read.
	// Execution lists leave them out.
	Logs []logLineDTO `json:"logs,omitempty" validate:"optional"`
} // @name NodeRun

// logLineDTO is a line a node wrote as it ran.
type logLineDTO struct {
	Level string `json:"level" enums:"log,info,warn,error"`
	Text  string `json:"text"`
} // @name LogLine

// itemSampleDTO is an item a node emitted, and why it failed if it went to the error port.
type itemSampleDTO struct {
	JSON  map[string]any `json:"json,omitempty" validate:"optional"`
	Error string         `json:"error,omitempty" validate:"optional"`
} // @name ItemSample

type executionDTO struct {
	ID              string       `json:"id"`
	WorkflowVersion int          `json:"workflowVersion"`
	TriggeredBy     string       `json:"triggeredBy"`
	Status          string       `json:"status" enums:"running,waiting,succeeded,failed,cancelled"`
	StartedAt       time.Time    `json:"startedAt" format:"date-time"`
	FinishedAt      *time.Time   `json:"finishedAt,omitempty" validate:"optional" format:"date-time"`
	DurationMs      int64        `json:"durationMs"`
	Error           string       `json:"error,omitempty" validate:"optional"`
	Runs            []nodeRunDTO `json:"runs"`
	// WaitingOn is the node a waiting execution paused at, and WaitingUntil when the wait
	// ends at the latest.
	WaitingOn    string     `json:"waitingOn,omitempty" validate:"optional"`
	WaitingUntil *time.Time `json:"waitingUntil,omitempty" validate:"optional" format:"date-time"`
	// By is the agent or token behind it (D407): absent for you.
	By *actorDTO `json:"by,omitempty" validate:"optional"`
	// Test is what a test run did instead of acting; absent for a real run.
	Test *testRunDTO `json:"test,omitempty" validate:"optional"`
} // @name Execution

// toExecutionDTO describes e, with the runs' item samples and logs when withSamples is set.
func toExecutionDTO(e domain.Execution, withSamples bool) executionDTO {
	out := executionDTO{
		ID: string(e.ID), WorkflowVersion: e.WorkflowVersion, TriggeredBy: string(e.TriggeredBy), Status: string(e.Status),
		StartedAt: e.StartedAt, FinishedAt: optionalTime(e.FinishedAt), DurationMs: e.Duration().Milliseconds(),
		Error: e.Error, Runs: make([]nodeRunDTO, len(e.Runs)),
		WaitingOn: string(e.WaitingOn), WaitingUntil: optionalTime(e.WaitingUntil), By: toActorDTO(e.By),
		Test: toTestRunDTO(e.Test),
	}

	for i, r := range e.Runs {
		out.Runs[i] = nodeRunDTO{
			NodeID: string(r.NodeID), Status: string(r.Status), StartedAt: r.StartedAt, FinishedAt: optionalTime(r.FinishedAt),
			Input: r.Input, Output: r.Output, Error: r.Error, Tries: r.Tries,
		}

		if withSamples {
			out.Runs[i].Samples = toSampleDTOs(r.Samples)
			out.Runs[i].Logs = toLogLineDTOs(r.Logs)
		}
	}

	return out
}

func toLogLineDTOs(lines []domain.LogLine) []logLineDTO {
	if len(lines) == 0 {
		return nil
	}

	out := make([]logLineDTO, len(lines))
	for i, l := range lines {
		out[i] = logLineDTO{Level: l.Level, Text: l.Text}
	}

	return out
}

func toSampleDTOs(samples map[string][]domain.ItemSample) map[string][]itemSampleDTO {
	if len(samples) == 0 {
		return nil
	}

	out := make(map[string][]itemSampleDTO, len(samples))
	for port, list := range samples {
		out[port] = make([]itemSampleDTO, len(list))
		for i, s := range list {
			out[port][i] = itemSampleDTO{JSON: itemJSON(s.JSON), Error: s.Error}
		}
	}

	return out
}

// itemJSON decodes a stored item for the response. Numbers stay as written, so 0.020 is
// not turned into a float. Items are objects; anything else is left out.
func itemJSON(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var item map[string]any
	if err := dec.Decode(&item); err != nil {
		return nil
	}

	return item
}

type executionPage struct {
	Executions []executionDTO `json:"executions"`
	// NextCursor is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty" validate:"optional"`
} // @name ExecutionPage

type paramDTO struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty" validate:"optional"`
	Description string `json:"description,omitempty" validate:"optional"`
	Kind        string `json:"kind" enums:"string,number,decimal,bool,list,duration,wallet,tokens,address,table,credential,code,dataset,model"`
	Required    bool   `json:"required"`
	Default     any    `json:"default,omitempty" validate:"optional"`
	// Options are the allowed values of a string, or of each element of a list.
	Options []string `json:"options,omitempty" validate:"optional"`
	// Sensitive values, like a webhook URL, are personal: sharing leaves them out.
	Sensitive bool `json:"sensitive,omitempty" validate:"optional"`
	// CredentialTypes are the kinds of credential a credential param takes: one of the
	// user's of any of them.
	CredentialTypes []string `json:"credentialTypes,omitempty" validate:"optional"`
	// Field marks a string, or each element of a list, as a path to a field of the items
	// the node receives, like spread or outcomes.0.price. FieldKinds, when present, are
	// the kinds that field may be.
	Field      bool     `json:"field,omitempty" validate:"optional"`
	FieldKinds []string `json:"fieldKinds,omitempty" validate:"optional" enums:"text,number,decimal,bool,time,list,object,any"`
	// Input, for a field, is the input port whose items it names; absent for main.
	Input string `json:"input,omitempty" validate:"optional"`
	// ModelsOf, on text, names the credential param whose key's models it suggests:
	// /credentials/{id}/models lists them. Any other name can still be typed.
	ModelsOf string `json:"modelsOf,omitempty" validate:"optional"`
	// Multiline text is several lines, a prompt, say.
	Multiline bool `json:"multiline,omitempty" validate:"optional"`
	// Columns are the cells of each row of a table, in order, keyed by name: text, a
	// whole number, a decimal, true or false, or an address, text with options being one
	// of a few choices. Only the whole table takes an expression.
	Columns []paramDTO `json:"columns,omitempty" validate:"optional"`
} // @name ParamSpec

type nodeTypeDTO struct {
	Name        string     `json:"name"`
	Label       string     `json:"label,omitempty" validate:"optional"`
	Description string     `json:"description,omitempty" validate:"optional"`
	Trigger     bool       `json:"trigger"`
	Inputs      []string   `json:"inputs"`
	Outputs     []string   `json:"outputs"`
	Params      []paramDTO `json:"params"`
	// OutputsParam names a list param whose values are more output ports, after outputs;
	// with outputsColumn, a table, that text column of each row naming a port.
	OutputsParam  string `json:"outputsParam,omitempty" validate:"optional"`
	OutputsColumn string `json:"outputsColumn,omitempty" validate:"optional"`
	// Items describes what the node emits; absent when nobody knows.
	Items *itemsDTO `json:"items,omitempty" validate:"optional"`
	// Code says it runs code its owner wrote: only users who may write code (the
	// mayWriteCode of /me) can save it.
	Code bool `json:"code"`
	// Remembers says it keeps what it saw across runs; /workflows/{id}/nodes/{node}/memory
	// says how much, and forgets it.
	Remembers bool `json:"remembers,omitempty" validate:"optional"`
	// SeesItems says its settings' expressions see items, every item it receives on
	// main, beside each one's fields; a field named items is then item.items.
	SeesItems bool `json:"seesItems,omitempty" validate:"optional"`
	// Plugin is the ID of the plugin it comes from, pluginName its name; absent for a
	// built-in. Trades says it places orders (D309).
	Plugin     string `json:"plugin,omitempty" validate:"optional"`
	PluginName string `json:"pluginName,omitempty" validate:"optional"`
	Trades     bool   `json:"trades,omitempty" validate:"optional"`
	// Reads says it only reads, so a failure is tried again 3 more times unless its
	// retry says otherwise; readsWhen, that it reads only with that param's value.
	// NoRetry says it is never retried: a retry could do what it does twice.
	Reads     bool       `json:"reads,omitempty" validate:"optional"`
	ReadsWhen *choiceDTO `json:"readsWhen,omitempty" validate:"optional"`
	NoRetry   bool       `json:"noRetry,omitempty" validate:"optional"`
} // @name NodeType

// itemsDTO describes the items a node emits on every output port: fields of its own, or
// the items it received, whole or with only the fields a list param names, or an item for
// each entry of the list a field param names, with the item's other fields. Merged names
// the param saying how a node combines its two inputs (both, either, onlyA, onlyOne or
// join), joinedAs the one naming the field that holds the second's item in a join. Named
// names the text param holding the name of its one field; alone is the value of a param
// under which a node passing items sends items of its fields alone. The error port
// carries the items received.
type itemsDTO struct {
	Fields   []fieldDTO `json:"fields"`
	Passed   bool       `json:"passed"`
	Picked   string     `json:"picked,omitempty" validate:"optional"`
	Split    string     `json:"split,omitempty" validate:"optional"`
	Merged   string     `json:"merged,omitempty" validate:"optional"`
	JoinedAs string     `json:"joinedAs,omitempty" validate:"optional"`
	Named    string     `json:"named,omitempty" validate:"optional"`
	Alone    *choiceDTO `json:"alone,omitempty" validate:"optional"`
} // @name NodeItems

// choiceDTO is one value of a param.
type choiceDTO struct {
	Param string `json:"param"`
	Value string `json:"value"`
} // @name ParamChoice

type fieldDTO struct {
	// Name is empty for a list's elements.
	Name        string   `json:"name"`
	Kind        string   `json:"kind" enums:"text,number,decimal,bool,time,list,object,any"`
	Description string   `json:"description,omitempty" validate:"optional"`
	Optional    bool     `json:"optional"`
	Nullable    bool     `json:"nullable"`
	Options     []string `json:"options,omitempty" validate:"optional"`
	// Of describes a list's elements.
	Of *fieldDTO `json:"of,omitempty" validate:"optional"`
	// Fields are an object's.
	Fields []fieldDTO `json:"fields,omitempty" validate:"optional"`
} // @name ItemField

type nodeTypeList struct {
	NodeTypes []nodeTypeDTO `json:"nodeTypes"`
} // @name NodeTypeList

// listNodeTypes lists what can be placed in your workflows, for the editor's palette and
// forms: the built-in types and your custom nodes.
//
//	@Summary	List node types
//	@ID			listNodeTypes
//	@Tags		workflows
//	@Success	200	{object}	nodeTypeList
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/node-types [get]
func (s *Server) listNodeTypes(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	types, err := s.nodeTypes.Types(ctx, p)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := nodeTypeList{NodeTypes: make([]nodeTypeDTO, len(types))}
	for i, t := range types {
		out.NodeTypes[i] = toNodeTypeDTO(t)
	}

	c.JSON(http.StatusOK, out)
}

func toNodeTypeDTO(t engine.TypeInfo) nodeTypeDTO {
	dto := nodeTypeDTO{
		Name: t.Name, Label: t.Label, Description: t.Description, Trigger: t.Trigger,
		Inputs: nonNil(t.Inputs), Outputs: nonNil(t.Outputs),
		Params: make([]paramDTO, len(t.Params)), OutputsParam: t.OutputsParam, OutputsColumn: t.OutputsColumn,
		Items: toItemsDTO(t.Items), Code: t.Code, Remembers: t.Remembers, SeesItems: t.SeesItems,
		Plugin: t.Plugin, PluginName: t.PluginName, Trades: t.Trades,
		Reads: t.Reads, ReadsWhen: toChoiceDTO(t.ReadsWhen), NoRetry: t.NoRetry || t.Trades,
	}

	for j, p := range t.Params {
		dto.Params[j] = toParamDTO(p)
	}

	return dto
}

func toItemsDTO(it *engine.Items) *itemsDTO {
	if it == nil {
		return nil
	}

	dto := &itemsDTO{
		Fields: toFieldDTOs(it.Fields), Passed: it.Passed, Picked: it.Picked, Split: it.Split,
		Merged: it.Merged, JoinedAs: it.JoinedAs, Named: it.Named,
	}

	if it.Alone.Param != "" {
		dto.Alone = &choiceDTO{Param: it.Alone.Param, Value: it.Alone.Value}
	}

	return dto
}

func toFieldDTOs(fields []engine.Field) []fieldDTO {
	out := make([]fieldDTO, len(fields))
	for i, f := range fields {
		out[i] = toFieldDTO(f)
	}

	return out
}

func toFieldDTO(f engine.Field) fieldDTO {
	dto := fieldDTO{
		Name: f.Name, Kind: string(f.Kind), Description: f.Description,
		Optional: f.Optional, Nullable: f.Nullable, Options: f.Options,
	}

	if f.Of != nil {
		of := toFieldDTO(*f.Of)
		dto.Of = &of
	}

	if len(f.Fields) > 0 {
		dto.Fields = toFieldDTOs(f.Fields)
	}

	return dto
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

// listWorkflows lists the user's workflows.
//
//	@Summary	List workflows
//	@ID			listWorkflows
//	@Tags		workflows
//	@Param		limit	query		int		false	"Page size"	minimum(1)
//	@Param		cursor	query		string	false	"nextCursor of the previous page"
//	@Param		q		query		string	false	"Only those whose name or description holds this"
//	@Param		pinned	query		bool	false	"true: the pinned, in their order, all of them; false: the rest"
//	@Param		active	query		bool	false	"true: those switched on; false: those off"
//	@Success	200		{object}	workflowPage
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows [get]
func (s *Server) listWorkflows(ctx context.Context, c *app.RequestContext) {
	page0, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	f := ports.WorkflowFilter{PageFilter: page0, Query: c.Query("q")}

	for name, into := range map[string]**bool{"pinned": &f.Pinned, "active": &f.Active} {
		switch c.Query(name) {
		case "":
		case "true":
			*into = new(true)
		case "false":
			*into = new(false)
		default:
			s.fail(ctx, c, fmt.Errorf("%w: %s is true or false", domain.ErrInvalidInput, name))
			return
		}
	}

	p, _ := principal(c)

	page, err := s.workflows.Find(ctx, p, f)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := workflowPage{Workflows: make([]workflowDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, w := range page.Items {
		out.Workflows[i] = toWorkflowDTO(w)
	}

	c.JSON(http.StatusOK, out)
}

// createWorkflow saves a new, inactive workflow after validating it.
//
//	@Summary	Create a workflow
//	@ID			createWorkflow
//	@Tags		workflows
//	@Param		body	body		definitionRequest	true	"Workflow"
//	@Success	201		{object}	workflowDTO
//	@Failure	400		{object}	errorBody	"invalid_input, or invalid_workflow with problems"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows [post]
func (s *Server) createWorkflow(ctx context.Context, c *app.RequestContext) {
	var req definitionRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	w, err := s.workflows.Create(ctx, p, req.definition())
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusCreated, toWorkflowDTO(w))
}

// getWorkflow returns one workflow.
//
//	@Summary	Get a workflow
//	@ID			getWorkflow
//	@Tags		workflows
//	@Param		id	path		string	true	"Workflow ID"
//	@Success	200	{object}	workflowDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id} [get]
func (s *Server) getWorkflow(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	w, err := s.workflows.Get(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toWorkflowDTO(w))
}

type workflowProblems struct {
	// Problems are what saving the workflow as it is would refuse; empty when none.
	Problems []problemDTO `json:"problems"`
} // @name WorkflowProblems

// checkWorkflow says what saving the workflow as it is would refuse, without saving:
// what no longer holds since its node types changed, as when a custom node lost a port.
//
//	@Summary	Check a workflow
//	@ID			checkWorkflow
//	@Tags		workflows
//	@Param		id	path		string	true	"Workflow ID"
//	@Success	200	{object}	workflowProblems
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/problems [get]
func (s *Server) checkWorkflow(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	problems, err := s.workflows.Check(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := workflowProblems{Problems: toProblemDTOs(&domain.ValidationError{Problems: problems})}
	c.JSON(http.StatusOK, out)
}

// updateWorkflow replaces the definition. An active workflow restarts with it.
//
//	@Summary	Update a workflow
//	@ID			updateWorkflow
//	@Tags		workflows
//	@Param		id		path		string					true	"Workflow ID"
//	@Param		body	body		updateWorkflowRequest	true	"Workflow and the version it was edited from"
//	@Success	200		{object}	workflowDTO
//	@Failure	400		{object}	errorBody	"invalid_input, or invalid_workflow with problems"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Failure	409		{object}	errorBody	"conflict: someone saved a newer version; awaits_confirmation: a token's live action waits for its user to confirm it (D406)"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id} [put]
func (s *Server) updateWorkflow(ctx context.Context, c *app.RequestContext) {
	var req updateWorkflowRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	w, err := s.workflows.Update(ctx, p, domain.WorkflowID(c.Param("id")), req.Version, req.definition())
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toWorkflowDTO(w))
}

// deleteWorkflow stops and deletes a workflow with its executions.
//
//	@Summary	Delete a workflow
//	@ID			deleteWorkflow
//	@Tags		workflows
//	@Param		id	path	string	true	"Workflow ID"
//	@Success	204
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id} [delete]
func (s *Server) deleteWorkflow(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	if err := s.workflows.Delete(ctx, p, domain.WorkflowID(c.Param("id"))); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// activateWorkflow starts the workflow's triggers.
//
//	@Summary	Activate a workflow
//	@ID			activateWorkflow
//	@Tags		workflows
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		reason	query		string	false	"Why, kept in the workflow's history (D433): a token's words, shown as such"
//	@Success	200		{object}	workflowDTO
//	@Failure	400		{object}	errorBody	"invalid_workflow"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Failure	403		{object}	errorBody	"step_up_required or step_up_invalid: a phone's request unsigned, or its signature refused"
//	@Failure	409		{object}	errorBody	"awaits_confirmation: a token's live action waits for its user to confirm it (D406)"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Security	DeviceToken
//	@Router		/workflows/{id}/activate [post]
func (s *Server) activateWorkflow(ctx context.Context, c *app.RequestContext) {
	s.setActive(ctx, c, s.workflows.Activate)
}

// deactivateWorkflow stops the workflow's triggers; with cancelOrders, its live resting
// orders are cancelled too, which otherwise keep resting (D217).
//
//	@Summary	Deactivate a workflow
//	@ID			deactivateWorkflow
//	@Tags		workflows
//	@Param		id				path		string	true	"Workflow ID"
//	@Param		cancelOrders	query		bool	false	"Also cancel its live resting orders"
//	@Param		reason	query		string	false	"Why, kept in the workflow's history (D433): a token's words, shown as such"
//	@Success	200				{object}	workflowDTO
//	@Failure	401				{object}	errorBody	"unauthenticated"
//	@Failure	404				{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Security	DeviceToken
//	@Router		/workflows/{id}/deactivate [post]
func (s *Server) deactivateWorkflow(ctx context.Context, c *app.RequestContext) {
	cancelOrders := c.Query("cancelOrders") == "true"

	s.setActive(ctx, c, func(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
		return s.workflows.SwitchOff(ctx, p, id, cancelOrders)
	})
}

func (s *Server) setActive(
	ctx context.Context,
	c *app.RequestContext,
	change func(context.Context, auth.Principal, domain.WorkflowID) (domain.Workflow, error),
) {
	p := reasoned(c)

	w, err := change(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toWorkflowDTO(w))
}

// runWorkflow runs the saved workflow once and waits for it to finish: from its manual
// trigger, or its schedule as if it fired, or its inbound webhook as if called with the
// body and query given, or with nothing. The execution keeps samples of each node's
// output. The body is optional.
//
//	@Summary	Run a workflow now
//	@ID			runWorkflow
//	@Tags		executions
//	@Param		id		path		string		true	"Workflow ID"
//	@Param		body	body		runRequest	false	"Trigger to start from, and the call an inbound webhook runs as if it had"
//	@Success	200		{object}	executionDTO
//	@Failure	400		{object}	errorBody	"invalid_input or invalid_workflow"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Failure	403		{object}	errorBody	"step_up_required or step_up_invalid: a phone's request unsigned, or its signature refused"
//	@Failure	409		{object}	errorBody	"awaits_confirmation: a token's live action waits for its user to confirm it (D406)"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Security	DeviceToken
//	@Router		/workflows/{id}/run [post]
func (s *Server) runWorkflow(ctx context.Context, c *app.RequestContext) {
	var req runRequest

	if len(c.Request.Body()) > 0 {
		if err := decodeJSON(c, &req); err != nil {
			s.fail(ctx, c, err)
			return
		}
	}

	call, err := req.call()
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	exec, err := s.workflows.Run(ctx, p, domain.WorkflowID(c.Param("id")), domain.NodeID(req.Trigger), call)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toExecutionDTO(exec, true))
}

// listExecutions lists a workflow's executions, newest first, without item samples or logs.
//
//	@Summary	List executions
//	@ID			listExecutions
//	@Tags		executions
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		limit	query		int		false	"Page size"	minimum(1)
//	@Param		cursor	query		string	false	"nextCursor of the previous page"
//	@Success	200		{object}	executionPage
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/executions [get]
func (s *Server) listExecutions(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.workflows.Executions(ctx, p, domain.WorkflowID(c.Param("id")), f)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := executionPage{Executions: make([]executionDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, e := range page.Items {
		out.Executions[i] = toExecutionDTO(e, false)
	}

	c.JSON(http.StatusOK, out)
}

// cancelExecution cancels an execution that waits.
//
//	@Summary	Cancel a waiting execution
//	@ID			cancelExecution
//	@Tags		executions
//	@Param		id	path		string	true	"Workflow ID"
//	@Param		eid	path		string	true	"Execution ID"
//	@Success	200	{object}	executionDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Failure	409	{object}	errorBody	"not_waiting"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Security	DeviceToken
//	@Router		/workflows/{id}/executions/{eid}/cancel [post]
func (s *Server) cancelExecution(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	e, err := s.workflows.CancelExecution(ctx, p, domain.WorkflowID(c.Param("id")), domain.ExecutionID(c.Param("eid")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toExecutionDTO(e, false))
}

// getExecution returns one execution with its node runs.
//
//	@Summary	Get an execution
//	@ID			getExecution
//	@Tags		executions
//	@Param		id	path		string	true	"Workflow ID"
//	@Param		eid	path		string	true	"Execution ID"
//	@Success	200	{object}	executionDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/executions/{eid} [get]
func (s *Server) getExecution(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	e, err := s.workflows.Execution(ctx, p, domain.WorkflowID(c.Param("id")), domain.ExecutionID(c.Param("eid")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toExecutionDTO(e, true))
}

type pinRequest struct {
	Pinned bool `json:"pinned"`
} // @name PinRequest

type pinOrderRequest struct {
	// IDs are every pinned workflow of yours, in the order to show them.
	IDs []string `json:"ids"`
} // @name PinOrderRequest

// pinWorkflow pins a workflow after your others, or unpins it; its version stays.
//
//	@Summary	Pin or unpin a workflow
//	@ID			pinWorkflow
//	@Tags		workflows
//	@Param		id		path	string		true	"Workflow ID"
//	@Param		body	body	pinRequest	true	"Pinned or not"
//	@Success	204
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/pin [put]
func (s *Server) pinWorkflow(ctx context.Context, c *app.RequestContext) {
	var req pinRequest
	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	if err := s.workflows.Pin(ctx, p, domain.WorkflowID(c.Param("id")), req.Pinned); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// orderPins puts your pinned workflows in the order given, every one of them.
//
//	@Summary	Order the pinned workflows
//	@ID			orderPins
//	@Tags		workflows
//	@Param		body	body	pinOrderRequest	true	"The pinned, in order"
//	@Success	204
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	409	{object}	errorBody	"conflict: the pinned workflows changed; read them again"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/pins [put]
func (s *Server) orderPins(ctx context.Context, c *app.RequestContext) {
	var req pinOrderRequest
	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	ids := make([]domain.WorkflowID, len(req.IDs))
	for i, id := range req.IDs {
		ids[i] = domain.WorkflowID(id)
	}

	p, _ := principal(c)

	if err := s.workflows.SetPinOrder(ctx, p, ids); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toChoiceDTO(c *engine.Choice) *choiceDTO {
	if c == nil {
		return nil
	}

	return &choiceDTO{Param: c.Param, Value: c.Value}
}
