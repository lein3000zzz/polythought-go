package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/httpapi"
	"github.com/lein3000zzz/polythought-go/internal/buildinfo"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
	httpapimocks "github.com/lein3000zzz/polythought-go/internal/mocks/httpapi"
)

var (
	phoneBearer = map[string]string{"Authorization": "Bearer pd_phone"}
	phoneOf     = auth.Principal{User: alice, DeviceID: "d-1", DeviceName: "Pixel 9"}
	paired      = domain.Device{
		ID: "d-1", UserID: alice.ID, Name: "Pixel 9", Platform: domain.PlatformAndroid,
		CreatedAt: created, LastSeenAt: created.Add(time.Hour), RefreshedAt: created,
	}
)

type phoneServices struct {
	auth          *httpapimocks.MockAuthService
	workflows     *httpapimocks.MockWorkflowService
	trading       *httpapimocks.MockTradingService
	confirmations *httpapimocks.MockConfirmationService
	backtests     *httpapimocks.MockBacktestService
}

func phoneServer(t *testing.T) (*httpapi.Server, phoneServices) {
	t.Helper()

	s := phoneServices{
		auth: httpapimocks.NewMockAuthService(t), workflows: httpapimocks.NewMockWorkflowService(t),
		trading: httpapimocks.NewMockTradingService(t), confirmations: httpapimocks.NewMockConfirmationService(t),
		backtests: httpapimocks.NewMockBacktestService(t),
	}

	srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL, Build: buildinfo.Info{Version: "1.2.3", Commit: "abc"}},
		observability.NoopUtility(), httpapi.Services{
			Auth: s.auth, Workflows: s.workflows, Trading: s.trading, Confirmations: s.confirmations, Backtests: s.backtests,
		})
	require.NoError(t, err)

	return srv, s
}

// asPhone signs requests in with a phone's access token.
func asPhone(svc *httpapimocks.MockAuthService) {
	svc.EXPECT().AuthenticateDevice(mock.Anything, "pd_phone").Return(phoneOf, nil)
}

// bodyOf matches a request's body as the handler has it, none being empty.
func bodyOf(body string) any {
	return mock.MatchedBy(func(b []byte) bool { return string(b) == body })
}

