package vocalstack

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/vocalstack/go-sdk/v2/models"
)

type RealtimeService struct{ group }

func (s *RealtimeService) CreateSession(ctx context.Context, options models.SessionOptions, opts ...CallOption) (*models.CreateSessionResponse, error) {
	return one[models.CreateSessionResponse](ctx, s.t, withJSON(post("/v1/realtime/sessions"), options).with(opts))
}

func (s *RealtimeService) Capabilities(ctx context.Context) (*models.Capabilities, error) {
	return one[models.Capabilities](ctx, s.t, get("/v1/realtime/capabilities"))
}

func (s *RealtimeService) Warm(ctx context.Context, clientKind models.ClientKind, canStart bool, spokenLanguage string) error {
	body := models.WarmRequest{ClientKind: clientKind, CanStart: canStart}
	if spokenLanguage != "" {
		body.SpokenLanguage = &spokenLanguage
	}
	return none(ctx, s.t, withJSON(post("/v1/realtime/warm"), body))
}

func (o ConnectOptions) params(t *transport) sessionParams {
	deadline := o.ReadyDeadline
	if deadline <= 0 {
		deadline = t.readyDeadline
	}
	return sessionParams{readyDeadline: deadline, onFrame: o.OnFrame, onAudioLost: o.OnAudioLost, refile: o.Refile, heartbeat: !o.NoHeartbeat, bps: pcmBytesPerSecond}
}

func (o ConnectOptions) ring(options *models.SessionOptions) int64 {
	if o.ResendBufferBytes != nil {
		if *o.ResendBufferBytes < 0 {
			return 0
		}
		return *o.ResendBufferBytes
	}
	buf := o.ResendBuffer
	if buf <= 0 {
		buf = defaultResendBuf
	}
	if options == nil {
		return resendBytes(models.SessionOptions{}, buf)
	}
	return resendBytes(*options, buf)
}

func (s *RealtimeService) Connect(ctx context.Context, options models.SessionOptions, o ConnectOptions) (*Session, error) {
	wantsOpus := options.Audio != nil && options.Audio.Encoding != nil && *options.Audio.Encoding == "opus"
	created, err := s.CreateSession(ctx, options)
	if err != nil {
		if !wantsOpus || ErrorCode(err) != "invalid_options" {
			return nil, err
		}
		options.Audio = nil
		wantsOpus = false
		if created, err = s.CreateSession(ctx, options); err != nil {
			return nil, err
		}
	}
	p := o.params(s.t)
	p.id = created.SessionID
	p.streamURL = created.StreamURL
	p.ringBytes = o.ring(&options)
	p.bps = bytesPerSecond(options)
	p.inputKind = inputKind(options)
	p.opus = wantsOpus
	return connectSession(ctx, nil, p)
}

func (s *RealtimeService) ConnectURL(ctx context.Context, sessionID, streamURL string, inputKind string, o ConnectOptions) (*Session, error) {
	p := o.params(s.t)
	p.id = sessionID
	p.streamURL = streamURL
	p.inputKind = inputKind
	opts := models.SessionOptions{}
	if inputKind != "" {
		k := models.InputKind(inputKind)
		opts.Input = &models.InputOptions{Kind: &k}
	}
	p.ringBytes = o.ring(&opts)
	return connectSession(ctx, nil, p)
}

type TranscribeOptions struct {
	ConnectOptions
	OnProgress func(*models.TranscriptProgress)
	OnCommit   func(models.CommittedSegment)
}

type RealtimeTranscript struct {
	Segments   []models.CommittedSegment
	DoneReason string
	Stats      *models.SessionStats
}

func (t *RealtimeTranscript) Text() string {
	parts := make([]string, len(t.Segments))
	for i, s := range t.Segments {
		parts[i] = s.Text
	}
	return strings.Join(parts, " ")
}

func (t *RealtimeTranscript) apply(seg models.CommittedSegment) {
	for i := range t.Segments {
		if t.Segments[i].Seq == seg.Seq {
			t.Segments[i] = seg
			return
		}
	}
	t.Segments = append(t.Segments, seg)
}

