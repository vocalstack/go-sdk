package vocalstack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"strings"
	"time"

	"github.com/vocalstack/go-sdk/v2/models"
)

func allPages[T any](ctx context.Context, t *transport, key string, build func(cursor string) *request) ([]T, error) {
	var out []T
	cursor := ""
	for {
		var page map[string]json.RawMessage
		if err := t.json(ctx, build(cursor), &page); err != nil {
			return nil, err
		}
		if raw, ok := page[key]; ok && len(raw) > 0 && string(raw) != "null" {
			var items []T
			if err := json.Unmarshal(raw, &items); err != nil {
				return nil, &APIError{Code: "internal", Message: "the API answered with a list this SDK cannot read", cause: err}
			}
			out = append(out, items...)
		}
		next := ""
		if raw, ok := page["nextCursor"]; ok {
			_ = json.Unmarshal(raw, &next)
		}
		if next == "" {
			if out == nil {
				out = []T{}
			}
			return out, nil
		}
		cursor = next
	}
}

func one[T any](ctx context.Context, t *transport, r *request) (*T, error) {
	out := new(T)
	if err := t.json(ctx, r, out); err != nil {
		return nil, err
	}
	return out, nil
}

func none(ctx context.Context, t *transport, r *request) error {
	return t.json(ctx, r, nil)
}

type File struct {
	Name   string
	Reader io.Reader
	Type   string
}

type part struct {
	name     string
	fileName string
	ctype    string
	data     []byte
	file     *File
}

func multipartBody(parts []part) (bodyFunc, bool) {
	once := false
	var start []int64
	for _, p := range parts {
		if p.file == nil {
			start = append(start, -1)
			continue
		}
		if s, ok := p.file.Reader.(io.Seeker); ok {
			at, err := s.Seek(0, io.SeekCurrent)
			if err != nil {
				once = true
			}
			start = append(start, at)
		} else {
			once = true
			start = append(start, -1)
		}
	}
	used := false
	return func() (io.Reader, string, error) {
		if used {
			for i, p := range parts {
				if p.file == nil {
					continue
				}
				s, ok := p.file.Reader.(io.Seeker)
				if !ok || start[i] < 0 {
					return nil, "", fmt.Errorf("vocalstack: the file cannot be read again")
				}
				if _, err := s.Seek(start[i], io.SeekStart); err != nil {
					return nil, "", err
				}
			}
		}
		used = true
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		go func() {
			err := writeParts(mw, parts)
			if err == nil {
				err = mw.Close()
			}
			pw.CloseWithError(err)
		}()
		return pr, mw.FormDataContentType(), nil
	}, once
}

func writeParts(mw *multipart.Writer, parts []part) error {
	for _, p := range parts {
		h := textproto.MIMEHeader{}
		disp := fmt.Sprintf(`form-data; name="%s"`, quoteField(p.name))
		if p.file != nil {
			disp += fmt.Sprintf(`; filename="%s"`, quoteField(p.fileName))
		}
		h.Set("Content-Disposition", disp)
		if p.ctype != "" {
			h.Set("Content-Type", p.ctype)
		}
		w, err := mw.CreatePart(h)
		if err != nil {
			return err
		}
		if p.file != nil {
			if _, err := io.Copy(w, p.file.Reader); err != nil {
				return err
			}
		} else if _, err := w.Write(p.data); err != nil {
			return err
		}
	}
	return nil
}

func quoteField(s string) string {
	return strings.NewReplacer("\\", "\\\\", `"`, "\\\"", "\r", "", "\n", "").Replace(s)
}

func filePart(name string, f File, fallback string) part {
	fn := f.Name
	if fn == "" {
		if n, ok := f.Reader.(interface{ Name() string }); ok {
			fn = baseName(n.Name())
		}
	}
	if fn == "" {
		fn = fallback
	}
	ct := f.Type
	if ct == "" {
		ct = "application/octet-stream"
	}
	return part{name: name, fileName: fn, ctype: ct, file: &f}
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func jsonPart(name string, v any, ctype string) (part, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return part{}, err
	}
	return part{name: name, ctype: ctype, data: b}, nil
}

func lifecycleOr(l string) string {
	if l == "" {
		return "active"
	}
	return l
}

type parent struct {
	group
	base string
	key  string
}

func (p parent) path(id string, rest ...string) string {
	return p.base + "/" + esc(id) + strings.Join(rest, "")
}

