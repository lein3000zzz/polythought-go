package polymarket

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

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/lein3000zzz/the-watchers/pkg/observability/tracing"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"
)

const (
	maxResponseBytes = 32 << 20
	maxErrorBodyLen  = 512
	maxRetryWait     = 30 * time.Second
	userAgent        = "polythought-go"
)

// httpCore is the transport shared by the REST clients: rate limiting, retries and
// JSON decoding. Metrics and spans belong to the client methods that call it.
type httpCore struct {
	baseURL    string
	client     *http.Client
	limiter    *rate.Limiter
	fair       *fair                            // the limiter's turns, by caller, where callerOf says whose
	callerOf   func(ctx context.Context) string // nil: first come, first served
	maxRetries int
	delay      func(header http.Header, attempt int) time.Duration // before attempt's retry: retryDelay
	log        logging.Logger
	now        func() time.Time
}

func newHTTPCore(log logging.Logger, cfg HTTPConfig) *httpCore {
	c := &httpCore{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		client: &http.Client{
			Timeout:   cfg.Timeout,
			Transport: otelhttp.NewTransport(cfg.Transport),
		},
		limiter:    rate.NewLimiter(rate.Limit(cfg.RPS), cfg.Burst),
		callerOf:   cfg.CallerOf,
		maxRetries: cfg.MaxRetries,
		delay:      retryDelay,
		log:        log,
		now:        time.Now,
	}
	c.fair = newFair(c.limiter)

	return c
}

// withLimiter is c on a budget of its own.
func (c *httpCore) withLimiter(l *rate.Limiter) *httpCore {
	other := *c
	other.limiter, other.fair = l, newFair(l)

	return &other
}

// wait waits for a request's turn on the budget: in turn with other callers', where it is
// known whose each is, so none takes it all (A11).
func (c *httpCore) wait(ctx context.Context) error {
	if c.callerOf == nil {
		return c.limiter.Wait(ctx)
	}

	return c.fair.Wait(ctx, c.callerOf(ctx))
}

func (c *httpCore) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, nil, out)
}

func (c *httpCore) post(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPost, path, nil, body, nil, out)
}

// getL2 sends an authenticated GET signed with creds.
func (c *httpCore) getL2(ctx context.Context, path string, query url.Values, creds L2Credentials, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, creds, out)
}

// authorizer signs a request's headers: L2 credentials, or L1's ClobAuth.
type authorizer interface {
	headers(now time.Time, method, path string, body []byte) (http.Header, error)
}

// do retries throttling and gateway errors. Reads are safe to retry; so is making an API
// key, which gives the same one again once made. A read is also retried on a 500, and when
// it got no answer: it timed out, its connection broke, its body was cut short. A POST or
// a DELETE that got no answer is not sent again, as it may have acted: placed an order, or
// cancelled one. The attempt count and final status land on the caller's span.
func (c *httpCore) do(ctx context.Context, method, path string, query url.Values, body any, creds authorizer, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("polymarket: encode %s: %w", path, err)
		}
	}

	span := trace.SpanFromContext(ctx)

	for attempt := 0; ; attempt++ {
		resp, err := c.once(ctx, method, path, query, payload, creds)
		if err != nil {
			if !resendable(ctx, method, err) || attempt >= c.maxRetries {
				span.SetAttributes(attribute.Int(attrAttempts, attempt+1))
				return err
			}

			if err := c.backOff(ctx, path, nil, attempt, "error", err); err != nil {
				return err
			}

			continue
		}

		if retryable(method, resp.status) && attempt < c.maxRetries {
			if err := c.backOff(ctx, path, resp.header, attempt, "status", resp.status); err != nil {
				return err
			}

			continue
		}

		span.SetAttributes(
			attribute.Int(attrAttempts, attempt+1),
			attribute.Int(attrStatusCode, resp.status),
		)

		return decodeResponse(path, resp.status, resp.body, out)
	}
}

// response is what a request got back.
type response struct {
	status int
	header http.Header
	body   []byte
}

// SendError is a request that went out and got no answer: the server may or may not
// have acted on it.
type SendError struct {
	Method, Path string
	Err          error
}

func (e *SendError) Error() string {
	return fmt.Sprintf("polymarket: %s %s: %v", e.Method, e.Path, e.Err)
}

func (e *SendError) Unwrap() error { return e.Err }

// once sends a request a single time, signed now (a retry needs a fresh timestamp). Its
// error is a *SendError once the request may have gone out.
func (c *httpCore) once(ctx context.Context, method, path string, query url.Values, payload []byte, creds authorizer) (response, error) {
	if err := c.wait(ctx); err != nil {
		return response{}, err
	}

	var auth http.Header
	if creds != nil {
		var err error
		if auth, err = creds.headers(c.now(), method, path, payload); err != nil {
			return response{}, err
		}
	}

	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	status, header, body, err := c.send(ctx, method, target, payload, auth)
	if err != nil {
		return response{}, &SendError{Method: method, Path: path, Err: err}
	}

	return response{status: status, header: header, body: body}, nil
}

// backOff waits before attempt's retry, as the answer's header asks or exponentially; why
// is what the attempt got, as a status or an error, for the log.
func (c *httpCore) backOff(ctx context.Context, path string, header http.Header, attempt int, why ...any) error {
	wait := c.delay(header, attempt)
	c.log.Warn(ctx, "Retrying polymarket request", append([]any{
		"path", path,
		"attempt", attempt + 1,
		"wait", wait,
	}, why...)...)

	return sleep(ctx, wait)
}

func (c *httpCore) send(ctx context.Context, method, target string, payload []byte, auth http.Header) (int, http.Header, []byte, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, nil, err
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	for k, v := range auth {
		req.Header[k] = v // L2 header names are not canonical HTTP case; keep them as is
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read body: %w", err)
	}

	return resp.StatusCode, resp.Header, respBody, nil
}

func decodeResponse(path string, status int, body []byte, out any) error {
	switch {
	case status == http.StatusNotFound:
		return tracing.Expected(ErrNotFound, path)
	case status == http.StatusUnauthorized:
		return tracing.Expected(fmt.Errorf("%w: %s", ErrUnauthorized, truncate(body, maxErrorBodyLen)), path)
	case status < 200 || status > 299:
		return &APIError{StatusCode: status, Body: truncate(body, maxErrorBodyLen)}
	}

	if out == nil {
		return nil
	}

	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("polymarket: decode %s: %w", path, err)
	}

	return nil
}

// retryable says a status is worth sending the request again for: throttling and gateway
// errors, and a 500 for a read.
func retryable(method string, status int) bool {
	switch status {
	case http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	case http.StatusInternalServerError:
		return reads(method)
	default:
		return false
	}
}

// resendable says a request that failed with err may be sent again: a read that went out
// and got no answer, while its caller still waits.
func resendable(ctx context.Context, method string, err error) bool {
	var unanswered *SendError

	return reads(method) && errors.As(err, &unanswered) && ctx.Err() == nil
}

// reads says a request of method only reads, so sending it again does nothing the first
// did not.
func reads(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

// retryDelay honours Retry-After (seconds or HTTP date), falling back to exponential backoff.
func retryDelay(header http.Header, attempt int) time.Duration {
	wait := time.Second << attempt

	if v := header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			wait = time.Duration(secs) * time.Second
		} else if at, err := http.ParseTime(v); err == nil {
			wait = time.Until(at)
		}
	}

	return min(max(wait, 0), maxRetryWait)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func truncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}

	return string(b[:n]) + "..."
}
