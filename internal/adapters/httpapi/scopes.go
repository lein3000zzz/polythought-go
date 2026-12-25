package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// access is what an API token needs on a route (D398, D399).
type access struct {
	scopes  []domain.Scope // one of them; none, any token, the service deciding the rest
	browser bool           // a person at a browser only (D383): no token
	phone   bool           // a phone signed in with the app only: no token
}

func need(scopes ...domain.Scope) access { return access{scopes: scopes} }

var (
	anyToken    = access{}
	browserOnly = access{browser: true}
	phoneOnly   = access{phone: true}
)

// routeScopes are the routes of /api/v1 that change something, with what a token needs
// there. Reads need read, which every scope brings, and the admin's routes admin; a route
// that changes something and is missing here takes no token, and a test keeps the two in
// step. Paper and live inside one route are its service's to tell apart.
var routeScopes = map[string]access{
	// Agents' and newcomers' own: no one is signed in, or no token is asked for.
	"POST /api/v1/oauth/register":              anyToken,
	"POST /api/v1/oauth/token":                 anyToken,
	"POST /api/v1/oauth/revoke":                anyToken,
	"POST /api/v1/oauth/authorization":         anyToken, // it only reads the request
	"POST /api/v1/oauth/authorization/approve": browserOnly,
	"POST /api/v1/oauth/authorization/deny":    browserOnly,
	"POST /api/v1/auth/register":               anyToken,
	"POST /api/v1/auth/login":                  anyToken,
	"POST /api/v1/auth/verify-email":           anyToken,
	"POST /api/v1/auth/verification":           anyToken,
	"POST /api/v1/auth/password-reset":         anyToken,
	"POST /api/v1/auth/password-reset/confirm": anyToken,
	"POST /api/v1/auth/invite":                 anyToken,
	"POST /api/v1/auth/requests":               anyToken,
	"POST /api/v1/auth/requests/confirm":       anyToken,
	"POST /api/v1/auth/logout":                 anyToken,
	"POST /api/v1/telegram/webhook":            anyToken,               // Telegram proves itself with a secret
	"POST /api/v1/code/workflow":               need(domain.ScopeRead), // it translates, saving nothing
	"POST /api/v1/devices/login":               anyToken,               // phones signing in, no one signed in yet
	"POST /api/v1/devices/pair":                anyToken,
	"POST /api/v1/devices/refresh":             anyToken,

	// Phones: theirs, and the user's at a browser; never a token's.
	"POST /api/v1/devices/challenge":        phoneOnly,
	"GET /api/v1/me/devices":                browserOnly,
	"POST /api/v1/me/devices/pairing":       browserOnly, // whoever has the code signs in as the user
	"DELETE /api/v1/me/devices/:id":         browserOnly,
	"GET /api/v1/me/devices/:id/push":       phoneOnly,
	"PUT /api/v1/me/devices/:id/push":       phoneOnly, // the phone's own, which the service holds it to
	"DELETE /api/v1/me/devices/:id/push":    phoneOnly,
	"POST /api/v1/me/devices/:id/push/test": browserOnly, // and the phone itself

	// The account.
	"PUT /api/v1/me/password":      browserOnly,
	"PUT /api/v1/me/kill-switch":   anyToken, // on with any scope, off with live: the service's
	"PUT /api/v1/me/agents":        need(domain.ScopeSettings),
	"DELETE /api/v1/me/grants/:id": need(domain.ScopeSettings),
	"PUT /api/v1/me/agent-access":  browserOnly, // what agents may see (D401)
	// Confirming tokens' and agents' live actions is the user's, at a browser (D406).
	"POST /api/v1/me/confirmations/:id/confirm": browserOnly,
	"POST /api/v1/me/confirmations/:id/refuse":  browserOnly,
	"PUT /api/v1/me/live-confirm":               browserOnly,
	"PUT /api/v1/me/shortcuts":                  need(domain.ScopeSettings), // the editor's keys (D420)
	"PUT /api/v1/me/dashboard":                  need(domain.ScopeSettings), // the dashboard's parts (D429)
	// A cap on what goes in one market holds back what agents and tokens trade: theirs to
	// read, the user's to change, at a browser.
	"PUT /api/v1/me/market-caps":     browserOnly,
	"POST /api/v1/tokens":            browserOnly,
	"DELETE /api/v1/tokens/:id":      browserOnly,
	"PUT /api/v1/notifications/:key": need(domain.ScopeSettings),
	// The linked chat confirms what tokens and agents ask for: linking it is the user's (A1).
	"POST /api/v1/telegram/link":   browserOnly,
	"DELETE /api/v1/telegram/link": browserOnly,

	// Wallets are for trading live; their keys and approvals only at a browser.
	"POST /api/v1/wallets":                                      need(domain.ScopeLive),
	"DELETE /api/v1/wallets/:id":                                need(domain.ScopeLive),
	"PUT /api/v1/wallets/:id/heartbeat":                         need(domain.ScopeLive),
	"PUT /api/v1/wallets/:id/credentials":                       browserOnly,
	"DELETE /api/v1/wallets/:id/credentials":                    need(domain.ScopeLive),
	"PUT /api/v1/wallets/:id/key":                               browserOnly,
	"POST /api/v1/wallets/:id/session-key":                      browserOnly,
	"DELETE /api/v1/wallets/:id/session-key":                    browserOnly,
	"POST /api/v1/wallets/:id/session-key/signature":            browserOnly,
	"POST /api/v1/wallets/:id/session-key/revocation":           browserOnly,
	"POST /api/v1/wallets/:id/session-key/revocation/signature": browserOnly,
	"POST /api/v1/wallets/:id/approvals/setup":                  browserOnly,
	"POST /api/v1/wallets/:id/approvals/signing":                browserOnly,
	"POST /api/v1/wallets/:id/approvals/signature":              browserOnly,

	// Building: credentials, nodes, workflows, the library. A workflow that places orders
	// needs its mode's scope too, which the workflows service asks.
	"POST /api/v1/credentials":                          need(domain.ScopeBuild),
	"PATCH /api/v1/credentials/:id":                     need(domain.ScopeBuild),
	"DELETE /api/v1/credentials/:id":                    need(domain.ScopeBuild),
	"POST /api/v1/credentials/:id/test":                 need(domain.ScopeBuild),
	"GET /api/v1/credentials/:id/models":                need(domain.ScopeBuild), // it sends the key, as a test does (A18)
	"POST /api/v1/custom-nodes":                         need(domain.ScopeBuild),
	"PUT /api/v1/custom-nodes/:id":                      need(domain.ScopeBuild),
	"DELETE /api/v1/custom-nodes/:id":                   need(domain.ScopeBuild),
	"POST /api/v1/workflows":                            need(domain.ScopeBuild),
	"PUT /api/v1/workflows/:id":                         need(domain.ScopeBuild),
	"PUT /api/v1/workflows/:id/pin":                     need(domain.ScopeBuild),
	"PUT /api/v1/workflows/pins":                        need(domain.ScopeBuild),
	"DELETE /api/v1/workflows/:id":                      need(domain.ScopeBuild),
	"POST /api/v1/workflows/:id/activate":               need(domain.ScopeBuild),
	"POST /api/v1/workflows/:id/deactivate":             need(domain.ScopeBuild),
	"POST /api/v1/workflows/:id/run":                    need(domain.ScopeBuild),
	"POST /api/v1/workflows/:id/test-runs":              need(domain.ScopeBuild), // it changes nothing real, but runs it, credentials and all
	"POST /api/v1/workflows/:id/test-runs/trades":       need(domain.ScopeRead),  // it reads, running nothing
	"POST /api/v1/workflows/:id/backtests":              need(domain.ScopeBuild), // as a test run, over a past period
	"POST /api/v1/workflows/:id/backtests/:bid/cancel":  need(domain.ScopeBuild),
	"POST /api/v1/workflows/:id/executions/:eid/cancel": need(domain.ScopeBuild),

	// A backtest's trades or equity curve saved as a dataset: written with the data scope.
	"POST /api/v1/workflows/:id/backtests/:bid/dataset": need(domain.ScopeData),

	// A run's task is the user's to hand back or answer at a browser; agents answer theirs
	// over MCP (D413).
	"POST /api/v1/workflows/:id/executions/:eid/task/hand-back": browserOnly,
	"POST /api/v1/workflows/:id/executions/:eid/task/answer":    browserOnly,
	"DELETE /api/v1/workflows/:id/nodes/:node/memory":           need(domain.ScopeBuild),
	// Datasets: written with the data scope.
	"POST /api/v1/datasets":                             need(domain.ScopeData),
	"DELETE /api/v1/datasets/:name":                     need(domain.ScopeData),
	"PUT /api/v1/datasets/:name/keep":                   need(domain.ScopeData),
	"POST /api/v1/datasets/:name/rows":                  need(domain.ScopeData),
	"POST /api/v1/datasets/:name/replace":               need(domain.ScopeData),
	"POST /api/v1/datasets/:name/replace/:stage/rows":   need(domain.ScopeData),
	"POST /api/v1/datasets/:name/replace/:stage/finish": need(domain.ScopeData),
	"DELETE /api/v1/datasets/:name/replace/:stage":      need(domain.ScopeData),
	// Models: written and asked with the data scope.
	"POST /api/v1/models":                  need(domain.ScopeData),
	"PUT /api/v1/models/:name":             need(domain.ScopeData),
	"DELETE /api/v1/models/:name":          need(domain.ScopeData),
	"POST /api/v1/models/:name/ask":        need(domain.ScopeData),
	"POST /api/v1/models/:name/keys":       browserOnly, // a worker key is made at a browser
	"DELETE /api/v1/models/:name/keys/:id": need(domain.ScopeData),
	// A model's workers sign in with its worker key, never a token.
	"POST /api/v1/worker/next":                anyToken,
	"POST /api/v1/worker/requests/:id/answer": anyToken,
	"POST /api/v1/worker/requests/:id/fail":   anyToken,
	// An inbound webhook's secret address starts the workflow for whoever has it. A token
	// reads it where the user lets tokens see personal settings, which the hooks service
	// asks; renewing it is the user's, at a browser.
	"GET /api/v1/workflows/:id/hooks/:node":        need(domain.ScopeRead),
	"POST /api/v1/workflows/:id/hooks/:node/renew": browserOnly,
	"PUT /api/v1/workflows/:id/share":              need(domain.ScopeBuild),
	"POST /api/v1/library/:id/use":                 need(domain.ScopeBuild),
	"DELETE /api/v1/library/:id":                   need(domain.ScopeBuild),

	// Trading: paper or live, which the trading service tells apart.
	"POST /api/v1/workflows/:id/paper-account/reset":  need(domain.ScopePaper),
	"PUT /api/v1/workflows/:id/trading/setup":         need(domain.ScopePaper, domain.ScopeLive),
	"POST /api/v1/workflows/:id/orders/:order/cancel": need(domain.ScopePaper, domain.ScopeLive),
}

