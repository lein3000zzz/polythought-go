package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
)

const (
	fcmScope    = "https://www.googleapis.com/auth/firebase.messaging"
	fcmEndpoint = "https://fcm.googleapis.com"
	fcmTimeout  = 10 * time.Second
	maxFCMBody  = 64 << 10
)

// FCMConfig is how the relay reaches FCM.
type FCMConfig struct {
	// Credentials is the JSON key of a service account of the app's Firebase project,
	// allowed to send messages.
	Credentials []byte
	// Project is the Firebase project, else the key's project_id.
	Project string
	// Endpoint is FCM's address, https://fcm.googleapis.com unless a test says.
	Endpoint string
	// Client makes the calls, to FCM and for its access tokens; nil for one with a timeout.
	Client *http.Client
}

// FCM sends data messages through FCM's HTTP v1 API, with an access token of the service
// account, kept until it is about to expire.
type FCM struct {
	url    string
	tokens oauth2.TokenSource
	client *http.Client
}

// NewFCM reads the service account's key. Nothing is called until the first send.
func NewFCM(cfg FCMConfig) (*FCM, error) {
	conf, err := google.JWTConfigFromJSON(cfg.Credentials, fcmScope)
	if err != nil {
		return nil, fmt.Errorf("pushrelay: the FCM credential: %w", err)
	}

	project := cfg.Project
	if project == "" {
		var key struct {
			ProjectID string `json:"project_id"`
		}

		_ = json.Unmarshal(cfg.Credentials, &key) // JWTConfigFromJSON read it already
		project = key.ProjectID
	}

	if project == "" {
		return nil, errors.New("pushrelay: the FCM credential names no project: give PUSHRELAY_FCM_PROJECT")
	}

	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: fcmTimeout}
	}

	endpoint := strings.TrimRight(cfg.Endpoint, "/")
	if endpoint == "" {
		endpoint = fcmEndpoint
	}

	// The token source keeps this context for every token it fetches, with its client.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)

	return &FCM{
		url:    endpoint + "/v1/projects/" + url.PathEscape(project) + "/messages:send",
		tokens: conf.TokenSource(ctx),
		client: client,
	}, nil
}

// SendError is FCM not taking a message, and what that means for the token.
type SendError struct {
	Status  int
	Code    string // FCM's errorCode, else its status, such as UNAVAILABLE
	Message string
	// Gone is a token FCM no longer knows, or one that never was a token: drop it.
	Gone bool
	// Temporary is a send that may work later, after RetryAfter where FCM said.
	Temporary  bool
	RetryAfter time.Duration
}

func (e *SendError) Error() string {
	return fmt.Sprintf("fcm answered %d %s: %s", e.Status, e.Code, e.Message)
}

type fcmMessage struct {
	Message struct {
		Token   string            `json:"token"`
		Data    map[string]string `json:"data"`
		Android struct {
			Priority string `json:"priority"`
			TTL      string `json:"ttl"`
		} `json:"android"`
	} `json:"message"`
}

type fcmAnswer struct {
	Name  string `json:"name"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
		Details []struct {
			Type            string `json:"@type"`
			ErrorCode       string `json:"errorCode"`
			FieldViolations []struct {
				Field string `json:"field"`
			} `json:"fieldViolations"`
		} `json:"details"`
	} `json:"error"`
}

// Send sends payload to the phone of token as a high-priority data message, never a
// notification message: the app decrypts it before it shows anything. It returns the
// message's name, or a *SendError.
func (f *FCM) Send(ctx context.Context, token, payload string, ttl time.Duration) (string, error) {
	var m fcmMessage
	m.Message.Token = token
	m.Message.Data = map[string]string{"p": payload}
	m.Message.Android.Priority = "HIGH"
	m.Message.Android.TTL = strconv.Itoa(int(ttl/time.Second)) + "s"

	body, err := json.Marshal(m)
	if err != nil {
		return "", err
	}

	access, err := f.tokens.Token()
	if err != nil {
		// Google's token endpoint down, or the key revoked: the relay's to fix.
		return "", &SendError{Status: http.StatusServiceUnavailable, Code: "ACCESS_TOKEN", Message: err.Error(), Temporary: true}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	access.SetAuthHeader(req)

	res, err := f.client.Do(req)
	if err != nil {
		return "", &SendError{Status: http.StatusBadGateway, Code: "UNREACHABLE", Message: err.Error(), Temporary: true}
	}

	defer func() { _ = res.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxFCMBody))

	var answer fcmAnswer
	_ = json.Unmarshal(raw, &answer)

	if res.StatusCode == http.StatusOK {
		return answer.Name, nil
	}

	return "", classify(res, answer)
}

// classify says what an error of FCM means (firebase.google.com/docs/reference/fcm/rest/v1/ErrorCode).
func classify(res *http.Response, answer fcmAnswer) *SendError {
	e := &SendError{Status: res.StatusCode, Code: http.StatusText(res.StatusCode), RetryAfter: pushrelay.RetryAfter(res.Header.Get("Retry-After"))}

	tokenField := false

	if answer.Error != nil {
		e.Message, e.Code = answer.Error.Message, answer.Error.Status

		for _, d := range answer.Error.Details {
			if d.ErrorCode != "" {
				e.Code = d.ErrorCode
			}

			for _, v := range d.FieldViolations {
				tokenField = tokenField || v.Field == "message.token"
			}
		}
	}

	switch {
	case e.Code == "UNREGISTERED":
		e.Gone = true
	case e.Code == "INVALID_ARGUMENT" && tokenField:
		e.Gone = true // a token that never was one
	case e.Code == "SENDER_ID_MISMATCH":
		// The token is of another Firebase project than the relay's key. That is most
		// likely the relay's key or project set wrong, for every token alike: refused, for
		// the operator to see, but never dropped, or a fixed relay would have no phone left.
	case e.Code == "THIRD_PARTY_AUTH_ERROR", e.Code == "INVALID_ARGUMENT":
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode >= 500,
		res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden:
		// FCM busy or down, or the relay's credential refused: the relay's to fix, and a
		// send may work later.
		e.Temporary = true
	}

	return e
}
