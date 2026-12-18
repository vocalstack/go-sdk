package vocalstack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/vocalstack/go-sdk/v2/models"
)

func openReady(ctx context.Context, u string, h http.Header, deadline time.Duration, onFrame func(models.ServerFrame), inAll bool) (*wsConn, *openError) {
	c, oe := dialWS(ctx, u, h, deadline)
	if oe != nil {
		return nil, oe
	}
	c.SetReadLimit(-1)
	hard := time.Now().Add(deadline)
	sawFrame := false
	for {
		gap := deadline
		if inAll {
			gap = time.Until(hard)
		}
		rctx, cancel := context.WithTimeout(ctx, gap)
		typ, data, err := c.Read(rctx)
		timedOut := rctx.Err() != nil
		cancel()
		if err != nil {
			c.CloseNow()
			if ctx.Err() != nil {
				return nil, &openError{err: newError("engine_unavailable", "connect cancelled", true), taken: -1}
			}
			if timedOut {
				if sawFrame {
					return nil, &openError{err: newError("engine_unavailable", fmt.Sprintf("engine did not become ready within %s", deadline), true), taken: -1}
				}
				return nil, &openError{err: capacityExceeded(fmt.Sprintf("no response from stream host within %s (fleet may be saturated)", deadline)), taken: -1}
			}
			oe := &openError{err: newError("engine_unavailable", "connection closed before ready", true), taken: -1}
			var ce websocket.CloseError
			if errors.As(err, &ce) && int(ce.Code) == restartClose {
				oe.restart = true
				oe.taken = takenFrom(ce.Reason)
			} else if !errors.As(err, &ce) {
				oe.unanswered = true
			}
			oe.err.cause = err
			return nil, oe
		}
		if typ != websocket.MessageText {
			continue
		}
		sawFrame = true
		f, perr := models.ParseServerFrame(data)
		if perr != nil || f == nil {
			continue
		}
		handFrame(onFrame, f, nil)
		switch v := f.(type) {
		case *models.SessionReady:
			w := &wsConn{c: c, ready: append([]byte(nil), data...)}
			return w, nil
		case *models.ErrorFrame:
			c.CloseNow()
			return nil, &openError{err: newError(string(v.Code), v.Message, v.Retryable), taken: -1}
		}
	}
}

func handFrame(onFrame func(models.ServerFrame), f models.ServerFrame, in *Session) {
	if onFrame == nil {
		return
	}
	if in != nil {
		in.inCallback.Add(1)
		defer in.inCallback.Add(-1)
	}
	defer func() { _ = recover() }()
	onFrame(f)
}

func (s *Session) lose(n int64) {
	if s.onAudioLost == nil || n <= 0 {
		return
	}
	s.inCallback.Add(1)
	defer s.inCallback.Add(-1)
	defer func() { _ = recover() }()
	s.onAudioLost(n)
}

func (s *Session) pcm(chunk []byte) int64 {
	if s.opus {
		return OpusPacketBytes
	}
	return int64(len(chunk))
}

func (s *Session) waiting() bool { return s.from >= 0 || s.dead }

func (s *Session) waitingBytes() int64 {
	if s.file != nil {
		return 0
	}
	at := s.handed
	if s.from >= 0 {
		at = s.from
	}
	if n := s.sent - at; n > 0 {
		return n
	}
	return 0
}

func (s *Session) run(c *wsConn) {
	defer s.wg.Done()
	for {
		err := s.readLoop(c)
		if s.over() || s.ctx.Err() != nil {
			c.c.CloseNow()
			return
		}
		next := s.carryOn(c, err)
		c.c.CloseNow()
		if next == nil {
			return
		}
		c = next
	}
}

