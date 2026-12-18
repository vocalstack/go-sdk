package vocalstack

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
)

const unavailableWait = 2 * time.Second

type transport struct {
	baseURL         string
	apiKey          string
	token           string
	tokenSource     TokenSource
	actingPrincipal string
	deviceID        string
	http            *http.Client
	ownHTTP         bool
	maxRetries      int
	readyDeadline   time.Duration
	userAgent       string
	waitCeiling     time.Duration
}

func newTransport(s settings) *transport {
	hc := s.httpClient
	own := hc == nil
	if own {
		hc = &http.Client{Timeout: s.timeout}
	}
	nc := *hc
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &transport{
		baseURL:         trimSlash(s.baseURL),
		apiKey:          s.apiKey,
		token:           s.token,
		tokenSource:     s.tokenSource,
		actingPrincipal: s.actingPrincipal,
		deviceID:        s.deviceID,
		http:            &nc,
		ownHTTP:         own,
		maxRetries:      s.maxRetries,
		readyDeadline:   s.readyDeadline,
		userAgent:       s.userAgent,
		waitCeiling:     s.retryWaitCeiling,
	}
}

func (t *transport) closeIdle() {
	if t.ownHTTP {
		t.http.CloseIdleConnections()
	}
}

func (t *transport) bearer(ctx context.Context) (string, error) {
	if t.apiKey != "" {
		return t.apiKey, nil
	}
	if t.tokenSource != nil {
		return t.tokenSource(ctx)
	}
	return t.token, nil
}

func (t *transport) authHeader(ctx context.Context) (http.Header, error) {
	h := http.Header{}
	key, err := t.bearer(ctx)
	if err != nil {
		return nil, err
	}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h, nil
}

func (t *transport) wsURL(path string, q query) string {
	base := t.baseURL
	if strings.HasPrefix(base, "http") {
		base = "ws" + base[4:]
	}
	u := base + path
	if enc := q.encode(); enc != "" {
		u += "?" + enc
	}
	return u
}

type query struct {
	keys []string
	vals map[string]string
}

func (q *query) set(k, v string) {
	if v == "" {
		return
	}
	if q.vals == nil {
		q.vals = map[string]string{}
	}
	if _, ok := q.vals[k]; !ok {
		q.keys = append(q.keys, k)
	}
	q.vals[k] = v
}

func (q *query) setInt(k string, v *int64) {
	if v != nil {
		q.set(k, strconv.FormatInt(*v, 10))
	}
}

func (q *query) setInt0(k string, v int) {
	if v != 0 {
		q.set(k, strconv.Itoa(v))
	}
}

func (q *query) setFloat(k string, v *float64) {
	if v != nil {
		q.set(k, formatFloat(*v))
	}
}

func (q *query) setBool(k string, v *bool) {
	if v != nil {
		q.set(k, strconv.FormatBool(*v))
	}
}

func (q *query) access(a Access) {
	q.set("listenerToken", a.ListenerToken)
	q.set("shareCode", a.ShareCode)
}

func (q query) encode() string {
	if len(q.keys) == 0 {
		return ""
	}
	parts := make([]string, 0, len(q.keys))
	for _, k := range q.keys {
		parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(q.vals[k]))
	}
	return strings.Join(parts, "&")
}

func formatFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

type Access struct {
	ListenerToken string
	ShareCode     string
}

type callSettings struct {
	idempotencyKey string
	header         http.Header
}

type CallOption func(*callSettings)

func WithIdempotencyKey(key string) CallOption {
	return func(c *callSettings) { c.idempotencyKey = key }
}

func WithHeader(name, value string) CallOption {
	return func(c *callSettings) {
		if c.header == nil {
			c.header = http.Header{}
		}
		c.header.Set(name, value)
	}
}

type bodyFunc func() (io.Reader, string, error)

type request struct {
	method    string
	path      string
	query     query
	jsonBody  any
	hasJSON   bool
	form      url.Values
	body      bodyFunc
	once      bool
	accept    string
	call      callSettings
	anonymous bool
	noRetry   bool
	oauth     bool
}

func (r *request) with(opts []CallOption) *request {
	for _, o := range opts {
		o(&r.call)
	}
	return r
}

type response struct {
	status int
	header http.Header
	body   []byte
}

