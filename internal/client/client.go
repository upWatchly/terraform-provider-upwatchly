// Package client talks to the Upwatchly Public API.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	DefaultBaseURL = "https://public-api.upwatchly.com"

	maxAttempts         = 5
	maxRevisionAttempts = 3
	maxResponseBytes    = 8 << 20
	// A longer wait means that the hourly allowance of the workspace is used up.
	maxRetryAfter = 5 * time.Minute
	// Total time one call may spend on waiting and retries.
	callTimeout = 20 * time.Minute
)

type Config struct {
	BaseURL     string
	APIKey      string
	WorkspaceID string
	UserAgent   string
}

type Client struct {
	config Config
	http   *http.Client
	// sleep is replaced in tests.
	sleep func(context.Context, time.Duration) error
}

func New(config Config) (*Client, error) {
	if config.BaseURL == "" {
		config.BaseURL = DefaultBaseURL
	}
	base, err := url.Parse(config.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("the base URL must look like https://host")
	}
	host := base.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if base.Scheme != "https" && (base.Scheme != "http" || !local) {
		return nil, errors.New("the base URL must use HTTPS")
	}
	config.BaseURL = strings.TrimRight(config.BaseURL, "/")
	return &Client{
		config: config,
		http: &http.Client{
			Timeout: 30 * time.Second,
			// A redirect could carry the key to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sleep: sleep,
	}, nil
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Error is a failure reported by the API. It never contains request data.
type Error struct {
	Status     int
	Code       string
	Message    string
	RequestID  string
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	text := e.Message
	if text == "" {
		text = http.StatusText(e.Status)
	}
	if e.Code != "" {
		text += " (" + e.Code + ")"
	}
	text = fmt.Sprintf("Upwatchly API returned %d: %s", e.Status, text)
	if e.RequestID != "" {
		text += ", request ID " + e.RequestID
	}
	return text
}

func HasStatus(err error, status int) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Status == status
}

func IsNotFound(err error) bool { return HasStatus(err, http.StatusNotFound) }

type request struct {
	method  string
	path    string
	body    any
	headers map[string]string
}

type response struct {
	status int
	header http.Header
	body   []byte
}

// do sends a request until it succeeds or cannot succeed. Repeats are safe: writes carry an idempotency key.
func (c *Client) do(ctx context.Context, r request) (*response, error) {
	var payload []byte
	if r.body != nil {
		var err error
		if payload, err = json.Marshal(r.body); err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
	}
	for attempt := 1; ; {
		result, err := c.send(ctx, r, payload)
		if err == nil {
			return result, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var failure *Error
		delay := time.Duration(1<<(attempt-1))*time.Second + rand.N(time.Second)
		switch {
		case !errors.As(err, &failure):
			attempt++
		case failure.Status == http.StatusTooManyRequests:
			if failure.RetryAfter > maxRetryAfter {
				return nil, fmt.Errorf("%w. The hourly limit of the workspace is used up, try again in %s",
					err, failure.RetryAfter.Round(time.Minute))
			}
			// Waiting for a free slot is not a failed attempt. The deadline of the call limits it.
			delay = max(failure.RetryAfter, time.Second) + rand.N(time.Second)
		case failure.Status == 500 || failure.Status == 502 || failure.Status == 503 || failure.Status == 504:
			attempt++
			if failure.RetryAfter > 0 && failure.RetryAfter <= maxRetryAfter {
				delay = failure.RetryAfter + rand.N(time.Second)
			}
		default:
			return nil, err
		}
		if attempt > maxAttempts {
			return nil, err
		}
		if err := c.sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}

func (c *Client) send(ctx context.Context, r request, payload []byte) (*response, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.config.BaseURL+r.path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.config.UserAgent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range r.headers {
		req.Header.Set(name, value)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return &response{status: res.StatusCode, header: res.Header, body: data}, nil
	}
	failure := &Error{Status: res.StatusCode}
	var parsed struct {
		Error struct {
			Code              string  `json:"code"`
			Message           string  `json:"message"`
			RequestID         string  `json:"requestId"`
			RetryAfterSeconds float64 `json:"retryAfterSeconds"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &parsed) == nil {
		failure.Code, failure.Message, failure.RequestID = parsed.Error.Code, parsed.Error.Message, parsed.Error.RequestID
		failure.RetryAfter = time.Duration(parsed.Error.RetryAfterSeconds * float64(time.Second))
	}
	if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && seconds > 0 {
		failure.RetryAfter = time.Duration(seconds) * time.Second
	}
	return nil, failure
}

func decode(data []byte, out any) error {
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unexpected response from the Upwatchly API: %w", err)
	}
	return nil
}

// Get reads the data field of a response into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := c.do(ctx, request{method: http.MethodGet, path: path})
	if err != nil {
		return err
	}
	return decode(res.body, &struct {
		Data any `json:"data"`
	}{Data: out})
}

type Access struct {
	Workspace *struct {
		ID string `json:"id"`
	} `json:"workspace"`
	Operations []string `json:"operations"`
}

func (c *Client) Access(ctx context.Context) (*Access, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := c.do(ctx, request{method: http.MethodGet, path: "/v1/access"})
	if err != nil {
		return nil, err
	}
	var access Access
	return &access, decode(res.body, &access)
}

type receipt struct {
	Status      string          `json:"status"`
	OperationID string          `json:"operationId"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   string          `json:"errorCode"`
}

// write sends one change and waits until it is finished.
func (c *Client) write(ctx context.Context, r request) (json.RawMessage, error) {
	if r.headers == nil {
		r.headers = map[string]string{}
	}
	r.headers["Idempotency-Key"] = uuid.NewString()
	res, err := c.do(ctx, r)
	if err != nil {
		return nil, err
	}
	for delay := 2 * time.Second; ; delay = min(2*delay, 10*time.Second) {
		var state receipt
		if err := decode(res.body, &state); err != nil {
			return nil, err
		}
		switch state.Status {
		case "succeeded":
			return state.Result, nil
		case "queued", "running":
			if state.OperationID == "" {
				return nil, errors.New("the Upwatchly API started a change without an operation ID")
			}
		default:
			// A failed change also arrives with status 200.
			return nil, fmt.Errorf("the change ended as %q %s, operation %s", state.Status, state.ErrorCode, state.OperationID)
		}
		if err := c.sleep(ctx, delay); err != nil {
			return nil, err
		}
		if res, err = c.do(ctx, request{method: http.MethodGet, path: "/v1/operations/" + state.OperationID}); err != nil {
			return nil, err
		}
	}
}

// Create returns the ID of the new resource.
func (c *Client) Create(ctx context.Context, collection string, body any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	headers := map[string]string{}
	// Other paths have an ID, which already tells the workspace.
	if c.config.WorkspaceID != "" {
		headers["X-Workspace-Id"] = c.config.WorkspaceID
	}
	result, err := c.write(ctx, request{method: http.MethodPost, path: collection, body: body, headers: headers})
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := decode(result, &created); err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", errors.New("the Upwatchly API did not return the ID of the new resource")
	}
	return created.ID, nil
}

// Update changes a resource. The revision may be empty or outdated, then the current one is read.
func (c *Client) Update(ctx context.Context, path, revision string, body any) error {
	return c.versioned(ctx, http.MethodPatch, path, revision, body)
}

func (c *Client) Delete(ctx context.Context, path, revision string) error {
	return c.versioned(ctx, http.MethodDelete, path, revision, nil)
}

// versioned changes the current revision. Links to recipients also move it, so a conflict is retried.
func (c *Client) versioned(ctx context.Context, method, path, revision string, body any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		if revision == "" {
			var current struct {
				Data Revision `json:"data"`
			}
			res, err := c.do(ctx, request{method: http.MethodGet, path: path})
			if err != nil {
				return err
			}
			if err := decode(res.body, &current); err != nil {
				return err
			}
			revision = current.Data.ConfigRevision
		}
		_, err := c.write(ctx, request{
			method: method, path: path, body: body,
			headers: map[string]string{"If-Match": `"` + revision + `"`},
		})
		if attempt < maxRevisionAttempts && HasStatus(err, http.StatusPreconditionFailed) {
			revision = ""
			continue
		}
		return err
	}
}

// Act runs an action without a body, such as pause.
func (c *Client) Act(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	_, err := c.write(ctx, request{method: http.MethodPost, path: path})
	return err
}

// List reads every page of a collection.
func List[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var items []T
	for {
		res, err := c.do(ctx, request{method: http.MethodGet, path: path + "?" + query.Encode()})
		if err != nil {
			return nil, err
		}
		var page struct {
			Data []T `json:"data"`
			Page struct {
				NextCursor *string `json:"nextCursor"`
			} `json:"page"`
		}
		if err := decode(res.body, &page); err != nil {
			return nil, err
		}
		items = append(items, page.Data...)
		if page.Page.NextCursor == nil {
			return items, nil
		}
		query.Set("cursor", *page.Page.NextCursor)
	}
}
