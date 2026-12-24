package pushrelay

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxAnswer = 64 << 10

// Client is an instance's client for a relay.
type Client struct {
	http *http.Client
	now  func() time.Time
}

// NewClient calls relays through hc, which bounds each call.
func NewClient(hc *http.Client) *Client {
	return &Client{http: hc, now: time.Now}
}

// Error is a relay not doing what it was asked: its status, what it says, and when to try
// again where it said.
type Error struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("the push relay answered %d %s", e.Status, e.Code)
	}

	return fmt.Sprintf("the push relay answered %d %s: %s", e.Status, e.Code, e.Message)
}

// Register registers this instance with the relay at relay: its ID and key, to keep.
func (c *Client) Register(ctx context.Context, relay string) (Registration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(relay, PathRegister), strings.NewReader("{}"))
	if err != nil {
		return Registration{}, err
	}

	req.Header.Set("Content-Type", "application/json")

	var reg Registration
	if err := c.do(req, http.StatusCreated, &reg); err != nil {
		return Registration{}, err
	}

	if !Encoded(reg.InstallationID, IDSize) || !Encoded(reg.Key, KeySize) {
		return Registration{}, errors.New("the push relay answered with no registration")
	}

	return reg, nil
}

// Push sends one sealed alert through the relay at relay, signed with reg's key.
func (c *Client) Push(ctx context.Context, relay string, reg Registration, p PushRequest) (PushResponse, error) {
	key, err := base64.RawURLEncoding.DecodeString(reg.Key)
	if err != nil {
		return PushResponse{}, errors.New("the push relay registration's key is not base64url")
	}

	body, err := json.Marshal(p)
	if err != nil {
		return PushResponse{}, err
	}

	nonce := make([]byte, NonceSize)
	_, _ = rand.Read(nonce) // never fails, as of Go 1.24

	ts, n := Timestamp(c.now()), base64.RawURLEncoding.EncodeToString(nonce)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(relay, PathPush), bytes.NewReader(body))
	if err != nil {
		return PushResponse{}, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderInstallation, reg.InstallationID)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderNonce, n)
	req.Header.Set(HeaderSignature, Sign(key, http.MethodPost, PathPush, reg.InstallationID, ts, n, body))

	var res PushResponse

	return res, c.do(req, http.StatusOK, &res)
}

func (c *Client) do(req *http.Request, want int, out any) error {
	res, err := c.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}

		return fmt.Errorf("the push relay at %s: %w", req.URL.Host, err)
	}

	defer func() { _ = res.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("the push relay at %s: %w", req.URL.Host, err)
	}

	if res.StatusCode != want {
		var body ErrorBody
		_ = json.Unmarshal(raw, &body)

		return &Error{Status: res.StatusCode, Code: body.Error, Message: body.Message, RetryAfter: RetryAfter(res.Header.Get("Retry-After"))}
	}

	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("the push relay at %s answered what is not JSON", req.URL.Host)
	}

	return nil
}

func endpoint(relay, path string) string {
	return strings.TrimRight(relay, "/") + path
}
