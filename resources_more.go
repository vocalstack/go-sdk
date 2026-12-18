package vocalstack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vocalstack/go-sdk/v2/models"
)

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

type CorrectionsService struct{ group }

func (s *CorrectionsService) Revert(ctx context.Context, correctionID string) (*models.Correction, error) {
	return one[models.Correction](ctx, s.t, post("/v1/corrections/"+esc(correctionID)+"/revert"))
}

type ShareLinksService struct{ group }

func (s *ShareLinksService) Open(ctx context.Context, code string) (*models.SharedTranscript, error) {
	r := get("/v1/shares/" + esc(code))
	r.anonymous = true
	return one[models.SharedTranscript](ctx, s.t, r)
}

func (s *ShareLinksService) Update(ctx context.Context, id string, body models.UpdateShareLink) (*models.ShareLink, error) {
	return one[models.ShareLink](ctx, s.t, withJSON(&request{method: "PATCH", path: "/v1/share-links/" + esc(id)}, body))
}

func (s *ShareLinksService) Revoke(ctx context.Context, id string) (*models.ShareLink, error) {
	return one[models.ShareLink](ctx, s.t, &request{method: "DELETE", path: "/v1/share-links/" + esc(id)})
}

type SupportService struct{ group }

func (s *SupportService) CreateTicket(ctx context.Context, body models.CreateSupportTicket) (*models.SupportTicket, error) {
	return one[models.SupportTicket](ctx, s.t, withJSON(post("/v1/support/tickets"), body))
}

func (s *SupportService) ListTickets(ctx context.Context) ([]models.SupportTicket, error) {
	return allPages[models.SupportTicket](ctx, s.t, "tickets", func(c string) *request {
		r := get("/v1/support/tickets")
		r.query.set("cursor", c)
		return r
	})
}

func (s *SupportService) GetTicket(ctx context.Context, id string) (*models.SupportThread, error) {
	return one[models.SupportThread](ctx, s.t, get("/v1/support/tickets/"+esc(id)))
}

func (s *SupportService) ReplyTicket(ctx context.Context, id, message string) (*models.SupportMessage, error) {
	return one[models.SupportMessage](ctx, s.t, withJSON(post("/v1/support/tickets/"+esc(id)+"/messages"), models.ReplySupportTicket{Message: message}))
}

func (s *SupportService) CloseTicket(ctx context.Context, id string) (*models.SupportTicket, error) {
	return one[models.SupportTicket](ctx, s.t, post("/v1/support/tickets/"+esc(id)+"/close"))
}

type TagsService struct{ group }

func (s *TagsService) List(ctx context.Context) ([]models.Tag, error) {
	return allPages[models.Tag](ctx, s.t, "tags", func(c string) *request {
		r := get("/v1/tags")
		r.query.set("cursor", c)
		return r
	})
}

func (s *TagsService) Create(ctx context.Context, body models.CreateTag) (*models.Tag, error) {
	return one[models.Tag](ctx, s.t, withJSON(post("/v1/tags"), body))
}

func (s *TagsService) Update(ctx context.Context, id string, body models.UpdateTag) (*models.Tag, error) {
	return one[models.Tag](ctx, s.t, withJSON(&request{method: "PATCH", path: "/v1/tags/" + esc(id)}, body))
}

func (s *TagsService) Delete(ctx context.Context, id string) error {
	return none(ctx, s.t, &request{method: "DELETE", path: "/v1/tags/" + esc(id)})
}

func (s *TagsService) TagTranscriptions(ctx context.Context, id string, add, remove []string) (*models.Tag, error) {
	body := struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}{nonNil(add), nonNil(remove)}
	return one[models.Tag](ctx, s.t, withJSON(post("/v1/tags/"+esc(id)+"/transcriptions"), body))
}

type NotionService struct{ group }

func (s *NotionService) Status(ctx context.Context) (*models.NotionStatus, error) {
	return one[models.NotionStatus](ctx, s.t, get("/v1/notion"))
}

func (s *NotionService) Destinations(ctx context.Context, q string) ([]models.NotionDestination, error) {
	r := get("/v1/notion/destinations")
	r.query.set("q", q)
	out, err := one[models.NotionDestinationList](ctx, s.t, r)
	if err != nil {
		return nil, err
	}
	return nonNil(out.Destinations), nil
}