func (s *Session) readLoop(c *wsConn) error {
	c.heard.Store(s.since())
	stop := make(chan struct{})
	var wwg sync.WaitGroup
	if s.heartbeat {
		if every := heartbeatOf(c.ready); every > 0 {
			wwg.Add(1)
			go s.watch(c, every, stop, &wwg)
		}
	}
	defer func() {
		close(stop)
		wwg.Wait()
	}()
	for {
		typ, data, err := c.c.Read(s.ctx)
		if err != nil {
			return err
		}
		c.heard.Store(s.since())
		if typ != websocket.MessageText {
			continue
		}
		if s.take(data) {
			return nil
		}
	}
}

func (s *Session) watch(c *wsConn, every time.Duration, stop <-chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()
	dead := every * heartbeatsMissed
	tick := minDur(watchEveryMost, maxDur(10*time.Millisecond, dead/12))
	late := minDur(watchLate, every/2)
	t := time.NewTicker(tick)
	defer t.Stop()
	last := s.since()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		now := s.since()
		cameLate := time.Duration(now-last) > tick+late
		last = now
		if cameLate {
			c.heard.Store(now)
			continue
		}
		if time.Duration(now-c.heard.Load()) >= dead {
			c.silent.Store(true)
			c.c.CloseNow()
			return
		}
	}
}

func (s *Session) take(data []byte) bool {
	f, err := models.ParseServerFrame(data)
	if err != nil || f == nil {
		return false
	}
	handFrame(s.onFrame, f, s)
	switch v := f.(type) {
	case *models.TranscriptCommitted:
		if seq := v.Segment.Seq; seq >= 0 && seq > s.lastSeq.Load() {
			s.lastSeq.Store(seq)
		}
	case *models.SessionDone:
		s.st.Lock()
		if !s.done && s.err == nil {
			s.done = true
			s.doneReason = string(v.Reason)
			stats := v.Stats
			s.stats = &stats
		}
		s.st.Unlock()
		s.changed()
		return true
	case *models.ErrorFrame:
		s.mu.Lock()
		lost := int64(0)
		if s.waiting() {
			lost = s.waitingBytes()
		}
		s.mu.Unlock()
		s.st.Lock()
		failed := s.err == nil && !s.closed && !s.done
		if failed {
			s.err = newError(string(v.Code), v.Message, v.Retryable)
		}
		s.st.Unlock()
		if failed {
			s.lose(lost)
		}
		s.changed()
		return true
	}
	if strings.HasPrefix(f.FrameType(), "transcript.") {
		s.st.Lock()
		s.inbox = append(s.inbox, inboxItem{frame: f})
		s.st.Unlock()
		s.changed()
	}
	return false
}

func (s *Session) carryOn(c *wsConn, readErr error) *wsConn {
	code := -1
	reason := ""
	var ce websocket.CloseError
	if errors.As(readErr, &ce) {
		code, reason = int(ce.Code), ce.Reason
	}
	var next *wsConn
	var err error
	if code == restartClose {
		s.mu.Lock()
		lost, herr := s.hold(takenFrom(reason), false)
		s.mu.Unlock()
		s.lose(lost)
		if herr != nil {
			s.failWith(herr)
			return nil
		}
		next, err = s.reconnectRestart()
	} else {
		s.mu.Lock()
		young := time.Since(s.openedAt) < steadyFor
		dropped := code == -1
		recoverable := dropped && (!young || s.earlyRecoveries < earlyRecoveries)
		var herr error
		var lost int64
		if recoverable {
			if young {
				s.earlyRecoveries++
			}
			lost, herr = s.hold(-1, !s.wholeFile || c.silent.Load())
		}
		s.mu.Unlock()
		s.lose(lost)
		switch {
		case herr != nil:
			err = herr
		case recoverable:
			next, err = s.recover()
		case code > 0:
			err = engineLost(code)
		default:
			err = engineLost(0)
		}
	}
	if err != nil {
		s.failWith(err)
		return nil
	}
	if next == nil {
		return nil
	}
	s.mu.Lock()
	s.flush(next)
	f := s.file
	repump := f != nil && !f.pumping && (f.end < 0 || s.sent < f.end)
	if repump {
		f.pumping = true
	}
	s.mu.Unlock()
	if repump && !s.over() {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			_ = s.pumpFile(s.ctx, true)
		}()
	} else if repump {
		s.mu.Lock()
		f.pumping = false
		s.mu.Unlock()
	}
	return next
}

