package vocalstack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/vocalstack/go-sdk/v2/models"
)

const (
	restartClose      = 1012
	restartTries      = 3
	steadyFor         = 30 * time.Second
	earlyRecoveries   = 1
	maxPendingBytes   = 4 * 1024 * 1024
	defaultResendBuf  = 30 * time.Second
	refusedTotal      = 90 * time.Second
	lostTotal         = 90 * time.Second
	lastTry           = 5 * time.Second
	fileFrames        = 1024
	jitter            = 0.3
	keptFrames        = 32
	liveFrames        = 256
	OpusPacketBytes   = 1280
	heartbeatsMissed  = 3
	watchEveryMost    = time.Second
	watchLate         = 2 * time.Second
	firstRetryMost    = 30 * time.Second
	defaultFileChunk  = 256 * 1024
	pcmBytesPerSecond = 16000 * 4
)

var (
	lostWaits           = []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 15 * time.Second, 15 * time.Second, 15 * time.Second}
	lostUnansweredWaits = []time.Duration{2 * time.Second, 3 * time.Second, 4 * time.Second}
	takenRe             = regexp.MustCompile(`(?i)^\s*taken\s*=\s*([0-9]{1,15})\s*$`)
	ErrSessionClosed    = errors.New("vocalstack: the realtime session is closed")
)

var (
	randMu sync.Mutex
	rng    = rand.New(rand.NewSource(time.Now().UnixNano()))
)

func uniform(a, b float64) float64 {
	randMu.Lock()
	defer randMu.Unlock()
	return a + (b-a)*rng.Float64()
}

func jittered(d time.Duration) time.Duration {
	return time.Duration(float64(d) * uniform(1-jitter, 1+jitter))
}

func takenFrom(reason string) int64 {
	for _, p := range strings.Split(reason, ";") {
		if m := takenRe.FindStringSubmatch(p); m != nil {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				return n
			}
		}
	}
	return -1
}

func withQuery(u, name, value string) string {
	head, tail := u, ""
	if i := strings.IndexByte(u, '#'); i >= 0 {
		head, tail = u[:i], u[i:]
	}
	sep := "?"
	if strings.Contains(head, "?") {
		sep = "&"
	}
	return head + sep + name + "=" + value + tail
}

func withInt(u, name string, v int64) string { return withQuery(u, name, strconv.FormatInt(v, 10)) }

func withResend(u string, ms float64) string {
	if ms >= 1 {
		return withInt(u, "resend", int64(ms))
	}
	return u
}

