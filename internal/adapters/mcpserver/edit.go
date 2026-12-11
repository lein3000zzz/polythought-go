package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
	"github.com/lein3000zzz/polythought-go/internal/core/workflowcode"
)

// The tools that build workflows (D403): made and changed from TypeScript or JSON, with
// the editor's version check, run, switched on and off, deleted where the user lets
// agents. New nodes go where the editor would put them.

// Editing is what the build tools change: the workflows service.
type Editing interface {
	Create(ctx context.Context, p auth.Principal, def workflows.Definition) (domain.Workflow, error)
	Update(ctx context.Context, p auth.Principal, id domain.WorkflowID, version int, def workflows.Definition) (domain.Workflow, error)
	DryRun(ctx context.Context, p auth.Principal, id domain.WorkflowID, version int, def workflows.Definition) (workflows.DryRun, error)
	Delete(ctx context.Context, p auth.Principal, id domain.WorkflowID) error
	Activate(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error)
	SwitchOff(ctx context.Context, p auth.Principal, id domain.WorkflowID, cancelOrders bool) (domain.Workflow, error)
	Run(ctx context.Context, p auth.Principal, id domain.WorkflowID, trigger domain.NodeID, call workflows.Call) (domain.Execution, error)
	CancelExecution(ctx context.Context, p auth.Principal, id domain.WorkflowID, execID domain.ExecutionID) (domain.Execution, error)
	Answer(ctx context.Context, p auth.Principal, id domain.WorkflowID, execID domain.ExecutionID, option int) error
}

// WorkflowCode runs workflow code into the graph it builds, for a user who may write code.
type WorkflowCode interface {
	Build(ctx context.Context, p auth.Principal, source string) (domain.Workflow, error)
}

type writeIn struct {
	Name string `json:"name,omitempty" jsonschema:"its name; for code, the name workflow() gives unless said"`
	// Description is what it does; left out, it keeps the one it has.
	Description *string  `json:"description,omitempty" jsonschema:"what it does, a line or two the user's list shows and searches; left out, it keeps the one it has"`
	Code        string   `json:"code,omitempty" jsonschema:"workflow code in TypeScript, as get_workflow gives it; or give workflow"`
	Workflow    *graphIn `json:"workflow,omitempty" jsonschema:"its nodes and connections as JSON, as get_workflow gives them; or give code"`
}

// graphIn is a graph as an agent gives it, where a lone trigger has no connections.
type graphIn struct {
	Nodes       []nodeOut `json:"nodes"`
	Connections []connOut `json:"connections,omitempty"`
}

type createIn struct {
	writeIn
}

type updateIn struct {
	ID      string `json:"id" jsonschema:"the workflow's ID"`
	Version int    `json:"version" jsonschema:"the version you read it at, as get_workflow gave it: a newer one means someone changed it since"`
	writeIn

	DryRun bool `json:"dryRun,omitempty" jsonschema:"check the change as saving it would, and say what it would do, saving nothing"`
}

type savedOut struct {
	workflowSummary

	Hidden []string `json:"hidden,omitempty" jsonschema:"personal settings kept as they were, as node.setting"`
	// DryRun is what saving the change would do, for a dry run.
	DryRun *dryRunOut `json:"dryRun,omitempty" jsonschema:"for dryRun: what saving the change would do; nothing was saved, and the rest is the workflow as it is"`
}

type dryRunOut struct {
	WouldSave         bool         `json:"wouldSave" jsonschema:"no problems: the same call without dryRun would save it"`
	Problems          []problemOut `json:"problems" jsonschema:"what saving it would refuse, node by node, as check_workflow says them"`
	Changes           changesOut   `json:"changes" jsonschema:"what it would change of the graph, by node ID; where nodes sit on the canvas aside"`
	NeedsConfirmation bool         `json:"needsConfirmation" jsonschema:"saving it would wait for the user to confirm it, as a change to a workflow that trades live and is on"`
}

type changesOut struct {
	NodesAdded         []string  `json:"nodesAdded,omitempty"`
	NodesRemoved       []string  `json:"nodesRemoved,omitempty"`
	NodesChanged       []string  `json:"nodesChanged,omitempty" jsonschema:"nodes kept whose type, name, notes, failure handling or settings would change"`
	ConnectionsAdded   []connOut `json:"connectionsAdded,omitempty"`
	ConnectionsRemoved []connOut `json:"connectionsRemoved,omitempty"`
}