func (p parent) archive(ctx context.Context, id string, out any) error {
	return p.t.json(ctx, post(p.path(id, "/archive")), out)
}

func (p parent) restore(ctx context.Context, id string, out any) error {
	return p.t.json(ctx, post(p.path(id, "/restore")), out)
}

func (p parent) Purge(ctx context.Context, id string) error {
	return none(ctx, p.t, post(p.path(id, "/purge")))
}

func (p parent) many(ctx context.Context, action string, ids []string) (*models.ManyResult, error) {
	if ids == nil {
		ids = []string{}
	}
	return one[models.ManyResult](ctx, p.t, withJSON(post(p.base+"/"+action), models.ManyIds{IDs: ids}))
}

func (p parent) ArchiveMany(ctx context.Context, ids []string) (*models.ManyResult, error) {
	return p.many(ctx, "archive", ids)
}

func (p parent) RestoreMany(ctx context.Context, ids []string) (*models.ManyResult, error) {
	return p.many(ctx, "restore", ids)
}

func (p parent) PurgeMany(ctx context.Context, ids []string) (*models.ManyResult, error) {
	return p.many(ctx, "purge", ids)
}

func (p parent) ListShareLinks(ctx context.Context, id string) ([]models.ShareLink, error) {
	return allPages[models.ShareLink](ctx, p.t, "links", func(c string) *request {
		r := get(p.path(id, "/share-links"))
		r.query.set("cursor", c)
		return r
	})
}

func (p parent) ListScripts(ctx context.Context, id string) ([]models.Script, error) {
	out, err := one[models.ScriptList](ctx, p.t, get(p.path(id, "/scripts")))
	if err != nil {
		return nil, err
	}
	if out.Scripts == nil {
		return []models.Script{}, nil
	}
	return out.Scripts, nil
}

func (p parent) CreateShareLink(ctx context.Context, id string, body models.CreateShareLink) (*models.ShareLink, error) {
	return one[models.ShareLink](ctx, p.t, withJSON(post(p.path(id, "/share-links")), body))
}

func (p parent) Events(ctx context.Context, id string, access Access) (*Socket, error) {
	var q query
	q.access(access)
	return openSocket(ctx, p.t, p.t.wsURL(p.path(id, "/events"), q), true)
}

type BroadcastsService struct {
	parent
}

func (s *BroadcastsService) List(ctx context.Context, lifecycle string) ([]models.Broadcast, error) {
	return allPages[models.Broadcast](ctx, s.t, s.key, func(c string) *request {
		r := get(s.base)
		r.query.set("lifecycle", lifecycleOr(lifecycle))
		r.query.set("cursor", c)
		return r
	})
}

func (s *BroadcastsService) Get(ctx context.Context, id string) (*models.Broadcast, error) {
	return one[models.Broadcast](ctx, s.t, get(s.path(id)))
}

func (s *BroadcastsService) Update(ctx context.Context, id string, body models.UpdateBroadcast) (*models.Broadcast, error) {
	return one[models.Broadcast](ctx, s.t, withJSON(&request{method: "PATCH", path: s.path(id)}, body))
}

func (s *BroadcastsService) Archive(ctx context.Context, id string) (*models.Broadcast, error) {
	out := new(models.Broadcast)
	return out, s.archive(ctx, id, out)
}

func (s *BroadcastsService) Restore(ctx context.Context, id string) (*models.Broadcast, error) {
	out := new(models.Broadcast)
	return out, s.restore(ctx, id, out)
}

func (s *BroadcastsService) Create(ctx context.Context, body models.CreateBroadcast, opts ...CallOption) (*models.Broadcast, error) {
	return one[models.Broadcast](ctx, s.t, withJSON(post(s.base), body).with(opts))
}

func (s *BroadcastsService) Record(ctx context.Context, id string, body models.StartLiveTranscription, opts ...CallOption) (*models.PublishGrant, error) {
	return one[models.PublishGrant](ctx, s.t, withJSON(post(s.path(id, "/record")), body).with(opts))
}

func (s *BroadcastsService) AddAudioSource(ctx context.Context, id string, body models.CreateAudioSource) (*models.Broadcast, error) {
	return one[models.Broadcast](ctx, s.t, withJSON(post(s.path(id, "/audio-sources")), body))
}