func (s *Session) failWith(err error) {
	s.mu.Lock()
	lost := s.waitingBytes()
	s.letGo()
	s.mu.Unlock()
	s.st.Lock()
	failed := s.err == nil && !s.closed && !s.done
	if failed {
		s.err = err
	}
	s.st.Unlock()
	if failed {
		s.lose(lost)
	}
	s.changed()
	if c := s.current.Load(); c != nil {
		c.c.CloseNow()
	}
}

func (s *Session) letGo() {
	s.kept = -1
	s.from = -1
	s.ring = nil
	s.ringStart = s.sent
	s.texts = nil
	s.textsDone = 0
}

func (s *Session) sleep(d time.Duration) bool {
	if d < 0 {
		d = 0
	}
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		ch := s.signal()
		if s.over() {
			return false
		}
		select {
		case <-s.ctx.Done():
			return false
		case <-t.C:
			return !s.over()
		case <-ch:
		}
	}
}

func (s *Session) url() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := withResend(s.streamURL, float64(s.ringBytes)*1000/float64(s.bps))
	if s.refile {
		u = withInt(u, "refile", 1)
	}
	if s.heartbeat {
		u = withInt(u, "heartbeat", 1)
	}
	if s.kept >= 0 && s.resume < 0 {
		u = withInt(u, "kept_from", s.kept-s.base)
	}
	if s.resume >= 0 {
		u = withInt(u, "resume_from", s.resume)
	}
	if seq := s.lastSeq.Load(); seq >= 0 && !s.wholeFile {
		u = withInt(u, "last_seq", seq)
	}
	return u
}

func (s *Session) openAgain(within time.Duration) (*wsConn, *openError) {
	deadline := s.readyDeadline
	if within >= 0 {
		deadline = minDur(s.readyDeadline, maxDur(lastTry, within))
	}
	c, oe := openReady(s.ctx, s.url(), s.header, deadline, s.onFrame, true)
	if oe != nil {
		if s.over() || s.ctx.Err() != nil {
			return nil, nil
		}
		return nil, oe
	}
	if s.over() {
		c.c.CloseNow()
		return nil, nil
	}
	return c, nil
}

func (s *Session) reconnectRestart() (*wsConn, error) {
	s.mu.Lock()
	if time.Since(s.openedAt) >= steadyFor {
		s.reconnects = 0
	}
	s.mu.Unlock()
	again := 0
	wait := time.Duration(-1)
	var until time.Time
	last := false
	for !s.over() {
		if wait < 0 {
			s.mu.Lock()
			r := s.reconnects
			if r >= restartTries {
				s.mu.Unlock()
				break
			}
			s.reconnects++
			s.mu.Unlock()
			wait = jittered(time.Duration(1<<r) * time.Second)
		}
		if !s.sleep(wait) {
			return nil, nil
		}
		wait = -1
		within := time.Duration(-1)
		if !until.IsZero() {
			within = time.Until(until)
		}
		c, oe := s.openAgain(within)
		if oe == nil {
			return c, nil
		}
		if !oe.err.Retryable {
			return nil, oe.err
		}
		if last || (!until.IsZero() && !time.Now().Before(until)) {
			break
		}
		if !oe.answered {
			continue
		}
		asked := oe.retryAfter
		if asked <= 0 && again >= len(lostWaits) {
			break
		}
		if until.IsZero() {
			until = time.Now().Add(refusedTotal)
		}
		left := time.Until(until)
		if left <= 0 {
			break
		}
		if asked <= 0 {
			wait = jittered(lostWaits[again])
			again++
		} else {
			wait = time.Duration(float64(asked) * uniform(1, 1+jitter))
		}
		last = wait >= left
		wait = minDur(left, wait)
	}
	if s.over() {
		return nil, nil
	}
	return nil, engineLost(restartClose)
}

