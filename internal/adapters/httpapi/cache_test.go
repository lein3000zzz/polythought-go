package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	httpapimocks "github.com/lein3000zzz/polythought-go/internal/mocks/httpapi"
)

// The API's answers carry accounts' data: no HTTP cache keeps one, refusals too.
func TestAnswersAreNotStored(t *testing.T) {
	tests := []struct {
		name string
		req  request
		code int
		want string
	}{
		{"an account's data", request{method: "GET", path: "/api/v1/tokens", headers: cookie}, http.StatusOK, "no-store"},
		{"nobody signed in", request{method: "GET", path: "/api/v1/me"}, http.StatusUnauthorized, "no-store"},
		{"a token refused before any route", request{method: "GET", path: "/api/v1/me", headers: map[string]string{"Authorization": "Basic x"}}, http.StatusUnauthorized, "no-store"},
		{"no such route", request{method: "GET", path: "/api/v1/nothing"}, http.StatusNotFound, "no-store"},
		{"outside the API", request{method: "GET", path: "/nothing"}, http.StatusNotFound, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := httpapimocks.NewMockAuthService(t)
			svc.EXPECT().AuthenticateSession(mock.Anything, mock.Anything).Return(auth.Principal{User: domain.User{ID: "u-1"}}, nil).Maybe()
			svc.EXPECT().ListAPITokens(mock.Anything, mock.Anything).Return(nil, nil).Maybe()

			w := tt.req.do(t, newServer(t, svc))
			assert.Equal(t, tt.code, w.Code, w.Body.String())
			assert.Equal(t, tt.want, w.Header().Get("Cache-Control"))
		})
	}
}