type switchIn struct {
	ID           string `json:"id" jsonschema:"the workflow's ID"`
	On           bool   `json:"on" jsonschema:"true switches its triggers on, false off"`
	CancelOrders bool   `json:"cancelOrders,omitempty" jsonschema:"switching off, cancel its live orders resting on the book too"`
	Reason       string `json:"reason,omitempty" jsonschema:"why you do it, in a sentence: the workflow's history keeps it, for your user to see"`
}

type runIn struct {
	ID      string `json:"id" jsonschema:"the workflow's ID"`
	Trigger string `json:"trigger,omitempty" jsonschema:"the trigger to start from, when it has several"`
	// Body and Query are the call an inbound webhook trigger runs as if it had.
	Body  any                 `json:"body,omitempty" jsonschema:"for an inbound webhook trigger: the body of the call to run it as if it had, any JSON, read as a real call's would be"`
	Query map[string][]string `json:"query,omitempty" jsonschema:"for an inbound webhook trigger: that call's query, each name's values"`
}

type deletedOut struct {
	Deleted string `json:"deleted"`
}

type answerIn struct {
	Workflow  string `json:"workflow" jsonschema:"the workflow's ID"`
	Execution string `json:"execution" jsonschema:"the execution's ID"`
	Answer    string `json:"answer" jsonschema:"the button to press, as get_execution's question has it"`
}

type answeredOut struct {
	Answered string `json:"answered"`
	Note     string `json:"note"`
}

func (s *Server) addEditTools(srv *mcp.Server) {
	add(s, srv, Tool[createIn, savedOut]{
		Name: "create_workflow", Title: "Create a workflow", Scope: domain.ScopeBuild,
		Description: "Make a workflow from workflow code in TypeScript, the Code view's, or from its graph as JSON. It is made " +
			"off, its nodes laid out as the editor would. check_workflow says what it lacks; one that places orders needs paper or live too. " +
			"A node's retry, beside its params, says how many more times it tries what failed, 0 to 5. get_workflow then " +
			"gives an Inbound webhook trigger's address, where the user lets you see it.",
		Handle: s.createWorkflow,
	})

	add(s, srv, Tool[updateIn, savedOut]{
		Name: "update_workflow", Title: "Change a workflow", Scope: domain.ScopeBuild,
		Description: "Replace a workflow's graph with workflow code or JSON, as get_workflow gave it and changed: the version " +
			"you read must still be current. Nodes it had keep their places on the canvas; new ones go beside theirs. Personal " +
			`settings left {"$personal": "hidden"} keep their values. One that runs carries on with the new graph; one that ` +
			"trades live and is on may wait for the user to confirm the change, as get_confirmation then says. A node's retry, " +
			"beside its params, says how many more times it tries what failed, 0 to 5. With dryRun, nothing is saved, held " +
			"or restarted: it runs every check saving would and says the problems, the nodes and connections it would add, " +
			"remove and change, and whether the user would have to confirm it.",
		Handle: s.updateWorkflow,
	})

	add(s, srv, Tool[idIn, deletedOut]{
		Name: "delete_workflow", Title: "Delete a workflow", Scope: domain.ScopeBuild, Destructive: true,
		Description: "Delete a workflow, its executions and what its nodes remember, its live orders resting on the book " +
			"cancelled first. It cannot be undone, and works only where the user lets agents delete workflows.",
		Handle: s.deleteWorkflow,
	})

	add(s, srv, Tool[switchIn, workflowSummary]{
		Name: "switch_workflow", Title: "Switch a workflow on or off", Scope: domain.ScopeBuild,
		Description: "Switch a workflow's triggers on, so it runs by itself, or off. Switching on one that places orders needs " +
			"paper, or live where it trades live; one that trades live may wait for the user to confirm it.",
		Handle: s.switchWorkflow,
	})

	add(s, srv, Tool[runIn, executionOut]{
		Name: "run_workflow", Title: "Run a workflow", Scope: domain.ScopeBuild,
		Description: "Run a workflow once, now, from its manual trigger, schedule or inbound webhook, and wait for it to end: " +
			"each node's status, counts and logged lines, as get_execution has them; get_execution_items gives the items it kept. An " +
			"inbound webhook runs as if its address were called with the body and query given, or with nothing; only it " +
			"takes them. One that trades live may wait for the user to confirm it, as get_confirmation then says.",
		Handle: s.runWorkflow,
	})

	add(s, srv, Tool[executionIn, executionSummary]{
		Name: "cancel_execution", Title: "Cancel an execution", Scope: domain.ScopeBuild,
		Description: "Cancel an execution that waits, such as at a Wait node or for an answer.",
		Handle:      s.cancelExecution,
	})

	add(s, srv, Tool[answerIn, answeredOut]{
		Name: "answer_question", Title: "Answer a question", Scope: domain.ScopeBuild,
		Description: "Answer what an execution asks the user, such as a Telegram question, by pressing one of its buttons for " +
			"them: the items go on through that button's port. Questions are often how the user approves a step, such as a " +
			"trade, so answer only as the user told you to. It works only where the user lets agents answer; the question " +
			"then says you answered it.",
		Handle: s.answerQuestion,
	})
}