func (s *Session) recover() (*wsConn, error) {
	until := time.Now().Add(lostTotal)
	unanswered := 0
	after := time.Duration(-1)
	for _, step := range lostWaits {
		wait := step
		if after >= 0 {
			wait = after
		}
		after = -1
		left := time.Until(until)
		if left <= 0 {
			break
		}
		if !s.sleep(minDur(left, jittered(wait))) {
			return nil, nil
		}
		c, oe := s.openAgain(time.Until(until))
		if oe == nil {
			return c, nil
		}
		if !oe.err.Retryable {
			break
		}
		if oe.answered {
			continue
		}
		if !oe.unanswered || unanswered >= len(lostUnansweredWaits) {
			break
		}
		after = lostUnansweredWaits[unanswered]
		unanswered++
	}
	if s.over() {
		return nil, nil
	}
	return nil, engineLost(0)
}

func (s *Session) unclaim() {
	for s.textsDone > 0 && !s.texts[s.textsDone-1].sent {
		s.textsDone--
	}
}

func (s *Session) rewindTexts(at int64) {
	for s.textsDone > 0 && s.texts[s.textsDone-1].at >= at {
		s.textsDone--
	}
	for _, e := range s.texts[s.textsDone:] {
		e.sent = false
	}
}

func framesGoneErr() *APIError {
	return newError("engine_lost", fmt.Sprintf("The server restarted while the file was being sent and asked for it again from a byte before control frames that are no longer kept (the newest %d are); send the file again in a new realtime session.", fileFrames), true)
}

func notReadable(start int64) *APIError {
	return newError("engine_lost", fmt.Sprintf("The server restarted while the file was being sent and asked for it again from byte %d, but this source can be read only once (a pipe, a device); send the file again in a new realtime session.", start), true)
}

func fileChanged() *APIError {
	return newError("engine_lost", "The server restarted while the file was being sent, and the file has changed since it was first read; send it again in a new realtime session.", true)
}

func notReadAgain(cause error) *APIError {
	e := newError("engine_lost", fmt.Sprintf("The server restarted while the file was being sent, and the file could not be read again: %v", cause), true)
	e.cause = cause
	return e
}

func (s *Session) hold(taken int64, silent bool) (int64, error) {
	valid := taken >= 0 && s.base+taken <= s.started
	whole := !valid && s.wholeFile && s.file != nil
	start := s.handed
	if valid {
		start = s.base + taken
	} else if whole {
		start = s.file.origin
	}
	if (valid || whole) && s.file != nil && s.file.reread && start <= s.framesGone {
		return 0, framesGoneErr()
	}
	s.unclaim()
	if valid || whole {
		for s.textsDone > 0 && s.texts[s.textsDone-1].at >= start {
			s.textsDone--
		}
	}
	for _, e := range s.texts[s.textsDone:] {
		e.sent = false
	}
	lost := int64(0)
	if s.file != nil {
		s.sent = start
		s.ring = nil
		s.ringStart = start
	} else if start < s.ringStart {
		lost = s.ringStart - start
		start = s.ringStart
	}
	if s.opus && s.file == nil {
		start = s.ringStart + (start-s.ringStart)/OpusPacketBytes*OpusPacketBytes
		if valid {
			start = max(s.ringStart, start-OpusPacketBytes)
		}
	}
	s.resume = -1
	if valid {
		s.resume = start - s.base
	}
	s.taken = valid || whole
	s.from = start
	s.dead = false
	s.kept = -1
	if silent && !valid && s.file == nil && s.ringBytes > 0 {
		k := s.base
		if s.ringStart > k {
			k = s.ringStart
		}
		if start < k {
			k = start
		}
		s.kept = k
	}
	s.trim()
	s.changed()
	return lost, nil
}