func (s *NotionService) Send(ctx context.Context, transcriptionID string, target models.NotionTarget, options *models.NotionSendOptions) (*models.NotionSend, error) {
	body := models.NotionSendRequest{Target: target, Options: options}
	return one[models.NotionSend](ctx, s.t, withJSON(post("/v1/transcriptions/"+esc(transcriptionID)+"/notion"), body))
}

func (s *NotionService) SendStatus(ctx context.Context, transcriptionID string) (*models.NotionSendStatus, error) {
	return one[models.NotionSendStatus](ctx, s.t, get("/v1/transcriptions/"+esc(transcriptionID)+"/notion"))
}

type MetadataFieldsService struct{ group }

func (s *MetadataFieldsService) List(ctx context.Context) ([]models.MetadataField, error) {
	out, err := one[models.MetadataFieldList](ctx, s.t, get("/v1/metadata-fields"))
	if err != nil {
		return nil, err
	}
	return nonNil(out.Fields), nil
}

func (s *MetadataFieldsService) Create(ctx context.Context, body models.CreateMetadataField) (*models.MetadataField, error) {
	return one[models.MetadataField](ctx, s.t, withJSON(post("/v1/metadata-fields"), body))
}

func toObject(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	return out, json.Unmarshal(b, &out)
}

func (s *MetadataFieldsService) Update(ctx context.Context, id string, body models.UpdateMetadataField, reset ...string) (*models.MetadataField, error) {
	var payload any = body
	if len(reset) > 0 {
		obj, err := toObject(body)
		if err != nil {
			return nil, err
		}
		for _, k := range reset {
			obj[k] = nil
		}
		payload = obj
	}
	return one[models.MetadataField](ctx, s.t, withJSON(&request{method: "PATCH", path: "/v1/metadata-fields/" + esc(id)}, payload))
}

func (s *MetadataFieldsService) Delete(ctx context.Context, id string) error {
	return none(ctx, s.t, &request{method: "DELETE", path: "/v1/metadata-fields/" + esc(id)})
}

func (s *MetadataFieldsService) Values(ctx context.Context, id, q string, limit int) ([]models.MetadataValue, error) {
	r := get("/v1/metadata-fields/" + esc(id) + "/values")
	r.query.set("q", q)
	r.query.setInt0("limit", limit)
	out, err := one[models.MetadataValueList](ctx, s.t, r)
	if err != nil {
		return nil, err
	}
	return nonNil(out.Values), nil
}

func (s *MetadataFieldsService) Icons(ctx context.Context) ([]models.MetadataIcon, error) {
	out, err := one[models.MetadataIconList](ctx, s.t, get("/v1/metadata-icons"))
	if err != nil {
		return nil, err
	}
	return nonNil(out.Icons), nil
}

func (s *MetadataFieldsService) Types(ctx context.Context) ([]models.MetadataFieldTypeInfo, error) {
	out, err := one[models.MetadataFieldTypeList](ctx, s.t, get("/v1/metadata-field-types"))
	if err != nil {
		return nil, err
	}
	return nonNil(out.Types), nil
}

type UploadsService struct{ group }

func (s *UploadsService) Create(ctx context.Context, body models.CreateFileUpload) (*models.FileUpload, error) {
	return one[models.FileUpload](ctx, s.t, withJSON(post("/v1/uploads"), body))
}

func (s *UploadsService) Complete(ctx context.Context, id string, parts []models.FileUploadedPart) (*models.FileUpload, error) {
	return one[models.FileUpload](ctx, s.t, withJSON(post("/v1/uploads/"+esc(id)+"/complete"), models.CompleteFileUpload{Parts: nonNil(parts)}))
}

type UploadParams struct {
	Name        string
	Mime        string
	Concurrency int
	OnProgress  func(sent, total int64)
}

