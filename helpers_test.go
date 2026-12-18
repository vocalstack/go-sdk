package vocalstack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"go.uber.org/goleak"
)

type fakeConn struct {
	i     int
	query string
	conn  *websocket.Conn
	ctx   context.Context
}

func (f *fakeConn) sendJSON(_ *testing.T, v any) {
	b, _ := json.Marshal(v)
	_ = f.conn.Write(f.ctx, websocket.MessageText, b)
}

func (f *fakeConn) readUntil(bytes int, eof bool) (int, bool) {
	got := 0
	sawEOF := false
	for (bytes > 0 && got < bytes) || (eof && !sawEOF) {
		typ, data, err := f.conn.Read(f.ctx)
		if err != nil {
			return got, sawEOF
		}
		if typ == websocket.MessageBinary {
			got += len(data)
			continue
		}
		var m struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(data, &m)
		if m.Type == "eof" {
			sawEOF = true
		}
	}
	return got, sawEOF
}

type fakeServer struct {
	*httptest.Server
	mu      sync.Mutex
	conns   []*fakeConn
	created []map[string]any
	wg      sync.WaitGroup
}

func (s *fakeServer) queries() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, c := range s.conns {
		out = append(out, c.query)
	}
	return out
}

func newFakeServer(t *testing.T, script func(f *fakeConn), http2 http.HandlerFunc) *fakeServer {
	fs := &fakeServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/realtime/sessions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fs.mu.Lock()
		fs.created = append(fs.created, body)
		fs.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		ws := "ws" + strings.TrimPrefix(fs.URL, "http")
		_ = json.NewEncoder(w).Encode(map[string]any{"sessionId": "ses-1", "streamUrl": ws + "/socket", "expiresAt": "2030-01-01T00:00:00Z"})
	})
	mux.HandleFunc("/socket", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(-1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fs.mu.Lock()
		f := &fakeConn{i: len(fs.conns), query: r.URL.RawQuery, conn: c, ctx: ctx}
		fs.conns = append(fs.conns, f)
		fs.mu.Unlock()
		fs.wg.Add(1)
		defer fs.wg.Done()
		script(f)
		c.CloseNow()
	})
	if http2 != nil {
		mux.HandleFunc("/", http2)
	}
	fs.Server = httptest.NewServer(mux)
	return fs
}

func (s *fakeServer) stop() {
	s.CloseClientConnections()
	s.Close()
	s.wg.Wait()
}

func leakCheck(t *testing.T) func() {
	t.Helper()
	opts := goleak.IgnoreCurrent()
	return func() {
		goleak.VerifyNone(t, opts)
	}
}

func client(t *testing.T, base string, opts ...Option) *Client {
	t.Helper()
	vs, err := New(append([]Option{WithBaseURL(base), WithAPIKey("vs_key_test"), WithReadyDeadline(5 * time.Second)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

func committed(seq int, text string) map[string]any {
	return map[string]any{"type": "transcript.committed", "segment": map[string]any{"seq": seq, "speaker": 0, "start": 0, "end": 1, "text": text, "words": []any{}}}
}

var doneFrame = map[string]any{"type": "session.done", "reason": "eof", "stats": map[string]any{"audioS": 1, "processingS": 0.5, "realtimeFactor": 2}}