func (s *Session) trim() {
	floor := s.from
	if floor < 0 {
		floor = s.sent - s.ringBytes
		if s.handed < floor {
			floor = s.handed
		}
	}
	if s.kept >= 0 && s.kept < floor {
		floor = s.kept
	}
	drop := 0
	for drop < len(s.ring) && s.ringStart+s.pcm(s.ring[drop]) <= floor {
		s.ringStart += s.pcm(s.ring[drop])
		drop++
	}
	if drop > 0 {
		s.ring = append([][]byte(nil), s.ring[drop:]...)
	}
	done := s.textsDone
	f := s.file
	drop = 0
	for drop < done && s.texts[drop].sent {
		e := s.texts[drop]
		if f != nil && !f.reread {
		} else if f != nil {
			if e.at >= s.base && done-drop <= fileFrames {
				break
			}
			if e.at >= s.base && e.at > s.framesGone {
				s.framesGone = e.at
			}
		} else if done-drop <= keptFrames || (e.at >= s.ringStart && done-drop <= liveFrames) {
			break
		}
		drop++
	}
	if drop > 0 {
		s.texts = append([]*textEntry(nil), s.texts[drop:]...)
		s.textsDone -= drop
	}
}

func (s *Session) write(c *wsConn, typ websocket.MessageType, data []byte) bool {
	if err := c.c.Write(s.ctx, typ, data); err != nil {
		s.dead = true
		c.c.CloseNow()
		return false
	}
	return true
}

func (s *Session) flush(next *wsConn) {
	if s.wholeFile && s.resume < 0 {
		s.st.Lock()
		s.inbox = append(s.inbox, inboxItem{rerun: true})
		s.st.Unlock()
	}
	s.conn = next
	s.current.Store(next)
	s.openedAt = time.Now()
	start := s.handed
	if s.from >= 0 {
		start = s.from
	}
	kept := s.kept
	s.kept = -1
	again := int64(-1)
	if kept >= 0 && s.resume < 0 {
		again = resumeFromOf(next.ready)
	}
	if kept >= 0 && again >= 0 {
		at := s.base + again
		if kept > at {
			at = kept
		}
		if at < start {
			s.rewindTexts(at)
			start = at
		}
	}
	s.from = start
	s.trim()
	s.base = start
	s.handed = start
	s.started = start
	s.resume = -1
	s.dead = false
	i, off := 0, s.ringStart
	for {
		pos := s.from
		for s.textsDone < len(s.texts) && s.texts[s.textsDone].at <= pos {
			e := s.texts[s.textsDone]
			if !s.write(next, websocket.MessageText, e.text) {
				s.changed()
				return
			}
			e.sent = true
			s.textsDone++
		}
		for i < len(s.ring) && off+s.pcm(s.ring[i]) <= pos {
			off += s.pcm(s.ring[i])
			i++
		}
		if i >= len(s.ring) {
			break
		}
		chunk := s.ring[i]
		end := off + s.pcm(chunk)
		s.started = end
		data := chunk
		if pos > off && !s.opus {
			data = chunk[pos-off:]
		}
		if !s.write(next, websocket.MessageBinary, data) {
			s.changed()
			return
		}
		s.from = end
		s.handed = end
	}
	s.from = -1
	s.trim()
	s.changed()
}

func (s *Session) SendAudio(p []byte) error {
	if s.opus && len(p) == 0 {
		return nil
	}
	data := append([]byte(nil), p...)
	n := s.pcm(data)
	s.st.Lock()
	closed, done, failed := s.closed, s.done, s.err
	s.st.Unlock()
	if closed {
		return ErrSessionClosed
	}
	if done {
		return nil
	}
	if failed != nil {
		s.lose(n)
		return failed
	}
	s.mu.Lock()
	waiting := s.waiting()
	if waiting {
		since := s.handed
		if s.from >= 0 {
			since = s.from
		}
		limit := s.ringBytes
		if limit < maxPendingBytes {
			limit = maxPendingBytes
		}
		if s.sent-since+n > limit {
			s.mu.Unlock()
			s.lose(n)
			return nil
		}
	}
	if n > 0 {
		s.ring = append(s.ring, data)
		s.sent += n
	}
	end := s.sent
	if !waiting {
		if end > s.started {
			s.started = end
		}
		if s.write(s.conn, websocket.MessageBinary, data) && end > s.handed {
			s.handed = end
		}
	}
	s.trim()
	s.mu.Unlock()
	return nil
}