func (s *UploadsService) Send(ctx context.Context, file io.ReaderAt, size int64, p UploadParams) (*models.FileUpload, error) {
	name := p.Name
	if name == "" {
		if n, ok := file.(interface{ Name() string }); ok {
			name = baseName(n.Name())
		}
	}
	if name == "" {
		name = "upload"
	}
	body := models.CreateFileUpload{Name: name, Bytes: size}
	if p.Mime != "" {
		body.Mime = &p.Mime
	}
	up, err := s.Create(ctx, body)
	if err != nil {
		return nil, err
	}
	workers := p.Concurrency
	if workers < 1 {
		workers = 4
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var sent int64
	var firstErr error
	etags := map[int64]string{}
	jobs := make(chan models.FileUploadPart)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for part := range jobs {
				etag, err := s.putPart(ctx, file, up.PartBytes, part)
				mu.Lock()
				if err != nil {
					if firstErr == nil {
						firstErr = err
						cancel()
					}
				} else {
					etags[part.Number] = etag
					sent += part.Bytes
					if p.OnProgress != nil {
						p.OnProgress(sent, size)
					}
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, part := range up.Parts {
		select {
		case jobs <- part:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	numbers := make([]int64, 0, len(etags))
	for n := range etags {
		numbers = append(numbers, n)
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
	done := make([]models.FileUploadedPart, 0, len(numbers))
	for _, n := range numbers {
		done = append(done, models.FileUploadedPart{Number: n, Etag: etags[n]})
	}
	return s.Complete(ctx, up.ID, done)
}

func (s *UploadsService) putPart(ctx context.Context, file io.ReaderAt, partBytes int64, part models.FileUploadPart) (string, error) {
	for attempt := 0; ; attempt++ {
		section := io.NewSectionReader(file, (part.Number-1)*partBytes, part.Bytes)
		req, err := http.NewRequestWithContext(ctx, "PUT", part.URL, section)
		if err != nil {
			return "", err
		}
		req.ContentLength = part.Bytes
		resp, err := s.t.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if attempt == 2 {
				return "", &APIError{Code: "unavailable", Message: fmt.Sprintf("part %d could not reach storage", part.Number), Retryable: true, cause: err}
			}
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode < 300 {
			etag := resp.Header.Get("ETag")
			if etag == "" {
				return "", newError("unavailable", fmt.Sprintf("part %d was sent but storage gave no ETag", part.Number), false)
			}
			return etag, nil
		}
		if resp.StatusCode < 500 || attempt == 2 {
			return "", &APIError{Code: "invalid_state", Message: fmt.Sprintf("storage refused part %d (%d)", part.Number, resp.StatusCode), StatusCode: resp.StatusCode}
		}
	}
}

type VoicesService struct{ group }

type VoicesParams struct {
	Access
	Transcription string
	AsListener    bool
}

func (s *VoicesService) Available(ctx context.Context, lang string, p VoicesParams) (*models.VoiceCatalogue, error) {
	r := get("/v1/voices/available")
	r.query.access(p.Access)
	r.query.set("lang", lang)
	r.query.set("transcription", p.Transcription)
	r.anonymous = p.AsListener
	return one[models.VoiceCatalogue](ctx, s.t, r)
}

func (s *VoicesService) Preview(ctx context.Context, voice, lang, format string) ([]byte, error) {
	r := get("/v1/voices/preview")
	r.query.set("voice", voice)
	r.query.set("lang", lang)
	r.query.set("format", format)
	return s.t.bytes(ctx, r)
}

type SpeakersService struct{ group }

func (s *SpeakersService) List(ctx context.Context, lifecycle string) ([]models.Speaker, error) {
	return allPages[models.Speaker](ctx, s.t, "speakers", func(c string) *request {
		r := get("/v1/speakers")
		r.query.set("lifecycle", lifecycle)
		r.query.set("cursor", c)
		return r
	})
}

func (s *SpeakersService) Get(ctx context.Context, id string) (*models.Speaker, error) {
	return one[models.Speaker](ctx, s.t, get("/v1/speakers/"+esc(id)))
}

func (s *SpeakersService) Archive(ctx context.Context, id string) (*models.Speaker, error) {
	return one[models.Speaker](ctx, s.t, post("/v1/speakers/"+esc(id)+"/archive"))
}

func (s *SpeakersService) Restore(ctx context.Context, id string) (*models.Speaker, error) {
	return one[models.Speaker](ctx, s.t, post("/v1/speakers/"+esc(id)+"/restore"))
}

func (s *SpeakersService) many(ctx context.Context, action string, ids []string) (*models.ManyResult, error) {
	return one[models.ManyResult](ctx, s.t, withJSON(post("/v1/speakers/"+action), models.ManyIds{IDs: nonNil(ids)}))
}

func (s *SpeakersService) ArchiveMany(ctx context.Context, ids []string) (*models.ManyResult, error) {
	return s.many(ctx, "archive", ids)
}

func (s *SpeakersService) RestoreMany(ctx context.Context, ids []string) (*models.ManyResult, error) {
	return s.many(ctx, "restore", ids)
}

func (s *SpeakersService) DeleteMany(ctx context.Context, ids []string) (*models.ManyResult, error) {
	return s.many(ctx, "delete", ids)
}

func (s *SpeakersService) Create(ctx context.Context, meta models.CreateSpeaker, sample *File, opts ...CallOption) (*models.Speaker, error) {
	m, err := jsonPart("meta", meta, "application/json")
	if err != nil {
		return nil, err
	}
	parts := []part{m}
	if sample != nil {
		parts = append(parts, filePart("sample", *sample, "sample.webm"))
	}
	body, once := multipartBody(parts)
	return one[models.Speaker](ctx, s.t, (&request{method: "POST", path: "/v1/speakers", body: body, once: once}).with(opts))
}

func (s *SpeakersService) CreateFromAppearance(ctx context.Context, body models.CreateSpeakerFromAppearance, opts ...CallOption) (*models.Speaker, error) {
	return one[models.Speaker](ctx, s.t, withJSON(post("/v1/speakers/from-appearance"), body).with(opts))
}

func (s *SpeakersService) AppearanceSamples(ctx context.Context, transcriptionID string, appearance int64, spans []models.SampleSpan) (*models.AppearanceSamples, error) {
	r := get("/v1/speakers/from-appearance/samples")
	r.query.set("transcription", transcriptionID)
	r.query.set("appearance", fmt.Sprint(appearance))
	if len(spans) > 0 {
		picked := make([]string, len(spans))
		for i, sp := range spans {
			picked[i] = formatFloat(sp.Start) + "-" + formatFloat(sp.End)
		}
		r.query.set("spans", strings.Join(picked, ","))
	}
	return one[models.AppearanceSamples](ctx, s.t, r)
}

func (s *SpeakersService) SetConsent(ctx context.Context, id string, consent models.Consent, name string) (*models.Speaker, error) {
	body := models.SetConsent{Consent: consent}
	if name != "" {
		body.Name = &name
	}
	return one[models.Speaker](ctx, s.t, withJSON(post("/v1/speakers/"+esc(id)+"/consent"), body))
}

func (s *SpeakersService) Update(ctx context.Context, id string, body models.PatchSpeaker) (*models.Speaker, error) {
	return one[models.Speaker](ctx, s.t, withJSON(&request{method: "PATCH", path: "/v1/speakers/" + esc(id)}, body))
}

func (s *SpeakersService) Delete(ctx context.Context, id string) error {
	return none(ctx, s.t, &request{method: "DELETE", path: "/v1/speakers/" + esc(id)})
}

type VoicePreviewParams struct {
	Access
	Lang          string
	Format        string
	Transcription string
	AsListener    bool
}

func (s *SpeakersService) VoicePreview(ctx context.Context, id string, p VoicePreviewParams) ([]byte, error) {
	r := get("/v1/speakers/" + esc(id) + "/preview")
	r.query.access(p.Access)
	r.query.set("lang", p.Lang)
	r.query.set("format", p.Format)
	r.query.set("transcription", p.Transcription)
	r.anonymous = p.AsListener
	return s.t.bytes(ctx, r)
}

func (s *SpeakersService) Sample(ctx context.Context, id string) ([]byte, error) {
	return s.t.bytes(ctx, get("/v1/speakers/"+esc(id)+"/sample"))
}

func (s *SpeakersService) ListInvites(ctx context.Context) ([]models.SpeakerInvite, error) {
	out, err := one[models.SpeakerInviteList](ctx, s.t, get("/v1/speakers/invites"))
	if err != nil {
		return nil, err
	}
	return nonNil(out.Invites), nil
}

func (s *SpeakersService) Invite(ctx context.Context, body models.CreateSpeakerInvite) (*models.SpeakerInvite, error) {
	return one[models.SpeakerInvite](ctx, s.t, withJSON(post("/v1/speakers/invites"), body))
}

func (s *SpeakersService) CancelInvite(ctx context.Context, id string) error {
	return none(ctx, s.t, &request{method: "DELETE", path: "/v1/speakers/invites/" + esc(id)})
}

func (s *SpeakersService) RenewInvite(ctx context.Context, id string) (*models.SpeakerInvite, error) {
	return one[models.SpeakerInvite](ctx, s.t, post("/v1/speakers/invites/"+esc(id)+"/renew"))
}

type SpeakerInvitesService struct{ group }

func (s *SpeakerInvitesService) Get(ctx context.Context, token string) (*models.OpenSpeakerInvite, error) {
	r := get("/v1/speaker-invites/" + esc(token))
	r.anonymous = true
	return one[models.OpenSpeakerInvite](ctx, s.t, r)
}

func (s *SpeakerInvitesService) Submit(ctx context.Context, token string, sample File, consent bool, email string) (*models.SpeakerInviteSubmitted, error) {
	meta := models.SubmitSpeakerInvite{Consent: consent}
	if email != "" {
		meta.Email = &email
	}
	m, err := jsonPart("meta", meta, "application/json")
	if err != nil {
		return nil, err
	}
	body, once := multipartBody([]part{m, filePart("sample", sample, "sample.webm")})
	return one[models.SpeakerInviteSubmitted](ctx, s.t, &request{method: "POST", path: "/v1/speaker-invites/" + esc(token), body: body, once: once, anonymous: true})
}

func (s *SpeakerInvitesService) Withdrawal(ctx context.Context, token string) (*models.SpeakerConsentWithdrawal, error) {
	r := get("/v1/speaker-invites/withdraw/" + esc(token))
	r.anonymous = true
	return one[models.SpeakerConsentWithdrawal](ctx, s.t, r)
}

func (s *SpeakerInvitesService) Withdraw(ctx context.Context, token string) (*models.SpeakerConsentWithdrawal, error) {
	r := post("/v1/speaker-invites/withdraw/" + esc(token))
	r.anonymous = true
	return one[models.SpeakerConsentWithdrawal](ctx, s.t, r)
}

type SearchService struct{ group }

type SearchFilters struct {
	Site          string
	Language      string
	Kind          string
	Origin        string
	Tag           string
	CreatedAfter  time.Time
	CreatedBefore time.Time
	Shared        *bool
}

func (f SearchFilters) apply(q *query) {
	TranscriptionFilters{Site: f.Site, Language: f.Language, Kind: f.Kind, Origin: f.Origin, Tag: f.Tag, CreatedAfter: f.CreatedAfter, CreatedBefore: f.CreatedBefore, Shared: f.Shared}.apply(q, false)
}

type SearchParams struct {
	SearchFilters
	Broadcasts     []string
	ListenerTokens []string
	Transcription  string
	Lang           string
	Limit          int
}

func (s *SearchService) Query(ctx context.Context, q string, p SearchParams) (*models.SearchResults, error) {
	r := get("/v1/search")
	r.query.set("q", q)
	r.query.set("broadcasts", strings.Join(p.Broadcasts, ","))
	r.query.set("listenerTokens", strings.Join(p.ListenerTokens, ","))
	r.query.set("transcription", p.Transcription)
	r.query.set("lang", p.Lang)
	r.query.setInt0("limit", p.Limit)
	p.apply(&r.query)
	return one[models.SearchResults](ctx, s.t, r)
}

type VectorParams struct {
	SearchFilters
	Transcription string
}

func (s *SearchService) Vector(ctx context.Context, q string, p VectorParams) (*models.VectorResults, error) {
	r := get("/v1/search/vector")
	r.query.set("q", q)
	r.query.set("transcription", p.Transcription)
	p.apply(&r.query)
	return one[models.VectorResults](ctx, s.t, r)
}

type MeService struct{ group }

func (s *MeService) Get(ctx context.Context) (*models.Me, error) {
	return one[models.Me](ctx, s.t, get("/v1/me"))
}

type ConnectService struct{ group }

type ConnectTokenParams struct {
	Code         string
	CodeVerifier string
	RedirectURI  string
}

func (s *ConnectService) Token(ctx context.Context, p ConnectTokenParams) (*models.ConnectToken, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", p.Code)
	form.Set("code_verifier", p.CodeVerifier)
	form.Set("redirect_uri", p.RedirectURI)
	r := &request{method: "POST", path: "/v1/connect/token", form: form, anonymous: true, noRetry: true, oauth: true}
	return one[models.ConnectToken](ctx, s.t, r)
}

func (s *ConnectService) Revoke(ctx context.Context) error {
	r := post("/v1/connect/revoke")
	r.noRetry = true
	return none(ctx, s.t, r)
}

type BillingService struct{ group }

func (s *BillingService) Get(ctx context.Context) (*models.BillingView, error) {
	return one[models.BillingView](ctx, s.t, get("/v1/billing"))
}

func (s *BillingService) Plans(ctx context.Context) (*models.PlanList, error) {
	return one[models.PlanList](ctx, s.t, get("/v1/billing/plans"))
}

func (s *BillingService) page(path string, p PageParams) *request {
	r := get(path)
	p.apply(&r.query)
	return r
}

func (s *BillingService) Ledger(ctx context.Context, p PageParams) (*models.LedgerPage, error) {
	return one[models.LedgerPage](ctx, s.t, s.page("/v1/billing/ledger", p))
}

func (s *BillingService) Charges(ctx context.Context, p PageParams) (*models.ChargePage, error) {
	return one[models.ChargePage](ctx, s.t, s.page("/v1/billing/charges", p))
}

func (s *BillingService) CreateCheckout(ctx context.Context, body models.CreateCheckout, opts ...CallOption) (*models.CheckoutView, error) {
	return one[models.CheckoutView](ctx, s.t, withJSON(post("/v1/billing/checkouts"), body).with(opts))
}

func (s *BillingService) GetCheckout(ctx context.Context, id string) (*models.CheckoutView, error) {
	return one[models.CheckoutView](ctx, s.t, get("/v1/billing/checkouts/"+esc(id)))
}

func (s *BillingService) CancelSubscription(ctx context.Context) (*models.SubscriptionView, error) {
	return one[models.SubscriptionView](ctx, s.t, post("/v1/billing/subscription/cancel"))
}

func (s *BillingService) UncancelSubscription(ctx context.Context) (*models.SubscriptionView, error) {
	return one[models.SubscriptionView](ctx, s.t, post("/v1/billing/subscription/uncancel"))
}

func (s *BillingService) SetAutoTopUp(ctx context.Context, body models.AutoTopUpSettings) (*models.AutoTopUpView, error) {
	return one[models.AutoTopUpView](ctx, s.t, withJSON(&request{method: "PUT", path: "/v1/billing/auto-top-up"}, body))
}

func (s *BillingService) Portal(ctx context.Context) (*models.PortalLink, error) {
	return one[models.PortalLink](ctx, s.t, get("/v1/billing/portal"))
}

func (s *BillingService) RetryAutoTopUp(ctx context.Context) (*models.AutoTopUpView, error) {
	return one[models.AutoTopUpView](ctx, s.t, post("/v1/billing/auto-top-up/retry"))
}

func (s *BillingService) SetLowBalanceAlert(ctx context.Context, body models.LowBalanceAlertSettings) (*models.LowBalanceAlertView, error) {
	return one[models.LowBalanceAlertView](ctx, s.t, withJSON(&request{method: "PUT", path: "/v1/billing/low-balance-alert"}, body))
}

func (s *BillingService) SetInterval(ctx context.Context, body models.SetInterval) (*models.SubscriptionView, error) {
	return one[models.SubscriptionView](ctx, s.t, withJSON(post("/v1/billing/subscription/interval"), body))
}

func (s *BillingService) OptInYearly(ctx context.Context, body models.YearlyOptIn) (*models.SubscriptionView, error) {
	return one[models.SubscriptionView](ctx, s.t, withJSON(post("/v1/billing/subscription/yearly-opt-in"), body))
}

func (s *BillingService) UnsetInterval(ctx context.Context) (*models.SubscriptionView, error) {
	return one[models.SubscriptionView](ctx, s.t, &request{method: "DELETE", path: "/v1/billing/subscription/interval"})
}

type UsageParams struct {
	StartDate string
	EndDate   string
	TZ        string
}

func (p UsageParams) apply(q *query) {
	q.set("startDate", p.StartDate)
	q.set("endDate", p.EndDate)
	q.set("tz", p.TZ)
}

func (s *BillingService) Usage(ctx context.Context, p UsageParams) (*models.UsageReport, error) {
	r := get("/v1/billing/usage")
	p.apply(&r.query)
	return one[models.UsageReport](ctx, s.t, r)
}

type UsageChargesParams struct {
	UsageParams
	PageParams
	Kind   string
	Source string
}

func (s *BillingService) UsageCharges(ctx context.Context, p UsageChargesParams) (*models.UsageChargePage, error) {
	r := get("/v1/billing/usage/charges")
	p.UsageParams.apply(&r.query)
	r.query.set("kind", p.Kind)
	r.query.set("source", p.Source)
	p.PageParams.apply(&r.query)
	return one[models.UsageChargePage](ctx, s.t, r)
}

func (s *BillingService) Payments(ctx context.Context, p PageParams) (*models.PaymentPage, error) {
	return one[models.PaymentPage](ctx, s.t, s.page("/v1/billing/payments", p))
}

func (s *BillingService) PaymentDocument(ctx context.Context, id string) (*models.PaymentDocument, error) {
	return one[models.PaymentDocument](ctx, s.t, get("/v1/billing/payments/"+esc(id)+"/document"))
}

func (s *BillingService) PaymentMethods(ctx context.Context) (*models.PaymentMethodList, error) {
	return one[models.PaymentMethodList](ctx, s.t, get("/v1/billing/payment-methods"))
}

func (s *BillingService) DeletePaymentMethod(ctx context.Context, id string) error {
	return none(ctx, s.t, &request{method: "DELETE", path: "/v1/billing/payment-methods/" + esc(id)})
}

func (s *BillingService) ManagePaymentMethods(ctx context.Context) (*models.PortalLink, error) {
	return one[models.PortalLink](ctx, s.t, post("/v1/billing/payment-methods/manage"))
}

func (s *BillingService) Details(ctx context.Context) (*models.BillingDetails, error) {
	return one[models.BillingDetails](ctx, s.t, get("/v1/billing/details"))
}

func (s *BillingService) SetDetails(ctx context.Context, body models.BillingDetails) (*models.BillingDetails, error) {
	return one[models.BillingDetails](ctx, s.t, withJSON(&request{method: "PUT", path: "/v1/billing/details"}, body))
}

func (s *BillingService) CheckPromoCode(ctx context.Context, body models.CheckPromoCode) (*models.PromoCodeView, error) {
	return one[models.PromoCodeView](ctx, s.t, withJSON(post("/v1/billing/promo-codes/check"), body))
}

type LanguagesService struct{ group }

func (s *LanguagesService) List(ctx context.Context) (*models.LanguageLists, error) {
	return one[models.LanguageLists](ctx, s.t, get("/v1/languages"))
}

type RtmpService struct{ group }

func (s *RtmpService) Status(ctx context.Context) (*models.RtmpStatus, error) {
	return one[models.RtmpStatus](ctx, s.t, get("/v1/rtmp"))
}

func (s *RtmpService) CreateKey(ctx context.Context, body models.CreateAppStreamKey) (*models.CreatedAppStreamKey, error) {
	return one[models.CreatedAppStreamKey](ctx, s.t, withJSON(post("/v1/rtmp/keys"), body))
}

func (s *RtmpService) ListKeys(ctx context.Context) ([]models.AppStreamKey, error) {
	return allPages[models.AppStreamKey](ctx, s.t, "keys", func(c string) *request {
		r := get("/v1/rtmp/keys")
		r.query.set("cursor", c)
		return r
	})
}

func (s *RtmpService) DeleteKey(ctx context.Context, id string) error {
	return none(ctx, s.t, &request{method: "DELETE", path: "/v1/rtmp/keys/" + esc(id)})
}

type EventsService struct{ group }

func (s *EventsService) Account(ctx context.Context) (*Socket, error) {
	return openSocket(ctx, s.t, s.t.wsURL("/v1/events", query{}), true)
}

type MetaService struct{ group }

func (s *MetaService) Health(ctx context.Context) (*models.Health, error) {
	return one[models.Health](ctx, s.t, get("/v1/health"))
}

func (s *MetaService) Status(ctx context.Context) (*models.ServiceStatus, error) {
	return one[models.ServiceStatus](ctx, s.t, get("/v1/status"))
}

func (s *MetaService) OpenAPI(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := s.t.json(ctx, get("/v1/openapi.json"), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *MetaService) ClientPolicy(ctx context.Context, client string) (*models.ClientPolicy, error) {
	return one[models.ClientPolicy](ctx, s.t, get("/v1/clients/"+esc(client)))
}