func fileInput(options models.SessionOptions, kind models.InputKind, url string) models.SessionOptions {
	in := models.InputOptions{}
	if options.Input != nil {
		in = *options.Input
	}
	in.Kind = &kind
	if url != "" {
		in.URL = &url
	}
	options.Input = &in
	return options
}

func (s *RealtimeService) TranscribeFile(ctx context.Context, src io.Reader, options models.SessionOptions, o TranscribeOptions) (*RealtimeTranscript, error) {
	co := o.ConnectOptions
	co.Refile = rereadable(src)
	session, err := s.Connect(ctx, fileInput(options, "file", ""), co)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	if err := session.SendFile(ctx, src); err != nil {
		return nil, err
	}
	return Collect(ctx, session, o.OnProgress, o.OnCommit)
}

func (s *RealtimeService) TranscribeURL(ctx context.Context, url string, options models.SessionOptions, o TranscribeOptions) (*RealtimeTranscript, error) {
	co := o.ConnectOptions
	co.Refile = true
	session, err := s.Connect(ctx, fileInput(options, "url", url), co)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	return Collect(ctx, session, o.OnProgress, o.OnCommit)
}

func Collect(ctx context.Context, session *Session, onProgress func(*models.TranscriptProgress), onCommit func(models.CommittedSegment)) (*RealtimeTranscript, error) {
	out := &RealtimeTranscript{Segments: []models.CommittedSegment{}}
	run := session.Reruns()
	for {
		f, err := session.Recv(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, err
		}
		if r := session.Reruns(); r != run {
			run = r
			out.Segments = out.Segments[:0]
		}
		switch v := f.(type) {
		case *models.TranscriptCommitted:
			out.apply(v.Segment)
			if onCommit != nil {
				onCommit(v.Segment)
			}
		case *models.TranscriptProgress:
			if onProgress != nil {
				onProgress(v)
			}
		}
	}
	out.DoneReason = session.DoneReason()
	out.Stats = session.Stats()
	return out, nil
}

func PaceRealtime(ctx context.Context, session *Session, pcm []byte, chunk time.Duration, speed float64) error {
	if chunk <= 0 {
		chunk = 250 * time.Millisecond
	}
	if speed <= 0 {
		speed = 1
	}
	size := int(float64(pcmBytesPerSecond)*chunk.Seconds()) &^ 3
	if size < 4 {
		size = 4
	}
	start := time.Now()
	sent := 0.0
	for off := 0; off < len(pcm); off += size {
		end := off + size
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := session.SendAudio(pcm[off:end]); err != nil {
			return err
		}
		sent += float64(end-off) / pcmBytesPerSecond
		target := start.Add(time.Duration(sent / speed * float64(time.Second)))
		if err := sleepCtx(ctx, time.Until(target)); err != nil {
			return err
		}
	}
	return session.EOF()
}

type PublishOptions struct {
	ConnectOptions
	Opus bool
}

func (s *TranscriptionsService) Publish(ctx context.Context, grant *models.PublishGrant, o PublishOptions) (*Session, error) {
	if grant == nil || grant.StreamURL == nil || *grant.StreamURL == "" {
		return nil, newError("invalid_state", "this grant has no stream_url", false)
	}
	p := o.params(s.t)
	p.id = grant.Transcription.ID
	if grant.SessionID != nil && *grant.SessionID != "" {
		p.id = *grant.SessionID
	}
	p.streamURL = *grant.StreamURL
	p.ringBytes = o.ring(nil)
	p.opus = o.Opus && s.takesOpus(ctx)
	return connectSession(ctx, nil, p)
}

func (s *TranscriptionsService) takesOpus(ctx context.Context) bool {
	caps, err := one[models.Capabilities](ctx, s.t, get("/v1/realtime/capabilities"))
	if err != nil {
		return false
	}
	for _, c := range caps.Audio.Codecs {
		if c == "opus" {
			return true
		}
	}
	return false
}
