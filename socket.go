package vocalstack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/vocalstack/go-sdk/v2/models"
)

type UnknownFrame struct {
	Type string
	Raw  json.RawMessage
}

func (f *UnknownFrame) FrameType() string { return f.Type }

type CloseError struct {
	Code   int
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("vocalstack: socket closed (%d: %s)", e.Code, e.Reason)
	}
	return fmt.Sprintf("vocalstack: socket closed (%d)", e.Code)
}

type Message struct {
	Binary bool
	Data   []byte
}

type Socket struct {
	conn   *websocket.Conn
	once   sync.Once
	closed chan struct{}
}

func dialHeader(ctx context.Context, t *transport, withAuth bool) (http.Header, error) {
	h := http.Header{}
	if withAuth {
		var err error
		if h, err = t.authHeader(ctx); err != nil {
			return nil, err
		}
	}
	if t.userAgent != "" {
		h.Set("User-Agent", t.userAgent)
	}
	return h, nil
}

func openSocket(ctx context.Context, t *transport, u string, withAuth bool) (*Socket, error) {
	h, err := dialHeader(ctx, t, withAuth)
	if err != nil {
		return nil, err
	}
	c, oe := dialWS(ctx, u, h, t.readyDeadline)
	if oe != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, oe.err
	}
	c.SetReadLimit(-1)
	return &Socket{conn: c, closed: make(chan struct{})}, nil
}

func (s *Socket) RecvMessage(ctx context.Context) (Message, error) {
	typ, data, err := s.conn.Read(ctx)
	if err != nil {
		return Message{}, s.readErr(ctx, err)
	}
	return Message{Binary: typ == websocket.MessageBinary, Data: data}, nil
}

func (s *Socket) Recv(ctx context.Context) (models.Frame, error) {
	for {
		m, err := s.RecvMessage(ctx)
		if err != nil {
			return nil, err
		}
		if m.Binary {
			continue
		}
		if f := parseAnyFrame(m.Data); f != nil {
			return f, nil
		}
	}
}

func parseAnyFrame(data []byte) models.Frame {
	if f, err := models.ParseSubscriberFrame(data); err == nil && f != nil {
		return f
	}
	if f, err := models.ParseServerFrame(data); err == nil && f != nil {
		return f
	}
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(data, &head) != nil || head.Type == "" {
		return nil
	}
	return &UnknownFrame{Type: head.Type, Raw: append(json.RawMessage(nil), data...)}
}

func (s *Socket) Send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.conn.Write(ctx, websocket.MessageText, b)
}

func (s *Socket) readErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-s.closed:
		return io.EOF
	default:
	}
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		if ce.Code == websocket.StatusNormalClosure || ce.Code == websocket.StatusNoStatusRcvd {
			return io.EOF
		}
		return &CloseError{Code: int(ce.Code), Reason: ce.Reason}
	}
	return &APIError{Code: "engine_lost", Message: "the socket was lost", Retryable: true, cause: err}
}

func (s *Socket) Close() error {
	var err error
	s.once.Do(func() {
		close(s.closed)
		err = s.conn.Close(websocket.StatusNormalClosure, "")
		if err != nil {
			s.conn.CloseNow()
			err = nil
		}
	})
	return err
}

type openError struct {
	err        *APIError
	answered   bool
	retryAfter time.Duration
	unanswered bool
	restart    bool
	taken      int64
}

func dialWS(ctx context.Context, u string, h http.Header, deadline time.Duration) (*websocket.Conn, *openError) {
	parsed, perr := url.Parse(u)
	if perr != nil || (parsed.Scheme != "ws" && parsed.Scheme != "wss" && parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, &openError{err: newError("engine_unavailable", fmt.Sprintf("connect failed: not a socket URL: %q", u), false), taken: -1}
	}
	dctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	c, resp, err := websocket.Dial(dctx, u, &websocket.DialOptions{HTTPHeader: h, CompressionMode: websocket.CompressionDisabled})
	if err == nil {
		return c, nil
	}
	if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		var body []byte
		if resp.Body != nil {
			body, _ = io.ReadAll(resp.Body)
		}
		oe := &openError{err: upgradeRefused(resp.StatusCode, body, resp.Header), answered: true, taken: -1}
		if resp.StatusCode == 503 {
			if d, ok := parseRetryAfter(resp.Header.Get("Retry-After")); ok {
				oe.retryAfter = d
			}
		}
		return nil, oe
	}
	if ctx.Err() == nil && dctx.Err() != nil {
		e := capacityExceeded(fmt.Sprintf("the upgrade was not answered within %s", deadline))
		e.cause = err
		return nil, &openError{err: e, taken: -1}
	}
	e := newError("engine_unavailable", "connect failed: "+strings.TrimPrefix(err.Error(), "failed to WebSocket dial: "), true)
	e.cause = err
	return nil, &openError{err: e, unanswered: true, taken: -1}
}
