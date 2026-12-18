package vocalstack

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/vocalstack/go-sdk/v2/models"
)

func drain(t *testing.T, s *Session) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var texts []string
	for {
		f, err := s.Recv(ctx)
		if errors.Is(err, io.EOF) {
			return texts, nil
		}
		if err != nil {
			return texts, err
		}
		if c, ok := f.(*models.TranscriptCommitted); ok {
			texts = append(texts, c.Segment.Text)
		}
	}
}

func TestRestartCloseResumesFromTakenByte(t *testing.T) {
	defer leakCheck(t)()
	var second atomic.Int64
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready"})
		if f.i == 0 {
			f.readUntil(6400, false)
			f.conn.Close(websocket.StatusCode(1012), "restart;taken=3200")
			return
		}
		got, _ := f.readUntil(0, true)
		second.Store(int64(got))
		f.sendJSON(nil, committed(0, "carried on"))
		f.sendJSON(nil, doneFrame)
		f.conn.Close(websocket.StatusNormalClosure, "")
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	s, err := vs.Realtime.Connect(context.Background(), models.SessionOptions{}, ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SendAudio(make([]byte, 6400)); err != nil {
		t.Fatal(err)
	}
	if err := s.EOF(); err != nil {
		t.Fatal(err)
	}
	texts, err := drain(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(texts) != 1 || texts[0] != "carried on" || s.DoneReason() != "eof" {
		t.Fatalf("texts %v done %q", texts, s.DoneReason())
	}
	if second.Load() != 3200 {
		t.Fatalf("second socket got %d bytes, want 3200", second.Load())
	}
	q := fs.queries()
	if !strings.Contains(q[1], "resume_from=3200") || !strings.Contains(q[0], "resend=30000") || !strings.Contains(q[0], "heartbeat=1") {
		t.Fatalf("queries %v", q)
	}
}

func TestSilentSocketIsDroppedAndKeptAudioResent(t *testing.T) {
	defer leakCheck(t)()
	var second atomic.Int64
	fs := newFakeServer(t, func(f *fakeConn) {
		if f.i == 0 {
			f.sendJSON(nil, map[string]any{"type": "session.ready", "heartbeatS": 0.1})
			f.readUntil(1<<30, false)
			return
		}
		f.sendJSON(nil, map[string]any{"type": "session.ready", "resumeFrom": 0})
		got, _ := f.readUntil(0, true)
		second.Store(int64(got))
		f.sendJSON(nil, committed(0, "after silence"))
		f.sendJSON(nil, doneFrame)
		f.conn.Close(websocket.StatusNormalClosure, "")
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	s, err := vs.Realtime.Connect(context.Background(), models.SessionOptions{}, ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.SendAudio(make([]byte, 6400))
	time.Sleep(600 * time.Millisecond)
	_ = s.SendAudio(make([]byte, 3200))
	_ = s.EOF()
	texts, err := drain(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(texts) != 1 || second.Load() != 9600 {
		t.Fatalf("texts %v, second socket got %d bytes", texts, second.Load())
	}
	q := fs.queries()
	if len(q) != 2 || !strings.Contains(q[1], "kept_from=0") {
		t.Fatalf("queries %v", q)
	}
}

func TestCloseFrameWithoutDoneIsEngineLost(t *testing.T) {
	defer leakCheck(t)()
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready"})
		f.sendJSON(nil, committed(0, "before"))
		f.conn.Close(websocket.StatusInternalError, "")
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	s, err := vs.Realtime.Connect(context.Background(), models.SessionOptions{}, ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	texts, err := drain(t, s)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "engine_lost" || !apiErr.Retryable || len(texts) != 1 {
		t.Fatalf("texts %v err %v", texts, err)
	}
}

func TestErrorFrameEndsSessionAndReportsLostAudio(t *testing.T) {
	defer leakCheck(t)()
	release := make(chan struct{})
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready"})
		f.sendJSON(nil, map[string]any{"type": "error", "code": "slow_consumer", "message": "too slow", "retryable": false})
		<-release
	}, nil)
	defer fs.stop()
	defer close(release)
	var lost atomic.Int64
	vs := client(t, fs.URL)
	defer vs.Close()
	s, err := vs.Realtime.Connect(context.Background(), models.SessionOptions{}, ConnectOptions{OnAudioLost: func(n int64) { lost.Add(n) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = drain(t, s)
	if ErrorCode(err) != "slow_consumer" {
		t.Fatalf("err %v", err)
	}
	if err := s.SendAudio(make([]byte, 100)); ErrorCode(err) != "slow_consumer" {
		t.Fatalf("send after error: %v", err)
	}
	if lost.Load() != 100 {
		t.Fatalf("lost %d", lost.Load())
	}
}

func TestUnknownAndMalformedFramesNeverBreakTheSession(t *testing.T) {
	defer leakCheck(t)()
	var seen atomic.Int64
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready"})
		_ = f.conn.Write(f.ctx, websocket.MessageText, []byte("not json"))
		_ = f.conn.Write(f.ctx, websocket.MessageText, []byte(`{"type":7}`))
		f.sendJSON(nil, map[string]any{"type": "future.thing", "x": 1})
		f.sendJSON(nil, map[string]any{"type": "transcript.committed", "segment": "oops"})
		_ = f.conn.Write(f.ctx, websocket.MessageBinary, []byte{1, 2, 3})
		f.sendJSON(nil, committed(1, "fine"))
		f.sendJSON(nil, doneFrame)
		f.conn.Close(websocket.StatusNormalClosure, "")
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	s, err := vs.Realtime.Connect(context.Background(), models.SessionOptions{}, ConnectOptions{OnFrame: func(models.ServerFrame) {
		seen.Add(1)
		panic("a callback that panics")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	texts, err := drain(t, s)
	if err != nil || len(texts) != 2 || texts[1] != "fine" {
		t.Fatalf("texts %q err %v", texts, err)
	}
	if seen.Load() < 4 {
		t.Fatalf("on frame saw %d", seen.Load())
	}
}

func TestCancelledContextClosesTheSession(t *testing.T) {
	defer leakCheck(t)()
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready", "heartbeatS": 5})
		f.readUntil(1<<30, false)
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	ctx, cancel := context.WithCancel(context.Background())
	s, err := vs.Realtime.Connect(ctx, models.SessionOptions{}, ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SendAudio(make([]byte, 640))
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for !s.isClosed() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := s.Recv(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("recv after cancel: %v", err)
	}
	if err := s.SendAudio(make([]byte, 4)); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("send after cancel: %v", err)
	}
	s.Close()
}

func TestRecvHonoursItsOwnContext(t *testing.T) {
	defer leakCheck(t)()
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready"})
		f.readUntil(1<<30, false)
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	s, err := vs.Realtime.Connect(context.Background(), models.SessionOptions{}, ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Recv(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("recv: %v", err)
	}
	s.Close()
}

func TestFileSessionSendsTheFileAgainAfterARestartWithoutTaken(t *testing.T) {
	defer leakCheck(t)()
	file := bytes.Repeat([]byte{7}, 300*1024)
	var second atomic.Int64
	fs := newFakeServer(t, func(f *fakeConn) {
		f.sendJSON(nil, map[string]any{"type": "session.ready"})
		if f.i == 0 {
			f.readUntil(100*1024, false)
			f.sendJSON(nil, committed(0, "first run"))
			f.conn.Close(websocket.StatusCode(1012), "restart")
			return
		}
		got, _ := f.readUntil(0, true)
		second.Store(int64(got))
		f.sendJSON(nil, committed(0, "second run"))
		f.sendJSON(nil, doneFrame)
		f.conn.Close(websocket.StatusNormalClosure, "")
	}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	tr, err := vs.Realtime.TranscribeFile(context.Background(), bytes.NewReader(file), models.SessionOptions{}, TranscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Text() != "second run" || second.Load() != int64(len(file)) {
		t.Fatalf("text %q second %d", tr.Text(), second.Load())
	}
	q := fs.queries()
	if !strings.Contains(q[0], "refile=1") || strings.Contains(q[0], "resend=") {
		t.Fatalf("queries %v", q)
	}
}

func TestBareUpgradeRefusalIsCapacityExceeded(t *testing.T) {
	defer leakCheck(t)()
	fs := newFakeServer(t, func(f *fakeConn) {}, nil)
	defer fs.stop()
	vs := client(t, fs.URL)
	defer vs.Close()
	_, err := vs.Realtime.ConnectURL(context.Background(), "s", fs.URL+"/nothing", "", ConnectOptions{})
	if ErrorCode(err) != "internal" {
		t.Fatalf("err %v", err)
	}
	if code := upgradeRefused(503, nil, nil).Code; code != "capacity_exceeded" {
		t.Fatal(code)
	}
	if code := upgradeRefused(503, []byte(`{"code":"unavailable","message":"waking","data":{"retryable":true}}`), nil).Code; code != "unavailable" {
		t.Fatal(code)
	}
	if code := upgradeRefused(502, []byte("<html>"), nil).Code; code != "capacity_exceeded" {
		t.Fatal(code)
	}
}

func TestTakenFromReason(t *testing.T) {
	for reason, want := range map[string]int64{"restart;taken=48000": 48000, "restart; TAKEN = 7 ": 7, "restart": -1, "taken=abc": -1, "": -1} {
		if got := takenFrom(reason); got != want {
			t.Errorf("%q: %d, want %d", reason, got, want)
		}
	}
}