func (s *Session) Write(p []byte) (int, error) {
	if err := s.SendAudio(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *Session) sendText(text []byte) error {
	if s.isClosed() {
		return ErrSessionClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.sent
	i := s.textsDone
	for i < len(s.texts) && s.texts[i].at <= at {
		i++
	}
	e := &textEntry{at: at, text: text}
	s.texts = append(s.texts, nil)
	copy(s.texts[i+1:], s.texts[i:])
	s.texts[i] = e
	s.drain()
	s.trim()
	return nil
}

func (s *Session) drain() {
	for !s.waiting() && s.textsDone < len(s.texts) && s.texts[s.textsDone].at <= s.sent {
		e := s.texts[s.textsDone]
		if !s.write(s.conn, websocket.MessageText, e.text) {
			return
		}
		e.sent = true
		s.textsDone++
	}
}

func (s *Session) EOF() error { return s.sendText([]byte(`{"type":"eof"}`)) }

func (s *Session) Cancel() error { return s.sendText([]byte(`{"type":"cancel"}`)) }

type UpdateParams struct {
	LatencyMode    string
	SpokenLanguage *string
	SpeakerLabels  string
	Translate      []string
}

func (s *Session) Update(p UpdateParams) error {
	frame := map[string]any{"type": "session.update"}
	if p.LatencyMode != "" {
		frame["latencyMode"] = p.LatencyMode
	}
	if p.SpokenLanguage != nil {
		frame["spokenLanguage"] = *p.SpokenLanguage
	}
	if p.SpeakerLabels != "" {
		frame["speakerLabels"] = p.SpeakerLabels
	}
	if p.Translate != nil {
		frame["translate"] = p.Translate
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return s.sendText(b)
}

func (s *Session) Recv(ctx context.Context) (models.ServerFrame, error) {
	for {
		ch := s.signal()
		s.st.Lock()
		if len(s.inbox) > 0 {
			item := s.inbox[0]
			s.inbox[0] = inboxItem{}
			s.inbox = s.inbox[1:]
			if item.rerun {
				s.reruns++
				s.st.Unlock()
				continue
			}
			s.st.Unlock()
			return item.frame, nil
		}
		if s.err != nil {
			err := s.err
			s.st.Unlock()
			return nil, err
		}
		if s.done || s.closed {
			s.st.Unlock()
			return nil, io.EOF
		}
		s.st.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *Session) Close() error {
	s.st.Lock()
	if s.closed {
		s.st.Unlock()
		if s.inCallback.Load() == 0 {
			s.wg.Wait()
		}
		return nil
	}
	ended := s.err != nil || s.done
	s.closed = true
	s.st.Unlock()
	s.changed()
	if s.stopAfter != nil {
		s.stopAfter()
	}
	c := s.current.Load()
	if ended {
		c.c.CloseNow()
	} else if err := c.c.Close(websocket.StatusNormalClosure, ""); err != nil {
		c.c.CloseNow()
	}
	s.cancel()
	if s.inCallback.Load() == 0 {
		s.wg.Wait()
	}
	return nil
}

func (s *Session) turn(ctx context.Context) bool {
	for {
		ch := s.signal()
		if s.over() || ctx.Err() != nil {
			return false
		}
		s.mu.Lock()
		w := s.waiting()
		s.mu.Unlock()
		if !w {
			return true
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return false
		case <-s.ctx.Done():
			return false
		}
	}
}

func (s *Session) SendFile(ctx context.Context, src io.Reader) error {
	s.mu.Lock()
	run := newFileRun(src, defaultFileChunk, s.sent)
	if !run.reread && s.ringBytes > 0 {
		s.mu.Unlock()
		return s.sendOnce(ctx, src)
	}
	s.file = run
	s.ring = nil
	s.ringStart = s.sent
	run.pumping = true
	s.mu.Unlock()
	return s.pumpFile(ctx, false)
}

func (s *Session) sendOnce(ctx context.Context, src io.Reader) error {
	buf := make([]byte, defaultFileChunk)
	for s.turn(ctx) {
		n, err := src.Read(buf)
		if n > 0 {
			if !s.turn(ctx) {
				return ctx.Err()
			}
			_ = s.SendAudio(buf[:n])
		}
		if err == io.EOF {
			return s.EOF()
		}
		if err != nil {
			s.Close()
			return err
		}
	}
	return ctx.Err()
}

func (s *Session) pumpFile(ctx context.Context, again bool) error {
	s.mu.Lock()
	f := s.file
	first := !f.opened
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		f.pumping = false
		s.mu.Unlock()
	}()
	pos := int64(-1)
	var carry []byte
	buf := make([]byte, f.chunk)
	for {
		if !s.turn(ctx) {
			return ctx.Err()
		}
		s.mu.Lock()
		if s.sent != pos {
			first = !f.opened
			pos = s.sent
			carry = nil
			var ferr error
			if pos < f.origin || (f.opened && !f.reread) {
				ferr = notReadable(pos - f.origin)
			} else if f.opened {
				switch st := stampOf(f.src); {
				case st == "":
					ferr = notReadAgain(errors.New("it is no longer there"))
				case st != f.stamp:
					ferr = fileChanged()
				}
			}
			f.opened = true
			s.mu.Unlock()
			if ferr != nil {
				s.failWith(ferr)
				return nil
			}
			continue
		}
		size := f.chunk
		if s.textsDone < len(s.texts) && s.texts[s.textsDone].at > pos {
			if d := s.texts[s.textsDone].at - pos; d < int64(size) {
				size = int(d)
			}
		}
		s.mu.Unlock()
		var chunk []byte
		var rerr error
		if len(carry) > 0 {
			if size > len(carry) {
				size = len(carry)
			}
			chunk, carry = carry[:size], carry[size:]
		} else if f.at != nil {
			n, err := f.at.ReadAt(buf[:size], f.offset+pos-f.origin)
			chunk = append([]byte(nil), buf[:n]...)
			if err != nil && err != io.EOF {
				rerr = err
			}
		} else {
			n, err := io.ReadFull(f.src, buf[:size])
			chunk = append([]byte(nil), buf[:n]...)
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				rerr = err
			}
		}
		if rerr != nil {
			if first && !again {
				s.Close()
				return rerr
			}
			s.failWith(notReadAgain(rerr))
			return nil
		}
		s.mu.Lock()
		if s.sent != pos || s.waiting() {
			if s.sent == pos {
				carry = append(chunk, carry...)
			} else {
				carry = nil
			}
			s.mu.Unlock()
			continue
		}
		if len(chunk) == 0 {
			f.end = pos
			if f.eofQueue {
				s.drain()
				s.mu.Unlock()
			} else {
				f.eofQueue = true
				s.mu.Unlock()
				_ = s.EOF()
			}
			return nil
		}
		s.drain()
		if s.sent != pos || s.waiting() {
			if s.sent == pos {
				carry = append(chunk, carry...)
			} else {
				carry = nil
			}
			s.mu.Unlock()
			continue
		}
		end := pos + int64(len(chunk))
		s.sent = end
		s.ringStart = end
		if end > s.started {
			s.started = end
		}
		if s.write(s.conn, websocket.MessageBinary, chunk) {
			if end > s.handed {
				s.handed = end
			}
			pos = end
		} else {
			carry = append(chunk, carry...)
		}
		s.mu.Unlock()
	}
}