func retries(status int, code, method, idem string) bool {
	if status == 429 {
		return true
	}
	if status != 503 || code != "unavailable" {
		return false
	}
	switch strings.ToUpper(method) {
	case "GET", "HEAD", "DELETE":
		return true
	}
	return idem != ""
}

func (t *transport) do(ctx context.Context, r *request) (*response, error) {
	var payload []byte
	var contentType string
	if r.hasJSON {
		b, err := json.Marshal(r.jsonBody)
		if err != nil {
			return nil, fmt.Errorf("vocalstack: encoding the request body: %w", err)
		}
		payload, contentType = b, "application/json"
	} else if r.form != nil {
		payload, contentType = []byte(r.form.Encode()), "application/x-www-form-urlencoded"
	}
	u := t.baseURL + r.path
	if enc := r.query.encode(); enc != "" {
		u += "?" + enc
	}
	attempt := 0
	for {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		} else if r.body != nil {
			b, ct, err := r.body()
			if err != nil {
				return nil, err
			}
			body, contentType = b, ct
		}
		req, err := http.NewRequestWithContext(ctx, r.method, u, body)
		if err != nil {
			return nil, fmt.Errorf("vocalstack: %w", err)
		}
		accept := r.accept
		if accept == "" {
			accept = "application/json"
		}
		req.Header.Set("Accept", accept)
		if t.userAgent != "" {
			req.Header.Set("User-Agent", t.userAgent)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range r.call.header {
			req.Header[k] = v
		}
		if !r.anonymous {
			key, err := t.bearer(ctx)
			if err != nil {
				return nil, err
			}
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
		}
		if t.actingPrincipal != "" {
			req.Header.Set("X-Acting-Principal", t.actingPrincipal)
		}
		if t.deviceID != "" {
			req.Header.Set("X-Device-Id", t.deviceID)
		}
		if r.call.idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", r.call.idempotencyKey)
		}
		resp, err := t.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &APIError{Code: "unavailable", Message: "could not reach the VocalStack API", Retryable: true, cause: err}
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &APIError{Code: "unavailable", Message: "the VocalStack API answer was cut short", Retryable: true, StatusCode: resp.StatusCode, cause: err}
		}
		if resp.StatusCode < 400 {
			return &response{status: resp.StatusCode, header: resp.Header, body: data}, nil
		}
		var apiErr *APIError
		if r.oauth {
			apiErr = fromOAuth(data, resp.StatusCode, resp.Header)
		} else {
			apiErr = fromEnvelope(data, resp.StatusCode, resp.Header)
		}
		canRepeat := !r.noRetry && (r.body == nil || !r.once)
		if canRepeat && attempt < t.maxRetries && retries(resp.StatusCode, apiErr.Code, r.method, r.call.idempotencyKey) {
			wait, ok := apiErr.RetryAfter()
			if !ok && apiErr.Code == "unavailable" {
				wait, ok = unavailableWait, true
			}
			if ok && wait <= t.waitCeiling {
				attempt++
				if err := sleepCtx(ctx, wait); err != nil {
					return nil, err
				}
				continue
			}
		}
		return nil, apiErr
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

func (t *transport) json(ctx context.Context, r *request, out any) error {
	resp, err := t.do(ctx, r)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(resp.body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(resp.body, out); err != nil {
		var mismatch *json.UnmarshalTypeError
		if errors.As(err, &mismatch) {
			return nil
		}
		return &APIError{Code: "internal", Message: "the API answered with a body that is not JSON", StatusCode: resp.status, Header: resp.header, Body: resp.body, cause: err}
	}
	return nil
}

func (t *transport) bytes(ctx context.Context, r *request) ([]byte, error) {
	if r.accept == "" {
		r.accept = "*/*"
	}
	resp, err := t.do(ctx, r)
	if err != nil {
		return nil, err
	}
	return resp.body, nil
}

func get(path string) *request { return &request{method: "GET", path: path} }

func post(path string) *request { return &request{method: "POST", path: path} }

func withJSON(r *request, v any) *request {
	r.jsonBody, r.hasJSON = v, true
	return r
}

func esc(segment string) string { return strings.ReplaceAll(url.QueryEscape(segment), "+", "%20") }
