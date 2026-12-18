package vocalstack

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/vocalstack/go-sdk/v2/models"
)

const CatchUpFailed = "catch-up failed"

type SubscriptionEventKind string

const (
	SubscriptionSnapshot SubscriptionEventKind = "snapshot"
	SubscriptionFrame    SubscriptionEventKind = "frame"
	SubscriptionAudio    SubscriptionEventKind = "audio"
	SubscriptionClosed   SubscriptionEventKind = "closed"
)

type SubscriptionEvent struct {
	Kind     SubscriptionEventKind
	Snapshot *models.TranscriptSnapshot
	Reason   string
	Frame    models.Frame
	Seq      *int64
	Audio    []byte
}

type CatchUpLimits struct {
	Waits       []time.Duration
	GiveUpAfter time.Duration
	MostHeld    int
}

type heldFrame struct {
	seq   *int64
	frame models.Frame
}

type Subscription struct {
	TranscriptionID string

	conn   *websocket.Conn
	snap   func(ctx context.Context, after *int64) (*models.TranscriptSnapshot, error)
	limits CatchUpLimits
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	cursor    int64
	snapshot  *models.TranscriptSnapshot
	sealed    []string
	queue     []SubscriptionEvent
	buffering []heldFrame
	catching  bool
	closed    bool
	saidClose bool
	gone      bool
	goneWhy   string
	readyCh   chan struct{}
	ready     bool
	readErr   error

	sigMu sync.Mutex
	sig   chan struct{}
}

func (s *TranscriptionsService) Subscribe(ctx context.Context, id string, p SubscribeParams) (*Subscription, error) {
	var q query
	q.set("lang", p.Lang)
	q.access(p.Access)
	if p.AsListener {
		q.set("role", "listener")
	}
	q.set("device", s.t.deviceID)
	h, err := dialHeader(ctx, s.t, !p.AsListener)
	if err != nil {
		return nil, err
	}
	snap := func(ctx context.Context, after *int64) (*models.TranscriptSnapshot, error) {
		return s.Transcript(ctx, id, TranscriptParams{Access: p.Access, After: after, Lang: p.Lang, AsListener: p.AsListener})
	}
	return openSubscription(ctx, id, s.t.wsURL(s.path(id, "/subscribe"), q), h, s.t.readyDeadline, snap, p)
}

func openSubscription(ctx context.Context, id, u string, h http.Header, deadline time.Duration, snap func(context.Context, *int64) (*models.TranscriptSnapshot, error), p SubscribeParams) (*Subscription, error) {
	c, oe := dialWS(ctx, u, h, deadline)
	if oe != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, oe.err
	}
	c.SetReadLimit(-1)
	limits := p.CatchUp
	if len(limits.Waits) == 0 {
		limits.Waits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}
	}
	if limits.GiveUpAfter <= 0 {
		limits.GiveUpAfter = time.Minute
	}
	if limits.MostHeld <= 0 {
		limits.MostHeld = 5000
	}
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	sub := &Subscription{
		TranscriptionID: id,
		conn:            c,
		snap:            snap,
		limits:          limits,
		ctx:             sctx,
		cancel:          cancel,
		cursor:          -1,
		buffering:       []heldFrame{},
		readyCh:         make(chan struct{}),
		sig:             make(chan struct{}),
	}
	sub.wg.Add(1)
	go sub.read()
	wait := time.NewTimer(15 * time.Second)
	defer wait.Stop()
	select {
	case <-sub.readyCh:
	case <-wait.C:
		sub.Close()
		return nil, newError("engine_unavailable", "no subscribe.ready", true)
	case <-ctx.Done():
		sub.Close()
		return nil, ctx.Err()
	}
	sub.mu.Lock()
	ok := sub.ready
	sub.mu.Unlock()
	if !ok {
		sub.Close()
		return nil, newError("engine_unavailable", "socket closed before subscribe.ready", true)
	}
	if p.Audio {
		sub.SetAudio(true)
	}
	if p.Background {
		sub.SetBackground(true)
	}
	var err error
	if p.Since != nil && *p.Since >= 0 {
		sub.mu.Lock()
		sub.cursor = *p.Since
		sub.mu.Unlock()
		err = sub.resnapshot(ctx, "gap")
	} else {
		err = sub.resnapshot(ctx, "initial")
	}
	if err != nil {
		sub.Close()
		return nil, err
	}
	return sub, nil
}

func (s *Subscription) signal() <-chan struct{} {
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	return s.sig
}