func (s *BroadcastsService) RemoveAudioSource(ctx context.Context, id, sourceID string) (*models.Broadcast, error) {
	return one[models.Broadcast](ctx, s.t, &request{method: "DELETE", path: s.path(id, "/audio-sources/", esc(sourceID))})
}

func (s *BroadcastsService) CheckAudioSource(ctx context.Context, id, sourceID string, fresh bool) (*models.AudioSourceCheck, error) {
	r := get(s.path(id, "/audio-sources/", esc(sourceID), "/check"))
	if fresh {
		r.query.set("fresh", "true")
	}
	return one[models.AudioSourceCheck](ctx, s.t, r)
}

type TranscriptionsService struct {
	parent
}

type TranscriptionFilters struct {
	Lifecycle     string
	Site          string
	Q             string
	Language      string
	Kind          string
	Origin        string
	Tag           string
	Broadcast     string
	CreatedAfter  time.Time
	CreatedBefore time.Time
	Shared        *bool
	Metadata      map[string]string
}

func (f TranscriptionFilters) apply(q *query, withOwn bool) {
	q.set("site", f.Site)
	q.set("language", f.Language)
	q.set("kind", f.Kind)
	q.set("origin", f.Origin)
	q.set("tag", f.Tag)
	if !f.CreatedAfter.IsZero() {
		q.set("createdAfter", f.CreatedAfter.Format(time.RFC3339Nano))
	}
	if !f.CreatedBefore.IsZero() {
		q.set("createdBefore", f.CreatedBefore.Format(time.RFC3339Nano))
	}
	q.setBool("shared", f.Shared)
	if withOwn {
		q.set("q", f.Q)
		q.set("broadcast", f.Broadcast)
		for _, k := range sortedKeys(f.Metadata) {
			q.set("metadata["+k+"]", f.Metadata[k])
		}
	}
}

type TranscriptionPageParams struct {
	TranscriptionFilters
	Cursor string
	Limit  int
}

func (s *TranscriptionsService) Get(ctx context.Context, id string, access Access) (*models.Transcription, error) {
	r := get(s.path(id))
	r.query.access(access)
	return one[models.Transcription](ctx, s.t, r)
}

func (s *TranscriptionsService) List(ctx context.Context, filters TranscriptionFilters) ([]models.Transcription, error) {
	return allPages[models.Transcription](ctx, s.t, s.key, func(c string) *request {
		r := get(s.base)
		r.query.set("lifecycle", lifecycleOr(filters.Lifecycle))
		r.query.set("cursor", c)
		filters.apply(&r.query, true)
		return r
	})
}

func (s *TranscriptionsService) ListPage(ctx context.Context, p TranscriptionPageParams) (*models.TranscriptionPage, error) {
	r := get(s.base)
	r.query.set("lifecycle", lifecycleOr(p.Lifecycle))
	r.query.set("cursor", p.Cursor)
	r.query.setInt0("limit", p.Limit)
	p.apply(&r.query, true)
	return one[models.TranscriptionPage](ctx, s.t, r)
}

func (s *TranscriptionsService) Update(ctx context.Context, id string, body models.UpdateTranscription) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, withJSON(&request{method: "PATCH", path: s.path(id)}, body))
}

func (s *TranscriptionsService) Archive(ctx context.Context, id string) (*models.Transcription, error) {
	out := new(models.Transcription)
	return out, s.archive(ctx, id, out)
}

func (s *TranscriptionsService) Restore(ctx context.Context, id string) (*models.Transcription, error) {
	out := new(models.Transcription)
	return out, s.restore(ctx, id, out)
}

func (s *TranscriptionsService) Create(ctx context.Context, body models.CreateTranscription, opts ...CallOption) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, withJSON(post(s.base), body).with(opts))
}

func (s *TranscriptionsService) CreateWithFile(ctx context.Context, file File, options models.CreateTranscription, opts ...CallOption) (*models.Transcription, error) {
	meta, err := jsonPart("options", options, "")
	if err != nil {
		return nil, err
	}
	body, once := multipartBody([]part{meta, filePart("file", file, "upload")})
	return one[models.Transcription](ctx, s.t, (&request{method: "POST", path: s.base, body: body, once: once}).with(opts))
}

func (s *TranscriptionsService) CreateFromURL(ctx context.Context, url string, body models.CreateTranscription, opts ...CallOption) (*models.Transcription, error) {
	body.URL = &url
	return s.Create(ctx, body, opts...)
}