func readyNumber(ready []byte, key string) (float64, bool) {
	if len(ready) == 0 {
		return 0, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(ready, &m) != nil {
		return 0, false
	}
	raw, ok := m[key]
	if !ok {
		return 0, false
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func heartbeatOf(ready []byte) time.Duration {
	f, ok := readyNumber(ready, "heartbeatS")
	if !ok || f <= 0 {
		return 0
	}
	return time.Duration(f * float64(time.Second))
}

func resumeFromOf(ready []byte) int64 {
	f, ok := readyNumber(ready, "resumeFrom")
	if !ok || f < 0 || f != math.Trunc(f) {
		return -1
	}
	return int64(f)
}

func bytesPerSecond(o models.SessionOptions) int64 {
	rate, ch := int64(16000), int64(1)
	if o.Audio != nil {
		if o.Audio.SampleRate != nil && *o.Audio.SampleRate > 0 {
			rate = *o.Audio.SampleRate
		}
		if o.Audio.Channels != nil && *o.Audio.Channels > 0 {
			ch = *o.Audio.Channels
		}
	}
	return rate * ch * 4
}

func inputKind(o models.SessionOptions) string {
	if o.Input != nil && o.Input.Kind != nil {
		return string(*o.Input.Kind)
	}
	return ""
}

func wholeFileKind(kind string) bool { return kind == "file" || kind == "url" }

func resendBytes(o models.SessionOptions, buffer time.Duration) int64 {
	if wholeFileKind(inputKind(o)) {
		return 0
	}
	return int64(math.Ceil(float64(bytesPerSecond(o)) * buffer.Seconds()))
}

type wsConn struct {
	c      *websocket.Conn
	ready  []byte
	heard  atomic.Int64
	silent atomic.Bool
}

type textEntry struct {
	at   int64
	text []byte
	sent bool
}

type inboxItem struct {
	frame models.ServerFrame
	rerun bool
}

type fileRun struct {
	src      io.Reader
	at       io.ReaderAt
	offset   int64
	chunk    int
	origin   int64
	end      int64
	eofQueue bool
	pumping  bool
	opened   bool
	stamp    string
	reread   bool
}

func stampOf(src io.Reader) string {
	switch f := src.(type) {
	case *os.File:
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return ""
		}
		return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
	case interface{ Size() int64 }:
		if _, ok := src.(io.ReaderAt); ok {
			return strconv.FormatInt(f.Size(), 10)
		}
	}
	return ""
}

func newFileRun(src io.Reader, chunk int, origin int64) *fileRun {
	f := &fileRun{src: src, chunk: chunk, origin: origin, end: -1}
	f.stamp = stampOf(src)
	if f.stamp != "" {
		if at, ok := src.(io.ReaderAt); ok {
			f.at = at
			f.reread = true
			if sk, ok := src.(io.Seeker); ok {
				if off, err := sk.Seek(0, io.SeekCurrent); err == nil {
					f.offset = off
				}
			}
		}
	}
	return f
}

func rereadable(src io.Reader) bool { return newFileRun(src, 1, 0).reread }

type ConnectOptions struct {
	ReadyDeadline     time.Duration
	OnFrame           func(models.ServerFrame)
	ResendBuffer      time.Duration
	ResendBufferBytes *int64
	OnAudioLost       func(bytes int64)
	Refile            bool
	NoHeartbeat       bool
}

type sessionParams struct {
	id            string
	streamURL     string
	readyDeadline time.Duration
	onFrame       func(models.ServerFrame)
	onAudioLost   func(int64)
	ringBytes     int64
	bps           int64
	inputKind     string
	refile        bool
	heartbeat     bool
	opus          bool
}

type Session struct {
	ID string

	streamURL     string
	readyDeadline time.Duration
	onFrame       func(models.ServerFrame)
	onAudioLost   func(int64)
	ringBytes     int64
	bps           int64
	wholeFile     bool
	refile        bool
	heartbeat     bool
	opus          bool
	epoch         time.Time

	header    http.Header
	ctx       context.Context
	cancel    context.CancelFunc
	stopAfter func() bool
	wg        sync.WaitGroup

	mu              sync.Mutex
	conn            *wsConn
	dead            bool
	ring            [][]byte
	ringStart       int64
	sent            int64
	started         int64
	handed          int64
	base            int64
	from            int64
	resume          int64
	taken           bool
	kept            int64
	texts           []*textEntry
	textsDone       int
	framesGone      int64
	file            *fileRun
	reconnects      int
	earlyRecoveries int
	openedAt        time.Time
	lastSeq         atomic.Int64

	current    atomic.Pointer[wsConn]
	inCallback atomic.Int32

	st         sync.Mutex
	inbox      []inboxItem
	doneReason string
	done       bool
	stats      *models.SessionStats
	err        error
	closed     bool
	reruns     int

	sigMu sync.Mutex
	sig   chan struct{}
}

func (s *Session) Encoding() string {
	if s.opus {
		return "opus"
	}
	return "pcm_f32le"
}

func (s *Session) DoneReason() string {
	s.st.Lock()
	defer s.st.Unlock()
	return s.doneReason
}

func (s *Session) Stats() *models.SessionStats {
	s.st.Lock()
	defer s.st.Unlock()
	return s.stats
}

func (s *Session) Err() error {
	s.st.Lock()
	defer s.st.Unlock()
	return s.err
}

func (s *Session) Reruns() int {
	s.st.Lock()
	defer s.st.Unlock()
	return s.reruns
}

func (s *Session) signal() <-chan struct{} {
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	return s.sig
}

func (s *Session) changed() {
	s.sigMu.Lock()
	close(s.sig)
	s.sig = make(chan struct{})
	s.sigMu.Unlock()
}

func (s *Session) over() bool {
	s.st.Lock()
	defer s.st.Unlock()
	return s.closed || s.err != nil || s.done
}

func (s *Session) isClosed() bool {
	s.st.Lock()
	defer s.st.Unlock()
	return s.closed
}

func (s *Session) since() int64 { return int64(time.Since(s.epoch)) }

func connectSession(ctx context.Context, h http.Header, p sessionParams) (*Session, error) {
	if p.bps < 1 {
		p.bps = 1
	}
	p.opus = p.opus && !wholeFileKind(p.inputKind)
	streamURL := p.streamURL
	if p.opus {
		streamURL = withQuery(streamURL, "audio", "opus")
	}
	p.streamURL = streamURL
	p.refile = p.refile && wholeFileKind(p.inputKind)
	plain := withResend(streamURL, float64(p.ringBytes)*1000/float64(p.bps))
	if p.refile {
		plain = withInt(plain, "refile", 1)
	}
	if p.heartbeat {
		plain = withInt(plain, "heartbeat", 1)
	}
	u := plain
	var conn *wsConn
	for tries := 0; ; tries++ {
		c, oe := openReady(ctx, u, h, p.readyDeadline, p.onFrame, false)
		if oe == nil {
			conn = c
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		asked := oe.retryAfter
		if (!oe.restart && asked <= 0) || tries >= restartTries {
			return nil, oe.err
		}
		var wait time.Duration
		if asked <= 0 {
			wait = jittered(time.Duration(1<<tries) * time.Second)
		} else {
			wait = time.Duration(float64(minDur(asked, firstRetryMost)) * uniform(1, 1+jitter))
		}
		if err := sleepCtx(ctx, wait); err != nil {
			return nil, err
		}
		u = plain
		if p.ringBytes > 0 && oe.restart && oe.taken == 0 {
			u = withInt(plain, "resume_from", 0)
		}
	}
	return newSession(ctx, conn, h, p), nil
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func newSession(parent context.Context, conn *wsConn, h http.Header, p sessionParams) *Session {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	s := &Session{
		ID:            p.id,
		streamURL:     p.streamURL,
		readyDeadline: p.readyDeadline,
		onFrame:       p.onFrame,
		onAudioLost:   p.onAudioLost,
		ringBytes:     p.ringBytes,
		bps:           p.bps,
		wholeFile:     wholeFileKind(p.inputKind),
		refile:        p.refile,
		heartbeat:     p.heartbeat,
		opus:          p.opus,
		epoch:         time.Now(),
		ctx:           ctx,
		cancel:        cancel,
		conn:          conn,
		from:          -1,
		resume:        -1,
		kept:          -1,
		framesGone:    -1,
		openedAt:      time.Now(),
		sig:           make(chan struct{}),
	}
	s.header = h
	s.lastSeq.Store(-1)
	s.current.Store(conn)
	s.wg.Add(1)
	go s.run(conn)
	s.stopAfter = context.AfterFunc(parent, func() { s.Close() })
	return s
}