func (s *Subscription) changed() {
	s.sigMu.Lock()
	close(s.sig)
	s.sig = make(chan struct{})
	s.sigMu.Unlock()
}

func (s *Subscription) read() {
	defer s.wg.Done()
	readyOnce := sync.Once{}
	markReady := func() { readyOnce.Do(func() { close(s.readyCh) }) }
	defer markReady()
	for {
		typ, data, err := s.conn.Read(s.ctx)
		if err != nil {
			reason := ""
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				reason = ce.Reason
			}
			s.mu.Lock()
			s.gone = true
			s.goneWhy = reason
			if s.buffering == nil || !s.ready {
				s.sayClosed(reason)
				s.closed = true
			}
			s.mu.Unlock()
			s.changed()
			return
		}
		if typ == websocket.MessageBinary {
			s.mu.Lock()
			s.push(SubscriptionEvent{Kind: SubscriptionAudio, Audio: data})
			s.mu.Unlock()
			s.changed()
			continue
		}
		var head struct {
			Type   string   `json:"type"`
			Sealed []string `json:"sealed"`
		}
		if json.Unmarshal(data, &head) != nil {
			continue
		}
		if head.Type == "subscribe.ready" {
			s.mu.Lock()
			if !s.ready {
				s.ready = true
				s.sealed = head.Sealed
				s.mu.Unlock()
				markReady()
				continue
			}
			s.mu.Unlock()
		}
		f := parseAnyFrame(data)
		if f == nil {
			continue
		}
		s.mu.Lock()
		s.onFrame(f, frameSeq(data))
		s.mu.Unlock()
		s.changed()
	}
}

func frameSeq(data []byte) *int64 {
	var m struct {
		Cursor *json.Number `json:"cursor"`
		Seq    *json.Number `json:"seq"`
	}
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	for _, n := range []*json.Number{m.Cursor, m.Seq} {
		if n == nil {
			continue
		}
		if v, err := n.Int64(); err == nil {
			return &v
		}
		if f, err := n.Float64(); err == nil {
			v := int64(f)
			return &v
		}
	}
	return nil
}

func (s *Subscription) push(ev SubscriptionEvent) {
	s.queue = append(s.queue, ev)
}

func (s *Subscription) sayClosed(reason string) {
	if s.saidClose {
		return
	}
	s.saidClose = true
	s.push(SubscriptionEvent{Kind: SubscriptionClosed, Reason: reason})
}

func (s *Subscription) onFrame(f models.Frame, seq *int64) {
	if s.closed {
		return
	}
	if s.buffering != nil {
		if len(s.buffering) >= s.limits.MostHeld {
			s.giveUp()
			return
		}
		s.buffering = append(s.buffering, heldFrame{seq: seq, frame: f})
		return
	}
	if seq != nil {
		if *seq <= s.cursor {
			return
		}
		if *seq > s.cursor+1 {
			s.buffering = []heldFrame{{seq: seq, frame: f}}
			s.startCatchUp()
			return
		}
		s.cursor = *seq
		if f.FrameType() == "noop" {
			return
		}
	}
	s.push(SubscriptionEvent{Kind: SubscriptionFrame, Frame: f, Seq: seq})
}

func (s *Subscription) giveUp() {
	if s.closed {
		return
	}
	s.buffering = nil
	s.sayClosed(CatchUpFailed)
	s.closed = true
	s.cancel()
}

func (s *Subscription) startCatchUp() {
	if s.catching {
		return
	}
	s.catching = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.catchUp()
		s.mu.Lock()
		s.catching = false
		s.mu.Unlock()
		s.changed()
	}()
}

func (s *Subscription) catchUp() {
	until := time.Now().Add(s.limits.GiveUpAfter)
	for n := 0; ; n++ {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return
		}
		err := s.resnapshot(s.ctx, "gap")
		if err == nil {
			return
		}
		if s.ctx.Err() != nil || refusedForGood(err) {
			break
		}
		wait := s.limits.Waits[min(n, len(s.limits.Waits)-1)]
		var ae *APIError
		if errors.As(err, &ae) {
			if d, ok := ae.RetryAfter(); ok && d > wait {
				wait = d
			}
		}
		if time.Now().Add(wait).After(until) {
			break
		}
		if sleepCtx(s.ctx, wait) != nil {
			return
		}
	}
	s.mu.Lock()
	s.giveUp()
	s.mu.Unlock()
}