func TestDeviceRoutes(t *testing.T) {
	tokens := auth.DeviceTokens{Device: paired, Access: "pd_new", Refresh: "pdr_new", ExpiresIn: time.Hour}
	wantTokens := `{"device": {"id": "d-1", "name": "Pixel 9", "platform": "android", "createdAt": "2026-10-08T12:00:00Z",
		"lastSeenAt": "2026-10-08T13:00:00Z", "current": true, "push": "off"}, "accessToken": "pd_new", "refreshToken": "pdr_new",
		"tokenType": "Bearer", "expiresIn": 3600}`

	t.Run("sign in by password: no cookie, from any origin", func(t *testing.T) {
		srv, s := phoneServer(t)
		s.auth.EXPECT().DeviceLogin(mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, in auth.DeviceLoginInput) (auth.DeviceTokens, error) {
				assert.Equal(t, "a@b.c", in.Email)
				assert.Equal(t, "pw", in.Password)
				assert.Equal(t, "Pixel 9", in.Name)
				assert.Equal(t, domain.PlatformAndroid, in.Platform)
				assert.Equal(t, "KEY", in.SigningKey)

				return tokens, nil
			})

		w := request{method: http.MethodPost, path: "/api/v1/devices/login", headers: map[string]string{origin: "https://elsewhere.example"},
			body: `{"email": "a@b.c", "password": "pw", "name": "Pixel 9", "platform": "android", "signingKey": "KEY"}`}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, wantTokens, w.Body.String())
		assert.Empty(t, w.Result().Header.Peek("Set-Cookie"))
	})

	t.Run("the eleventh phone is refused, saying why", func(t *testing.T) {
		srv, s := phoneServer(t)
		s.auth.EXPECT().DeviceLogin(mock.Anything, mock.Anything).Return(auth.DeviceTokens{}, domain.ErrDeviceLimit)

		w := request{method: http.MethodPost, path: "/api/v1/devices/login", body: `{"email": "a@b.c", "password": "pw"}`}.do(t, srv)
		require.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), `"code":"device_limit"`)
	})

	t.Run("pair by a code", func(t *testing.T) {
		srv, s := phoneServer(t)
		s.auth.EXPECT().Pair(mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, in auth.PairInput) (auth.DeviceTokens, error) {
				assert.Equal(t, "abcd-efgh-jkmn", in.Code)
				return tokens, nil
			}).Once()

		w := request{method: http.MethodPost, path: "/api/v1/devices/pair",
			body: `{"code": "abcd-efgh-jkmn", "name": "Pixel 9", "platform": "android", "signingKey": "KEY"}`}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, wantTokens, w.Body.String())

		s.auth.EXPECT().Pair(mock.Anything, mock.Anything).Return(auth.DeviceTokens{}, domain.ErrInvalidPairingCode)

		w = request{method: http.MethodPost, path: "/api/v1/devices/pair", body: `{"code": "nope"}`}.do(t, srv)
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), `"code":"invalid_pairing_code"`)
	})

	t.Run("refresh", func(t *testing.T) {
		srv, s := phoneServer(t)
		s.auth.EXPECT().RefreshDevice(mock.Anything, "pdr_old", mock.Anything).Return(tokens, nil)

		w := request{method: http.MethodPost, path: "/api/v1/devices/refresh", body: `{"refreshToken": " pdr_old "}`}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		s.auth.EXPECT().RefreshDevice(mock.Anything, "pdr_used", mock.Anything).Return(auth.DeviceTokens{}, domain.ErrUnauthenticated)

		w = request{method: http.MethodPost, path: "/api/v1/devices/refresh", body: `{"refreshToken": "pdr_used"}`}.do(t, srv)
		assert.Equal(t, http.StatusUnauthorized, w.Code)

		s.auth.EXPECT().RefreshDevice(mock.Anything, "pdr_fast", mock.Anything).Return(auth.DeviceTokens{}, domain.ErrRateLimited)

		w = request{method: http.MethodPost, path: "/api/v1/devices/refresh", body: `{"refreshToken": "pdr_fast"}`}.do(t, srv)
		assert.Equal(t, http.StatusTooManyRequests, w.Code)
	})

	t.Run("a pairing code at a browser, with its QR code", func(t *testing.T) {
		srv, s := phoneServer(t)
		withSession(s.auth, alice)
		s.auth.EXPECT().CreatePairing(mock.Anything, mock.Anything).
			Return(auth.Pairing{Code: "ABCDEFGHJKMN", ExpiresAt: created.Add(10 * time.Minute)}, nil)

		w := request{method: http.MethodPost, path: "/api/v1/me/devices/pairing", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.JSONEq(t, `{"code": "ABCD-EFGH-JKMN", "expiresAt": "2026-10-08T12:10:00Z", "server": "https://app.example",
			"qr": "polythought://pair?server=https%3A%2F%2Fapp.example&code=ABCDEFGHJKMN"}`, w.Body.String())
	})

	t.Run("listed and revoked at a browser", func(t *testing.T) {
		srv, s := phoneServer(t)
		withSession(s.auth, alice)
		s.auth.EXPECT().ListDevices(mock.Anything, mock.Anything).Return([]domain.Device{paired}, nil)
		s.auth.EXPECT().RevokeDevice(mock.Anything, mock.Anything, domain.DeviceID("d-1")).Return(nil)

		w := request{method: http.MethodGet, path: "/api/v1/me/devices", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"current":false`, "a browser is no phone")

		w = request{method: http.MethodDelete, path: "/api/v1/me/devices/d-1", headers: cookie}.do(t, srv)
		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("listed on a phone, and it signs itself out", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.auth.EXPECT().ListDevices(mock.Anything, phoneOf).Return([]domain.Device{paired}, nil)
		s.auth.EXPECT().RevokeDevice(mock.Anything, phoneOf, domain.DeviceID("d-1")).Return(nil)

		w := request{method: http.MethodGet, path: "/api/v1/me/devices", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"current":true`)

		w = request{method: http.MethodDelete, path: "/api/v1/me/devices/d-1", headers: phoneBearer}.do(t, srv)
		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("never with an API token", func(t *testing.T) {
		for _, r := range []request{
			{method: http.MethodGet, path: "/api/v1/me/devices"},
			{method: http.MethodDelete, path: "/api/v1/me/devices/d-1"},
			{method: http.MethodPost, path: "/api/v1/me/devices/pairing"},
			{method: http.MethodPost, path: "/api/v1/devices/challenge"},
		} {
			srv, s := phoneServer(t)
			withToken(s.auth, alice)

			r.headers = bearer
			w := r.do(t, srv)
			assert.Equal(t, http.StatusForbidden, w.Code, "%s %s", r.method, r.path)
		}
	})

	t.Run("a challenge for the phone", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.auth.EXPECT().Challenge(mock.Anything, phoneOf).Return(auth.Challenge{Nonce: "n-1", ExpiresAt: created.Add(time.Minute)}, nil)

		w := request{method: http.MethodPost, path: "/api/v1/devices/challenge", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"nonce": "n-1", "expiresAt": "2026-10-08T12:01:00Z"}`, w.Body.String())
	})

	t.Run("the version, for anyone", func(t *testing.T) {
		srv, _ := phoneServer(t)

		w := request{method: http.MethodGet, path: "/api/v1/version"}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"version": "1.2.3", "compatibility": 1}`, w.Body.String())
	})
}