// definitionOf is the graph asked for, from code or JSON, with its name.
func (s *Server) definitionOf(ctx context.Context, p auth.Principal, in writeIn, name string) (workflows.Definition, error) {
	switch {
	case (in.Code == "") == (in.Workflow == nil):
		return workflows.Definition{}, invalid("give code or workflow, one of the two")
	case in.Code != "":
		w, err := s.code.Build(ctx, p, in.Code)
		if err != nil {
			return workflows.Definition{}, err
		}

		return workflows.Definition{Name: firstOf(in.Name, w.Name, name), Description: in.Description, Nodes: w.Nodes, Connections: w.Connections}, nil
	}

	def := workflows.Definition{Name: firstOf(in.Name, name), Description: in.Description}

	for _, n := range in.Workflow.Nodes {
		def.Nodes = append(def.Nodes, domain.NodeSpec{
			ID: domain.NodeID(n.ID), Type: n.Type, Name: n.Name, Notes: n.Notes, ContinueOnFail: n.ContinueOnFail, Retry: n.Retry,
			Params: n.Params,
		})
	}

	for _, c := range in.Workflow.Connections {
		def.Connections = append(def.Connections, domain.Connection{
			From: domain.NodeID(c.From), FromPort: c.FromPort, To: domain.NodeID(c.To), ToPort: c.ToPort,
		})
	}

	return def, nil
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}

	return ""
}

func (s *Server) createWorkflow(ctx context.Context, p auth.Principal, in createIn) (savedOut, error) {
	def, err := s.definitionOf(ctx, p, in.writeIn, "")
	if err != nil {
		return savedOut{}, err
	}

	def.Nodes = workflowcode.Place(def.Nodes, def.Connections, nil)

	w, err := s.edit.Create(ctx, p, def)
	if err != nil {
		return savedOut{}, err
	}

	return s.savedOf(ctx, w)
}

func (s *Server) updateWorkflow(ctx context.Context, p auth.Principal, in updateIn) (savedOut, error) {
	id := domain.WorkflowID(in.ID)

	was, err := s.workflows.Get(ctx, p, id)
	if err != nil {
		return savedOut{}, err
	}

	def, err := s.definitionOf(ctx, p, in.writeIn, was.Name)
	if err != nil {
		return savedOut{}, err
	}

	places := make(map[domain.NodeID]domain.CanvasPosition, len(was.Nodes))
	for _, n := range was.Nodes {
		places[n.ID] = n.Position
	}

	def.Nodes = workflowcode.Place(def.Nodes, def.Connections, places)

	if in.DryRun {
		dry, err := s.edit.DryRun(ctx, p, id, in.Version, def)
		if err != nil {
			return savedOut{}, changedSince(err, in.Version)
		}

		sum, err := s.summaryOf(ctx, was)
		if err != nil {
			return savedOut{}, err
		}

		return savedOut{workflowSummary: sum, DryRun: dryRunOf(dry)}, nil
	}

	w, err := s.edit.Update(ctx, p, id, in.Version, def)
	if err != nil {
		return savedOut{}, changedSince(err, in.Version)
	}

	return s.savedOf(ctx, w)
}

// changedSince says what to do about a version changed since it was read.
func changedSince(err error, version int) error {
	if errors.Is(err, domain.ErrConflict) {
		return fmt.Errorf("%w: the workflow changed since version %d; get_workflow again and make the change on that", domain.ErrConflict, version)
	}

	return err
}

