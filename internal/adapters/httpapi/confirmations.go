package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// ConfirmationService holds tokens' and agents' live actions for their users (D406).
type ConfirmationService interface {
	Recent(ctx context.Context, p auth.Principal) ([]domain.Confirmation, error)
	Confirm(ctx context.Context, p auth.Principal, id domain.ConfirmationID) (domain.Confirmation, error)
	Refuse(ctx context.Context, p auth.Principal, id domain.ConfirmationID) (domain.Confirmation, error)
	SetUnconfirmed(ctx context.Context, p auth.Principal, u domain.Unconfirmed) error
	SetAskInAgent(ctx context.Context, p auth.Principal, on bool) error
}

// confirmationDTO is a token's or an agent's live action waiting for you, or how it ended.
type confirmationDTO struct {
	ID         string `json:"id"`
	Kind       string `json:"kind" enums:"go_live,switch_on,run,change,custom_node,kill_off,admin_role,admin_disable,admin_caps,admin_code,admin_workflow,admin_config,admin_restart,admin_plugin_approve,admin_plugin"`
	WorkflowID string `json:"workflowId,omitempty" validate:"optional"`
	// Asker is who asked: the agent by name, or "an API token".
	Asker string `json:"asker"`
	// What says what it does, such as Run "Spread watch" by hand, which trades live.
	What string `json:"what"`
	// About is whom it is about, such as a user's email: yours to see, never the agent's.
	About string `json:"about,omitempty" validate:"optional"`
	// Detail is what it changes, a line each, such as a workflow's nodes and settings
	// against the graph it has (A3).
	Detail string `json:"detail,omitempty" validate:"optional"`
	Status string `json:"status" enums:"pending,confirmed,done,failed,refused,expired"`
	// Result is what came of it: an execution, or why it failed.
	Result    string     `json:"result,omitempty" validate:"optional"`
	CreatedAt time.Time  `json:"createdAt" format:"date-time"`
	ExpiresAt time.Time  `json:"expiresAt" format:"date-time"`
	DecidedAt *time.Time `json:"decidedAt,omitempty" validate:"optional" format:"date-time"`
	// DecidedVia is where you decided it: in the app, on Telegram, in the agent's own
	// window, or on your phone.
	DecidedVia string `json:"decidedVia,omitempty" validate:"optional" enums:"app,telegram,agent,phone"`
} // @name Confirmation

type confirmationList struct {
	Confirmations []confirmationDTO `json:"confirmations"`
} // @name ConfirmationList

func toConfirmationDTO(c domain.Confirmation) confirmationDTO {
	return confirmationDTO{
		ID: string(c.ID), Kind: string(c.Kind), WorkflowID: string(c.WorkflowID), Asker: c.Asker(), What: c.What, About: c.About,
		Detail: c.Detail, Status: string(c.Status), Result: c.Result, CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt,
		DecidedAt: optionalTime(c.DecidedAt), DecidedVia: string(c.DecidedVia),
	}
}

// listConfirmations is your tokens' and agents' live actions, waiting for you or ended,
// the newest first (D406).
//
//	@Summary	Live actions waiting for you
//	@ID			listConfirmations
//	@Tags		confirmations
//	@Success	200	{object}	confirmationList
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/me/confirmations [get]
func (s *Server) listConfirmations(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	list, err := s.confirmations.Recent(ctx, p)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := confirmationList{Confirmations: make([]confirmationDTO, len(list))}
	for i, conf := range list {
		out.Confirmations[i] = toConfirmationDTO(conf)
	}

	c.JSON(http.StatusOK, out)
}

// confirmConfirmation carries out a waiting live action as it was asked, at a browser, or
// on a phone with a step-up signature; it goes on in the background, and the list says how
// it ended.
//
//	@Summary	Confirm a live action
//	@ID			confirmConfirmation
//	@Tags		confirmations
//	@Param		id	path		string	true	"Confirmation ID"
//	@Success	200	{object}	confirmationDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: a token; step_up_required or step_up_invalid: a phone's request unsigned, or its signature refused"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Failure	409	{object}	errorBody	"conflict: refused, expired or confirmed already"
//	@Security	SessionCookie
//	@Security	DeviceToken
//	@Router		/me/confirmations/{id}/confirm [post]
func (s *Server) confirmConfirmation(ctx context.Context, c *app.RequestContext) {
	s.decideConfirmation(ctx, c, s.confirmations.Confirm)
}

// refuseConfirmation ends a waiting live action without carrying it out, at a browser or
// on a phone.
//
//	@Summary	Refuse a live action
//	@ID			refuseConfirmation
//	@Tags		confirmations
//	@Param		id	path		string	true	"Confirmation ID"
//	@Success	200	{object}	confirmationDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: a token"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Failure	409	{object}	errorBody	"conflict: refused, expired or confirmed already"
//	@Security	SessionCookie
//	@Security	DeviceToken
//	@Router		/me/confirmations/{id}/refuse [post]
func (s *Server) refuseConfirmation(ctx context.Context, c *app.RequestContext) {
	s.decideConfirmation(ctx, c, s.confirmations.Refuse)
}