// accessOf is what a token needs for a request to the route.
func accessOf(method, route string) (access, bool) {
	if strings.HasPrefix(route, "/api/v1/admin/") {
		return need(domain.ScopeAdmin), true
	}

	if a, ok := routeScopes[method+" "+route]; ok {
		return a, true
	}

	if method == http.MethodGet || method == http.MethodHead {
		return need(domain.ScopeRead), true
	}

	return access{}, false
}

func (a access) allows(p auth.Principal) error {
	switch {
	case a.browser:
		return fmt.Errorf("%w: only at a browser", domain.ErrForbidden)
	case a.phone:
		return fmt.Errorf("%w: only from a phone signed in with the app", domain.ErrForbidden)
	case len(a.scopes) == 0:
		return nil
	}

	return p.Need(a.scopes...)
}

// checkScope holds an API token to its scopes on /api/v1 (D398, D399); a session is the
// user, with every scope.
func (s *Server) checkScope(ctx context.Context, c *app.RequestContext) {
	p, ok := principal(c)
	route := c.FullPath()

	if !ok || p.TokenID == "" || !strings.HasPrefix(route, "/api/v1/") {
		c.Next(ctx)
		return
	}

	a, listed := accessOf(string(c.Method()), route)

	err := a.allows(p)
	if !listed {
		err = fmt.Errorf("%w: this takes no token", domain.ErrInsufficientScope)
	}

	if err != nil {
		s.fail(ctx, c, err)
		c.Abort()

		return
	}

	c.Next(ctx)
}