// A phone reads as the user, and does what lowers risk; it takes the four actions that
// raise risk signed; everything else stays at a browser.
func TestPhonePrincipal(t *testing.T) {
	signedHeaders := map[string]string{"Authorization": "Bearer pd_phone", "Polythought-Nonce": "n-1", "Polythought-Signature": "sig"}
	stepped := phoneOf
	stepped.SteppedUp = true

	t.Run("the bearer token is a phone's, not an API token", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.auth.EXPECT().ListAPITokens(mock.Anything, phoneOf).Return(nil, nil)

		w := request{method: http.MethodGet, path: "/api/v1/tokens", headers: phoneBearer}.do(t, srv)
		assert.Equal(t, http.StatusOK, w.Code, "reads, as the user")
	})

	t.Run("a phone's token that fails is refused", func(t *testing.T) {
		srv, s := phoneServer(t)
		s.auth.EXPECT().AuthenticateDevice(mock.Anything, "pd_phone").Return(auth.Principal{}, domain.ErrUnauthenticated)

		w := request{method: http.MethodGet, path: "/api/v1/tokens", headers: phoneBearer}.do(t, srv)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("refused what is done at a browser, before any service", func(t *testing.T) {
		for _, r := range []request{
			{method: http.MethodPost, path: "/api/v1/tokens", body: `{}`},
			{method: http.MethodDelete, path: "/api/v1/tokens/t-1"},
			{method: http.MethodPut, path: "/api/v1/me/password", body: `{}`},
			{method: http.MethodPut, path: "/api/v1/me/market-caps", body: `{}`},
			{method: http.MethodPut, path: "/api/v1/me/agent-access", body: `{}`},
			{method: http.MethodPut, path: "/api/v1/me/live-confirm", body: `{}`},
			{method: http.MethodPost, path: "/api/v1/me/devices/pairing"},
			{method: http.MethodPost, path: "/api/v1/telegram/link"},
			{method: http.MethodPost, path: "/api/v1/wallets", body: `{}`},
			{method: http.MethodPut, path: "/api/v1/wallets/w-1/key", body: `{}`},
			{method: http.MethodPut, path: "/api/v1/notifications/workflow_failed", body: `{}`},
			{method: http.MethodPut, path: "/api/v1/workflows/wf-1", body: `{}`},
			{method: http.MethodDelete, path: "/api/v1/workflows/wf-1"},
			{method: http.MethodPut, path: "/api/v1/workflows/wf-1/trading/setup", body: `{}`},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/test-runs", body: `{}`},
			{method: http.MethodPost, path: "/api/v1/oauth/authorization/approve", body: `{}`},
			{method: http.MethodGet, path: "/api/v1/admin/users"},
			{method: http.MethodGet, path: "/api/v1/admin/version"},
			{method: http.MethodPatch, path: "/api/v1/admin/settings", body: `{}`},
			{method: http.MethodGet, path: "/api/v1/credentials/c-1/models"},
			{method: http.MethodGet, path: "/api/v1/workflows/wf-1/hooks/hook"},
		} {
			srv, s := phoneServer(t)
			asPhone(s.auth)

			r.headers = signedHeaders // a signature makes no difference
			w := r.do(t, srv)
			require.Equal(t, http.StatusForbidden, w.Code, "%s %s", r.method, r.path)
			assert.Contains(t, w.Body.String(), `"code":"browser_only"`, "%s %s", r.method, r.path)
		}
	})

	t.Run("lowers risk unsigned, as the user", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)

		s.workflows.EXPECT().SwitchOff(mock.Anything, phoneOf, domain.WorkflowID("wf-1"), true).Return(domain.Workflow{ID: "wf-1"}, nil)
		s.trading.EXPECT().SetKillSwitch(mock.Anything, phoneOf, true).Return(trading.KillSwitch{On: true}, nil)
		s.confirmations.EXPECT().Refuse(mock.Anything, phoneOf, domain.ConfirmationID("c-1")).Return(waiting, nil)
		s.trading.EXPECT().Cancel(mock.Anything, phoneOf, domain.WorkflowID("wf-1"), domain.OrderID("o-1")).Return(domain.PlacedOrder{ID: "o-1"}, nil)
		s.backtests.EXPECT().Cancel(mock.Anything, phoneOf, domain.WorkflowID("wf-1"), domain.BacktestID("b-1")).Return(domain.Backtest{ID: "b-1"}, nil)
		s.workflows.EXPECT().CancelExecution(mock.Anything, phoneOf, domain.WorkflowID("wf-1"), domain.ExecutionID("e-1")).
			Return(domain.Execution{ID: "e-1"}, nil)

		for _, r := range []request{
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/deactivate?cancelOrders=true"},
			{method: http.MethodPut, path: "/api/v1/me/kill-switch", body: `{"on": true}`},
			{method: http.MethodPost, path: "/api/v1/me/confirmations/c-1/refuse"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/orders/o-1/cancel"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/backtests/b-1/cancel"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/executions/e-1/cancel"},
		} {
			r.headers = phoneBearer
			w := r.do(t, srv)
			assert.Equal(t, http.StatusOK, w.Code, "%s %s: %s", r.method, r.path, w.Body.String())
		}
	})

	t.Run("a signature on a route that takes none is not looked at", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.workflows.EXPECT().SwitchOff(mock.Anything, phoneOf, domain.WorkflowID("wf-1"), false).Return(domain.Workflow{ID: "wf-1"}, nil)

		w := request{method: http.MethodPost, path: "/api/v1/workflows/wf-1/deactivate", headers: signedHeaders}.do(t, srv)
		assert.Equal(t, http.StatusOK, w.Code, "not stepped up: the mock takes the unsigned principal alone")
	})

	t.Run("the four that raise risk, unsigned: step_up_required, before any service", func(t *testing.T) {
		for _, r := range []request{
			{method: http.MethodPost, path: "/api/v1/me/confirmations/c-1/confirm"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/activate"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/run", body: `{}`},
		} {
			srv, s := phoneServer(t)
			asPhone(s.auth)

			r.headers = phoneBearer
			w := r.do(t, srv)
			require.Equal(t, http.StatusForbidden, w.Code, "%s %s", r.method, r.path)
			assert.Contains(t, w.Body.String(), `"code":"step_up_required"`)
			assert.NotContains(t, w.Body.String(), "awaits_confirmation", "never held")
		}

		// The kill switch's off is the service's to refuse, the route being a phone's for on.
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.trading.EXPECT().SetKillSwitch(mock.Anything, phoneOf, false).Return(trading.KillSwitch{}, phoneOf.NeedStepUp())

		w := request{method: http.MethodPut, path: "/api/v1/me/kill-switch", body: `{"on": false}`, headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"code":"step_up_required"`)
	})

	t.Run("signed, as the user at a browser", func(t *testing.T) {
		srv, s := phoneServer(t)

		verify := func(method, uri, body string) {
			s.auth.EXPECT().VerifyStepUp(mock.Anything, phoneOf, method, uri, bodyOf(body), "n-1", "sig").Return(nil).Once()
		}

		s.auth.EXPECT().AuthenticateDevice(mock.Anything, "pd_phone").Return(phoneOf, nil)

		verify(http.MethodPost, "/api/v1/me/confirmations/c-1/confirm", "")
		s.confirmations.EXPECT().Confirm(mock.Anything, stepped, domain.ConfirmationID("c-1")).Return(waiting, nil)

		verify(http.MethodPost, "/api/v1/workflows/wf-1/activate?reason=rain", "")
		s.workflows.EXPECT().Activate(mock.Anything, mock.MatchedBy(func(p auth.Principal) bool {
			return p.SteppedUp && p.DeviceID == "d-1" && p.Reason == "rain" && p.Itself()
		}), domain.WorkflowID("wf-1")).Return(domain.Workflow{ID: "wf-1"}, nil)

		verify(http.MethodPost, "/api/v1/workflows/wf-1/run", `{"trigger":"manual"}`)
		s.workflows.EXPECT().Run(mock.Anything, stepped, domain.WorkflowID("wf-1"), domain.NodeID("manual"), mock.Anything).
			Return(domain.Execution{ID: "e-1"}, nil)

		verify(http.MethodPut, "/api/v1/me/kill-switch", `{"on":false}`)
		s.trading.EXPECT().SetKillSwitch(mock.Anything, stepped, false).Return(trading.KillSwitch{}, nil)

		for _, r := range []request{
			{method: http.MethodPost, path: "/api/v1/me/confirmations/c-1/confirm"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/activate?reason=rain"},
			{method: http.MethodPost, path: "/api/v1/workflows/wf-1/run", body: `{"trigger":"manual"}`},
			{method: http.MethodPut, path: "/api/v1/me/kill-switch", body: `{"on":false}`},
		} {
			r.headers = signedHeaders
			w := r.do(t, srv)
			assert.Equal(t, http.StatusOK, w.Code, "%s %s: %s", r.method, r.path, w.Body.String())
		}
	})

	t.Run("the kill switch goes on whatever came of a signature; off, a refused one is said", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.auth.EXPECT().VerifyStepUp(mock.Anything, phoneOf, http.MethodPut, "/api/v1/me/kill-switch", mock.Anything, "n-1", "sig").
			Return(domain.ErrStepUpInvalid).Twice()
		s.trading.EXPECT().SetKillSwitch(mock.Anything, phoneOf, true).Return(trading.KillSwitch{On: true}, nil).Once()

		w := request{method: http.MethodPut, path: "/api/v1/me/kill-switch", body: `{"on": true}`, headers: signedHeaders}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		w = request{method: http.MethodPut, path: "/api/v1/me/kill-switch", body: `{"on": false}`, headers: signedHeaders}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"code":"step_up_invalid"`)
	})

	t.Run("a signature that does not verify is refused, before any service", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)
		s.auth.EXPECT().VerifyStepUp(mock.Anything, phoneOf, http.MethodPost, "/api/v1/me/confirmations/c-1/confirm", bodyOf(""), "n-1", "sig").
			Return(domain.ErrStepUpInvalid)

		w := request{method: http.MethodPost, path: "/api/v1/me/confirmations/c-1/confirm", headers: signedHeaders}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"code":"step_up_invalid"`)
	})
}