func (s *TranscriptionsService) CreateLive(ctx context.Context, body models.CreateLiveTranscription, opts ...CallOption) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, withJSON(post(s.base+"/live"), body).with(opts))
}

func (s *TranscriptionsService) Lookup(ctx context.Context, url string) (*models.Transcription, error) {
	r := get(s.base + "/lookup")
	r.query.set("url", url)
	out, err := one[models.TranscriptionLookup](ctx, s.t, r)
	if err != nil {
		return nil, err
	}
	return out.Transcription, nil
}

func (s *TranscriptionsService) Probe(ctx context.Context, url, cursor string) (*models.LinkProbe, error) {
	r := get(s.base + "/probe")
	r.query.set("url", url)
	r.query.set("cursor", cursor)
	return one[models.LinkProbe](ctx, s.t, r)
}

func (s *TranscriptionsService) AttachBroadcast(ctx context.Context, id, broadcastID string) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, &request{method: "PUT", path: s.path(id, "/broadcasts/", esc(broadcastID))})
}

func (s *TranscriptionsService) DetachBroadcast(ctx context.Context, id, broadcastID string) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, &request{method: "DELETE", path: s.path(id, "/broadcasts/", esc(broadcastID))})
}

func (s *TranscriptionsService) NameAppearance(ctx context.Context, id string, appearance int64, name *string) error {
	r := withJSON(&request{method: "PUT", path: s.path(id, fmt.Sprintf("/appearances/%d", appearance))}, struct {
		Name *string `json:"name"`
	}{name})
	return none(ctx, s.t, r)
}

func (s *TranscriptionsService) Start(ctx context.Context, id string, body models.StartLiveTranscription, opts ...CallOption) (*models.PublishGrant, error) {
	return one[models.PublishGrant](ctx, s.t, withJSON(post(s.path(id, "/start")), body).with(opts))
}

func (s *TranscriptionsService) Pause(ctx context.Context, id string) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, post(s.path(id, "/pause")))
}

func (s *TranscriptionsService) Resume(ctx context.Context, id string) (*models.Transcription, error) {
	return one[models.Transcription](ctx, s.t, post(s.path(id, "/resume")))
}

func (s *TranscriptionsService) Stop(ctx context.Context, id, reason string) (*models.Transcription, error) {
	body := models.StopRequest{}
	if reason != "" {
		body.Reason = &reason
	}
	return one[models.Transcription](ctx, s.t, withJSON(post(s.path(id, "/stop")), body))
}

func (s *TranscriptionsService) PublishToken(ctx context.Context, id string, takeover bool) (*models.PublishGrant, error) {
	r := withJSON(post(s.path(id, "/publish-token")), struct {
		Takeover bool `json:"takeover"`
	}{takeover})
	return one[models.PublishGrant](ctx, s.t, r)
}

func (s *TranscriptionsService) Job(ctx context.Context, id string) (*models.TranscriptionJob, error) {
	return one[models.TranscriptionJob](ctx, s.t, get(s.path(id, "/job")))
}

func (s *TranscriptionsService) StartJob(ctx context.Context, id string, window models.StartJob) (*models.TranscriptionJob, error) {
	return one[models.TranscriptionJob](ctx, s.t, withJSON(post(s.path(id, "/job/start")), window))
}

func (s *TranscriptionsService) RetryJob(ctx context.Context, id string) (*models.TranscriptionJob, error) {
	return one[models.TranscriptionJob](ctx, s.t, post(s.path(id, "/job/retry")))
}

func (s *TranscriptionsService) JobPreview(ctx context.Context, id string) ([]byte, error) {
	return s.t.bytes(ctx, get(s.path(id, "/job/preview")))
}

type WaitOptions struct {
	Interval   time.Duration
	OnProgress func(*models.TranscriptionJob)
}

func jobSettled(state models.JobState) bool {
	switch state {
	case "done", "failed", "stopped", "cropping":
		return true
	}
	return false
}

func (s *TranscriptionsService) WaitForJob(ctx context.Context, id string, opts WaitOptions) (*models.TranscriptionJob, error) {
	every := opts.Interval
	if every <= 0 {
		every = 2 * time.Second
	}
	for {
		job, err := s.Job(ctx, id)
		if err != nil {
			return nil, err
		}
		if opts.OnProgress != nil {
			opts.OnProgress(job)
		}
		if jobSettled(job.State) {
			return job, nil
		}
		if err := sleepCtx(ctx, every); err != nil {
			return job, err
		}
	}
}