func refusedForGood(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) || ae.Retryable || ae.StatusCode == 0 {
		return false
	}
	return ae.StatusCode >= 400 && ae.StatusCode < 500 && ae.StatusCode != 408 && ae.StatusCode != 429
}

func (s *Subscription) resnapshot(ctx context.Context, reason string) error {
	var after *int64
	s.mu.Lock()
	if reason == "gap" {
		c := s.cursor
		after = &c
	}
	s.mu.Unlock()
	snap, err := s.snap(ctx, after)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed && reason == "gap" {
		s.mu.Unlock()
		return nil
	}
	if reason == "initial" || s.snapshot == nil {
		s.snapshot = snap
	} else {
		s.snapshot = mergeSnapshot(s.snapshot, snap)
	}
	if snap.LastSeq > s.cursor {
		s.cursor = snap.LastSeq
	}
	s.push(SubscriptionEvent{Kind: SubscriptionSnapshot, Snapshot: snap, Reason: reason})
	held := s.buffering
	s.buffering = nil
	for _, b := range held {
		s.onFrame(b.frame, b.seq)
	}
	if s.gone && s.buffering == nil {
		s.sayClosed(s.goneWhy)
		s.closed = true
	}
	s.mu.Unlock()
	s.changed()
	return nil
}

func mergeSnapshot(base, delta *models.TranscriptSnapshot) *models.TranscriptSnapshot {
	out := *delta
	segs := map[int64]models.SegmentView{}
	for _, sg := range base.Segments {
		segs[sg.Seq] = sg
	}
	for _, sg := range delta.Segments {
		segs[sg.Seq] = sg
	}
	out.Segments = make([]models.SegmentView, 0, len(segs))
	for _, sg := range segs {
		out.Segments = append(out.Segments, sg)
	}
	sort.Slice(out.Segments, func(i, j int) bool { return out.Segments[i].Seq < out.Segments[j].Seq })
	sents := map[int64]models.SentenceView{}
	for _, sn := range base.Sentences {
		sents[sn.SentenceID] = sn
	}
	for _, sn := range delta.Sentences {
		sents[sn.SentenceID] = sn
	}
	out.Sentences = make([]models.SentenceView, 0, len(sents))
	for _, sn := range sents {
		out.Sentences = append(out.Sentences, sn)
	}
	sort.Slice(out.Sentences, func(i, j int) bool { return out.Sentences[i].SentenceID < out.Sentences[j].SentenceID })
	if len(delta.Speakers) == 0 {
		out.Speakers = base.Speakers
	}
	if len(delta.Spans) == 0 {
		out.Spans = base.Spans
	}
	return &out
}

func (s *Subscription) Snapshot() *models.TranscriptSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}

func (s *Subscription) Cursor() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}

func (s *Subscription) Sealed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sealed...)
}

func (s *Subscription) Recv(ctx context.Context) (SubscriptionEvent, error) {
	for {
		ch := s.signal()
		s.mu.Lock()
		if len(s.queue) > 0 {
			ev := s.queue[0]
			s.queue[0] = SubscriptionEvent{}
			s.queue = s.queue[1:]
			s.mu.Unlock()
			return ev, nil
		}
		if s.closed {
			s.mu.Unlock()
			return SubscriptionEvent{}, io.EOF
		}
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return SubscriptionEvent{}, ctx.Err()
		}
	}
}

func (s *Subscription) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.conn.Write(s.ctx, websocket.MessageText, b)
}

func (s *Subscription) SetLanguage(lang string) error {
	if lang == "" {
		lang = "none"
	}
	return s.send(map[string]any{"type": "subscribe.update", "lang": lang})
}

func (s *Subscription) SetAudio(enabled bool) error {
	return s.send(map[string]any{"type": "subscribe.update", "audio": enabled})
}

func (s *Subscription) SetBackground(enabled bool) error {
	return s.send(map[string]any{"type": "subscribe.update", "background": enabled})
}

func (s *Subscription) AskBackground(fromS float64) error {
	if fromS < 0 {
		return nil
	}
	return s.send(map[string]any{"type": "subscribe.update", "backgroundFromS": fromS})
}

func (s *Subscription) AskVoiceFrom(sentenceID int64) error {
	if sentenceID < 0 {
		return nil
	}
	return s.send(map[string]any{"type": "subscribe.update", "voiceFromSentenceId": sentenceID})
}

func (s *Subscription) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.changed()
	if err := s.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		s.conn.CloseNow()
	}
	s.cancel()
	s.wg.Wait()
	return nil
}
