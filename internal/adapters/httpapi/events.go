package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/http1/resp"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/events"
)

// EventService is what the handlers need to stream a user's events.
type EventService interface {
	// Subscribe streams the user's events, to one of their phones when device is set: its
	// streams end as it is signed out.
	Subscribe(user domain.UserID, device domain.DeviceID) (*events.Subscription, error)
}

// heartbeat keeps a quiet stream open through proxies. Where Hertz cannot report a
// client that went away (only its netpoll transport can), a failed heartbeat does.
const heartbeat = 15 * time.Second

type executionEventDTO struct {
	WorkflowID string       `json:"workflowId"`
	Execution  executionDTO `json:"execution"`
} // @name ExecutionEvent

// confirmationEventDTO is a held action as it is now, and what happened to it: asked of
// you, decided, carried out (finished), or expired unanswered.
type confirmationEventDTO struct {
	Change       string          `json:"change" enums:"asked,decided,finished,expired"`
	Confirmation confirmationDTO `json:"confirmation"`
} // @name ConfirmationEvent

// orderEventDTO is what happened to one of your workflows' orders, the order as it is now.
type orderEventDTO struct {
	Kind       string    `json:"kind" enums:"filled,canceled,expired,failed,refused,unfilled,rested"`
	WorkflowID string    `json:"workflowId"`
	Order      orderDTO  `json:"order"`
	At         time.Time `json:"at" format:"date-time"`
} // @name OrderEvent

// killSwitchEventDTO is your kill switch as it is now.
type killSwitchEventDTO struct {
	On    bool       `json:"on"`
	Since *time.Time `json:"since,omitempty" validate:"optional" format:"date-time"`
} // @name KillSwitchEvent

// workflowEventDTO is one of your workflows switched: on, off, held off by an admin
// (hold), or released by one.
type workflowEventDTO struct {
	WorkflowID string    `json:"workflowId"`
	Switch     string    `json:"switch" enums:"on,off,hold,release"`
	At         time.Time `json:"at" format:"date-time"`
} // @name WorkflowEvent

// liveEventsDTO names the stream's events: each arrives as a server-sent event of the
// field's name, its data that field's type.
//
//nolint:unused // the stream as documented; eventData writes each
type liveEventsDTO struct {
	Execution    executionEventDTO    `json:"execution"`
	Confirmation confirmationEventDTO `json:"confirmation"`
	Order        orderEventDTO        `json:"order"`
	KillSwitch   killSwitchEventDTO   `json:"kill_switch"`
	Workflow     workflowEventDTO     `json:"workflow"`
} // @name LiveEvents

// streamEvents sends the user's events as server-sent events until the client leaves.
//
//	@Summary		Live events
//	@Description	A text/event-stream of what happens to the signed-in user's workflows and account, theirs alone. Each event is named for its kind, its data JSON: "execution", an execution that finished, an ExecutionEvent without item samples; "confirmation", a held action asked, decided, carried out or expired, a ConfirmationEvent; "order", an order placed or changed after, an OrderEvent; "kill_switch", the kill switch on or off, a KillSwitchEvent; "workflow", a workflow switched on or off, held off or released, a WorkflowEvent. LiveEvents lists them. Comment lines keep the stream open. A user holds a few streams at most; opening another closes their oldest.
//	@ID				streamEvents
//	@Tags			events
//	@Produce		text/event-stream
//	@Success		200	{object}	liveEventsDTO
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Security		DeviceToken
//	@Router			/events [get]
func (s *Server) streamEvents(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	sub, err := s.events.Subscribe(p.User.ID, p.DeviceID)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}
	defer sub.Close()

	c.SetStatusCode(http.StatusOK)
	c.Response.Header.SetContentType("text/event-stream")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Response.Header.Set("X-Accel-Buffering", "no") // nginx and friends: do not buffer

	w := resp.NewChunkedBodyWriter(&c.Response, c.GetWriter())
	c.Response.HijackWriter(w)

	// send reports whether the chunk reached the client; c.Write would hide the error.
	send := func(chunk string) bool {
		if _, err := w.Write([]byte(chunk)); err != nil {
			return false
		}

		return w.Flush() == nil
	}

	// A browser that loses the stream reconnects after this many milliseconds.
	if !send("retry: 5000\n\n") {
		return
	}

	tick := time.NewTicker(heartbeat)
	defer tick.Stop()

	for {
		select {
		case <-s.closing:
			return

		case <-ctx.Done(): // the client went away
			return

		case <-tick.C:
			if !send(": ping\n\n") {
				return
			}

		case ev, ok := <-sub.Events():
			if !ok {
				return
			}

			data, err := json.Marshal(eventData(ev))
			if err != nil {
				s.log.Error(ctx, "Event not encoded", "kind", ev.Kind, logging.Err(err))
				continue
			}

			if !send("event: " + string(ev.Kind) + "\ndata: " + string(data) + "\n\n") {
				return
			}
		}
	}
}

// eventData is what an event says, as its kind has it.
func eventData(ev events.Event) any {
	switch ev.Kind {
	case events.KindConfirmation:
		return confirmationEventDTO{Change: string(ev.Confirmation.Change), Confirmation: toConfirmationDTO(ev.Confirmation.Confirmation)}
	case events.KindOrder:
		return orderEventDTO{
			Kind: string(ev.Order.Kind), WorkflowID: string(ev.Order.Order.WorkflowID), Order: toOrderDTO(ev.Order.Order), At: ev.Order.At,
		}
	case events.KindKillSwitch:
		return killSwitchEventDTO{On: ev.KillSwitch.On, Since: optionalTime(ev.KillSwitch.Since)}
	case events.KindWorkflow:
		return workflowEventDTO{WorkflowID: string(ev.Workflow.WorkflowID), Switch: string(ev.Workflow.Switch), At: ev.Workflow.At}
	}

	return executionEventDTO{WorkflowID: string(ev.Execution.WorkflowID), Execution: toExecutionDTO(ev.Execution, false)}
}