type TranscriptParams struct {
	Access
	After      *int64
	Lang       string
	AsListener bool
}

func (s *TranscriptionsService) Transcript(ctx context.Context, id string, p TranscriptParams) (*models.TranscriptSnapshot, error) {
	r := get(s.path(id, "/transcript"))
	r.query.access(p.Access)
	r.query.setInt("after", p.After)
	r.query.set("lang", p.Lang)
	if p.AsListener {
		r.query.set("role", "listener")
		r.anonymous = true
	}
	return one[models.TranscriptSnapshot](ctx, s.t, r)
}

func (s *TranscriptionsService) Translation(ctx context.Context, id, lang string, sentences []int64, access Access) (*models.Translation, error) {
	r := get(s.path(id, "/translation"))
	r.query.access(access)
	r.query.set("lang", lang)
	if len(sentences) > 0 {
		ids := make([]string, len(sentences))
		for i, n := range sentences {
			ids[i] = fmt.Sprint(n)
		}
		r.query.set("sentences", strings.Join(ids, ","))
	}
	return one[models.Translation](ctx, s.t, r)
}

func (s *TranscriptionsService) Summarize(ctx context.Context, id string, opts ...CallOption) (*models.SummaryStatus, error) {
	return one[models.SummaryStatus](ctx, s.t, post(s.path(id, "/summarize")).with(opts))
}

func (s *TranscriptionsService) Summary(ctx context.Context, id, lang string, access Access) (*models.SummaryStatus, error) {
	r := get(s.path(id, "/summary"))
	r.query.access(access)
	r.query.set("lang", lang)
	return one[models.SummaryStatus](ctx, s.t, r)
}

type ExportParams struct {
	Access
	Lang          string
	SpeakerLabels string
	Timestamps    string
	StartS        *float64
	EndS          *float64
	Summary       bool
}

func (s *TranscriptionsService) Export(ctx context.Context, id, format string, p ExportParams) ([]byte, error) {
	r := get(s.path(id, "/export"))
	r.query.set("format", format)
	r.query.set("lang", p.Lang)
	r.query.set("shareCode", p.ShareCode)
	r.query.set("listenerToken", p.ListenerToken)
	r.query.set("speakerLabels", p.SpeakerLabels)
	r.query.set("timestamps", p.Timestamps)
	r.query.setFloat("startS", p.StartS)
	r.query.setFloat("endS", p.EndS)
	if p.Summary {
		r.query.set("summary", "true")
	}
	return s.t.bytes(ctx, r)
}

type AudioParams struct {
	Access
	Kind   string
	Lang   string
	Format string
}

func (s *TranscriptionsService) Audio(ctx context.Context, id string, p AudioParams) (string, error) {
	r := get(s.path(id, "/audio"))
	r.query.access(p.Access)
	r.query.set("kind", p.Kind)
	r.query.set("lang", p.Lang)
	r.query.set("format", p.Format)
	resp, err := s.t.do(ctx, r)
	if err != nil {
		return "", err
	}
	loc := resp.header.Get("Location")
	if loc == "" {
		return "", &APIError{Code: "not_found", Message: "no signed URL in the redirect", StatusCode: resp.status, Header: resp.header}
	}
	return loc, nil
}

func (s *TranscriptionsService) AudioClip(ctx context.Context, id string, startS, endS float64, access Access) ([]byte, error) {
	r := get(s.path(id, "/audio/clip"))
	r.query.access(access)
	r.query.set("startS", formatFloat(startS))
	r.query.set("endS", formatFloat(endS))
	return s.t.bytes(ctx, r)
}

func (s *TranscriptionsService) MediaToken(ctx context.Context, id string) (*models.MediaToken, error) {
	return one[models.MediaToken](ctx, s.t, get(s.path(id, "/media-token")))
}

func (s *TranscriptionsService) Voice(ctx context.Context, id, lang string, access Access) ([]models.VoiceTrack, error) {
	r := get(s.path(id, "/voice"))
	r.query.access(access)
	r.query.set("lang", lang)
	var out []models.VoiceTrack
	if err := s.t.json(ctx, r, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []models.VoiceTrack{}
	}
	return out, nil
}