func dryRunOf(d workflows.DryRun) *dryRunOut {
	ids := func(nodes []domain.NodeID) []string {
		out := make([]string, len(nodes))
		for i, n := range nodes {
			out[i] = string(n)
		}

		return out
	}

	conns := func(cs []domain.Connection) []connOut {
		out := make([]connOut, len(cs))
		for i, c := range cs {
			out[i] = connOut{From: string(c.From), FromPort: c.FromPort, To: string(c.To), ToPort: c.ToPort}
		}

		return out
	}

	return &dryRunOut{
		WouldSave: len(d.Problems) == 0, Problems: problemsOf(d.Problems), NeedsConfirmation: d.Confirm,
		Changes: changesOut{
			NodesAdded: ids(d.Changes.NodesAdded), NodesRemoved: ids(d.Changes.NodesRemoved), NodesChanged: ids(d.Changes.NodesChanged),
			ConnectionsAdded: conns(d.Changes.ConnectionsAdded), ConnectionsRemoved: conns(d.Changes.ConnectionsRemoved),
		},
	}
}

func (s *Server) savedOf(ctx context.Context, w domain.Workflow) (savedOut, error) {
	sum, err := s.summaryOf(ctx, w)
	if err != nil {
		return savedOut{}, err
	}

	return savedOut{workflowSummary: sum, Hidden: hiddenIn(w.Nodes)}, nil
}

func (s *Server) deleteWorkflow(ctx context.Context, p auth.Principal, in idIn) (deletedOut, error) {
	if err := s.edit.Delete(ctx, p, domain.WorkflowID(in.ID)); err != nil {
		return deletedOut{}, err
	}

	return deletedOut{Deleted: in.ID}, nil
}

func (s *Server) switchWorkflow(ctx context.Context, p auth.Principal, in switchIn) (workflowSummary, error) {
	p.Reason = in.Reason

	var (
		w   domain.Workflow
		err error
	)

	if in.On {
		w, err = s.edit.Activate(ctx, p, domain.WorkflowID(in.ID))
	} else {
		w, err = s.edit.SwitchOff(ctx, p, domain.WorkflowID(in.ID), in.CancelOrders)
	}

	if err != nil {
		return workflowSummary{}, err
	}

	return s.summaryOf(ctx, w)
}

func (s *Server) runWorkflow(ctx context.Context, p auth.Principal, in runIn) (executionOut, error) {
	call := workflows.Call{Query: in.Query}

	if in.Body != nil {
		body, err := json.Marshal(in.Body)
		if err != nil {
			return executionOut{}, invalid("body: it is not JSON")
		}

		call.Body = body
	}

	e, err := s.edit.Run(ctx, p, domain.WorkflowID(in.ID), domain.NodeID(in.Trigger), call)
	if err != nil {
		return executionOut{}, err
	}

	return executionOf(e), nil
}

func (s *Server) answerQuestion(ctx context.Context, p auth.Principal, in answerIn) (answeredOut, error) {
	id, execID := domain.WorkflowID(in.Workflow), domain.ExecutionID(in.Execution)

	q, err := s.workflows.Question(ctx, p, id, execID)
	if err != nil {
		return answeredOut{}, err
	}

	if q == nil {
		return answeredOut{}, fmt.Errorf("%w: it asks nothing to answer here; get_execution says what it waits for", domain.ErrNotWaiting)
	}

	option := slices.Index(q.Options, in.Answer)
	if option < 0 {
		option = slices.IndexFunc(q.Options, func(o string) bool { return strings.EqualFold(o, strings.TrimSpace(in.Answer)) })
	}

	if option < 0 {
		return answeredOut{}, invalid(fmt.Sprintf("its buttons are %s", strings.Join(quoted(q.Options), ", ")))
	}

	if err := s.edit.Answer(ctx, p, id, execID, option); err != nil {
		return answeredOut{}, err
	}

	return answeredOut{
		Answered: q.Options[option], Note: "It carries on through that button's port; get_execution shows how it went.",
	}, nil
}

func quoted(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[i] = strconv.Quote(v)
	}

	return out
}

func (s *Server) cancelExecution(ctx context.Context, p auth.Principal, in executionIn) (executionSummary, error) {
	e, err := s.edit.CancelExecution(ctx, p, domain.WorkflowID(in.Workflow), domain.ExecutionID(in.Execution))
	if err != nil {
		return executionSummary{}, err
	}

	return executionSummaryOf(e), nil
}