func (s *Server) decideConfirmation(
	ctx context.Context, c *app.RequestContext,
	decide func(context.Context, auth.Principal, domain.ConfirmationID) (domain.Confirmation, error),
) {
	p, _ := principal(c)

	conf, err := decide(ctx, p, domain.ConfirmationID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toConfirmationDTO(conf))
}

// liveConfirmDTO says which of your tokens' and agents' live actions wait for you to
// confirm them (D406): all of them to start with.
type liveConfirmDTO struct {
	// GoLive is setting a workflow to trade live, or changing its live wallet.
	GoLive bool `json:"goLive"`
	// Run is switching on, or running by hand, a workflow that trades live.
	Run bool `json:"run"`
	// Change is saving a new graph for a workflow that trades live and is on.
	Change bool `json:"change"`
	// KillOff is turning the kill switch off.
	KillOff bool `json:"killOff"`
	// InAgent has them also asked in the agent's own window, where its client can ask
	// (D409): off to start with.
	InAgent bool `json:"inAgent"`
	// An admin's agents' work on other users (D410): making one an admin or no longer,
	// disabling or enabling one, raising their caps, letting them write code.
	Role    bool `json:"role"`
	Disable bool `json:"disable"`
	Caps    bool `json:"caps"`
	Code    bool `json:"code"`
	// And on the instance (D411): changing Config, restarting the server, approving a
	// plugin version, and every other change to plugins.
	Config        bool `json:"config"`
	Restart       bool `json:"restart"`
	PluginApprove bool `json:"pluginApprove"`
	PluginChange  bool `json:"pluginChange"`
} // @name LiveConfirm

func toLiveConfirmDTO(u domain.User) liveConfirmDTO {
	n := u.Unconfirmed

	return liveConfirmDTO{
		GoLive: !n.GoLive, Run: !n.Run, Change: !n.Change, KillOff: !n.KillOff, InAgent: u.AskInAgent,
		Role: !n.Role, Disable: !n.Disable, Caps: !n.Caps, Code: !n.Code,
		Config: !n.Config, Restart: !n.Restart, PluginApprove: !n.PluginApprove, PluginChange: !n.PluginChange,
	}
}

// liveConfirmRequest changes the switches it names, and leaves the others as they are.
type liveConfirmRequest struct {
	GoLive  *bool `json:"goLive,omitempty" validate:"optional"`
	Run     *bool `json:"run,omitempty" validate:"optional"`
	Change  *bool `json:"change,omitempty" validate:"optional"`
	KillOff *bool `json:"killOff,omitempty" validate:"optional"`
	InAgent *bool `json:"inAgent,omitempty" validate:"optional"`
	Role    *bool `json:"role,omitempty" validate:"optional"`
	Disable *bool `json:"disable,omitempty" validate:"optional"`
	Caps    *bool `json:"caps,omitempty" validate:"optional"`
	Code    *bool `json:"code,omitempty" validate:"optional"`

	Config        *bool `json:"config,omitempty" validate:"optional"`
	Restart       *bool `json:"restart,omitempty" validate:"optional"`
	PluginApprove *bool `json:"pluginApprove,omitempty" validate:"optional"`
	PluginChange  *bool `json:"pluginChange,omitempty" validate:"optional"`
} // @name LiveConfirmRequest

// setLiveConfirm sets which of your tokens' and agents' live actions wait for you to
// confirm them (D406), at a browser only.
//
//	@Summary	Which live actions wait for you
//	@ID			setLiveConfirm
//	@Tags		confirmations
//	@Param		body	body	liveConfirmRequest	true	"The switches to change"
//	@Success	204
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: not from a browser session"
//	@Security	SessionCookie
//	@Router		/me/live-confirm [put]
func (s *Server) setLiveConfirm(ctx context.Context, c *app.RequestContext) {
	var req liveConfirmRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	// Stored as what goes unconfirmed: a switch on is a value off.
	u := p.User.Unconfirmed
	for _, sw := range []struct {
		to   *bool
		into *bool
	}{
		{req.GoLive, &u.GoLive}, {req.Run, &u.Run}, {req.Change, &u.Change}, {req.KillOff, &u.KillOff},
		{req.Role, &u.Role}, {req.Disable, &u.Disable}, {req.Caps, &u.Caps}, {req.Code, &u.Code},
		{req.Config, &u.Config}, {req.Restart, &u.Restart}, {req.PluginApprove, &u.PluginApprove}, {req.PluginChange, &u.PluginChange},
	} {
		if sw.to != nil {
			*sw.into = !*sw.to
		}
	}

	if u != p.User.Unconfirmed || req.InAgent == nil {
		if err := s.confirmations.SetUnconfirmed(ctx, p, u); err != nil {
			s.fail(ctx, c, err)
			return
		}
	}

	if req.InAgent != nil {
		if err := s.confirmations.SetAskInAgent(ctx, p, *req.InAgent); err != nil {
			s.fail(ctx, c, err)
			return
		}
	}

	c.Status(http.StatusNoContent)
}