type RequestVoiceParams struct {
	Access
	Voices       *string
	Near         *int64
	Consent      *bool
	WhenFinished *bool
}

func (s *TranscriptionsService) RequestVoice(ctx context.Context, id string, langs []string, p RequestVoiceParams, opts ...CallOption) ([]models.VoiceTrack, error) {
	if langs == nil {
		langs = []string{}
	}
	body := models.RequestVoice{Langs: langs, Voices: p.Voices, Near: p.Near, Consent: p.Consent, WhenFinished: p.WhenFinished}
	r := withJSON(post(s.path(id, "/voice")), body).with(opts)
	r.query.access(p.Access)
	var out []models.VoiceTrack
	if err := s.t.json(ctx, r, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []models.VoiceTrack{}
	}
	return out, nil
}

type VoiceClipParams struct {
	Access
	Format string
	Voices string
	Voice  string
	Part   int
}

func (s *TranscriptionsService) VoiceClip(ctx context.Context, id string, sentence int64, lang string, p VoiceClipParams) ([]byte, error) {
	r := get(s.path(id, fmt.Sprintf("/voice/%d", sentence)))
	r.query.access(p.Access)
	r.query.set("lang", lang)
	r.query.set("voices", p.Voices)
	r.query.set("voice", p.Voice)
	r.query.set("format", p.Format)
	r.query.setInt0("part", p.Part)
	return s.t.bytes(ctx, r)
}

type PageParams struct {
	Cursor string
	Limit  int
}

func (p PageParams) apply(q *query) {
	q.set("cursor", p.Cursor)
	q.setInt0("limit", p.Limit)
}

func (s *TranscriptionsService) Corrections(ctx context.Context, id string) ([]models.Correction, error) {
	return allPages[models.Correction](ctx, s.t, "corrections", func(c string) *request {
		r := get(s.path(id, "/corrections"))
		r.query.set("cursor", c)
		return r
	})
}

func (s *TranscriptionsService) CorrectionsPage(ctx context.Context, id string, p PageParams) (*models.CorrectionPage, error) {
	r := get(s.path(id, "/corrections"))
	p.apply(&r.query)
	return one[models.CorrectionPage](ctx, s.t, r)
}

func (s *TranscriptionsService) ApplyCorrections(ctx context.Context, id string, batch models.CorrectionBatch) ([]models.Correction, error) {
	out, err := one[models.CorrectionList](ctx, s.t, withJSON(post(s.path(id, "/corrections")), batch))
	if err != nil {
		return nil, err
	}
	return nonNil(out.Corrections), nil
}

func (s *TranscriptionsService) Retranscribe(ctx context.Context, id string, seqs []int64, lang string) ([]models.Correction, error) {
	if seqs == nil {
		seqs = []int64{}
	}
	out, err := one[models.CorrectionList](ctx, s.t, withJSON(post(s.path(id, "/retranscribe")), models.RetranscribeLine{Seqs: seqs, Lang: lang}))
	if err != nil {
		return nil, err
	}
	return nonNil(out.Corrections), nil
}

type HistoryParams struct {
	Cursor string
	After  *int64
	Limit  int
}

func (s *TranscriptionsService) History(ctx context.Context, id string, p HistoryParams) ([]models.HistoryEvent, error) {
	return allPages[models.HistoryEvent](ctx, s.t, "events", func(c string) *request {
		r := get(s.path(id, "/history"))
		if c != "" {
			r.query.set("cursor", c)
		} else if p.Cursor != "" {
			r.query.set("cursor", p.Cursor)
		} else {
			r.query.setInt("after", p.After)
		}
		r.query.setInt0("limit", p.Limit)
		return r
	})
}

func (s *TranscriptionsService) HistoryPage(ctx context.Context, id string, p HistoryParams) (*models.TranscriptionHistory, error) {
	r := get(s.path(id, "/history"))
	r.query.set("cursor", p.Cursor)
	r.query.setInt("after", p.After)
	r.query.setInt0("limit", p.Limit)
	return one[models.TranscriptionHistory](ctx, s.t, r)
}

type SubscribeParams struct {
	Access
	Lang       string
	AsListener bool
	Audio      bool
	Background bool
	Since      *int64
	CatchUp    CatchUpLimits
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
