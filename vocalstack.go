package vocalstack

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

const Version = "2.9.0"

const DefaultBaseURL = "https://api.vocalstack.com"

const (
	DefaultReadyDeadline = 30 * time.Second
	DefaultTimeout       = 300 * time.Second
	DefaultMaxRetries    = 2
)

type TokenSource func(ctx context.Context) (string, error)

type Option func(*settings)

type settings struct {
	baseURL          string
	apiKey           string
	token            string
	tokenSource      TokenSource
	actingPrincipal  string
	deviceID         string
	httpClient       *http.Client
	maxRetries       int
	timeout          time.Duration
	readyDeadline    time.Duration
	userAgent        string
	retryWaitCeiling time.Duration
}

func WithBaseURL(u string) Option { return func(s *settings) { s.baseURL = u } }

func WithAPIKey(key string) Option { return func(s *settings) { s.apiKey = key } }

func WithToken(token string) Option { return func(s *settings) { s.token = token } }

func WithTokenSource(src TokenSource) Option { return func(s *settings) { s.tokenSource = src } }

func WithActingPrincipal(id string) Option { return func(s *settings) { s.actingPrincipal = id } }

func WithDeviceID(id string) Option { return func(s *settings) { s.deviceID = id } }

func WithHTTPClient(c *http.Client) Option { return func(s *settings) { s.httpClient = c } }

func WithMaxRetries(n int) Option { return func(s *settings) { s.maxRetries = n } }

func WithTimeout(d time.Duration) Option { return func(s *settings) { s.timeout = d } }

func WithReadyDeadline(d time.Duration) Option { return func(s *settings) { s.readyDeadline = d } }

func WithUserAgent(ua string) Option { return func(s *settings) { s.userAgent = ua } }

type Client struct {
	BaseURL string

	Realtime       *RealtimeService
	Broadcasts     *BroadcastsService
	Transcriptions *TranscriptionsService
	Uploads        *UploadsService
	Corrections    *CorrectionsService
	ShareLinks     *ShareLinksService
	Tags           *TagsService
	Notion         *NotionService
	MetadataFields *MetadataFieldsService
	Speakers       *SpeakersService
	SpeakerInvites *SpeakerInvitesService
	Voices         *VoicesService
	Search         *SearchService
	Support        *SupportService
	Me             *MeService
	Connect        *ConnectService
	Billing        *BillingService
	Languages      *LanguagesService
	Rtmp           *RtmpService
	Events         *EventsService
	Meta           *MetaService

	t *transport
}

var ErrKeyAndToken = errors.New("vocalstack: pass an API key (a server) or a token (a client app), not both")

func New(opts ...Option) (*Client, error) {
	s := settings{
		maxRetries:       DefaultMaxRetries,
		timeout:          DefaultTimeout,
		readyDeadline:    DefaultReadyDeadline,
		userAgent:        "vocalstack-go/" + Version,
		retryWaitCeiling: 60 * time.Second,
	}
	for _, o := range opts {
		o(&s)
	}
	if s.apiKey != "" && (s.token != "" || s.tokenSource != nil) {
		return nil, ErrKeyAndToken
	}
	if s.baseURL == "" {
		s.baseURL = DefaultBaseURL
	}
	if s.readyDeadline <= 0 {
		s.readyDeadline = DefaultReadyDeadline
	}
	if s.maxRetries < 0 {
		s.maxRetries = 0
	}
	t := newTransport(s)
	c := &Client{BaseURL: t.baseURL, t: t}
	g := group{t: t}
	c.Realtime = &RealtimeService{g}
	c.Broadcasts = &BroadcastsService{parent{group: g, base: "/v1/broadcasts", key: "broadcasts"}}
	c.Transcriptions = &TranscriptionsService{parent{group: g, base: "/v1/transcriptions", key: "transcriptions"}}
	c.Uploads = &UploadsService{g}
	c.Corrections = &CorrectionsService{g}
	c.ShareLinks = &ShareLinksService{g}
	c.Tags = &TagsService{g}
	c.Notion = &NotionService{g}
	c.MetadataFields = &MetadataFieldsService{g}
	c.Speakers = &SpeakersService{g}
	c.SpeakerInvites = &SpeakerInvitesService{g}
	c.Voices = &VoicesService{g}
	c.Search = &SearchService{g}
	c.Support = &SupportService{g}
	c.Me = &MeService{g}
	c.Connect = &ConnectService{g}
	c.Billing = &BillingService{g}
	c.Languages = &LanguagesService{g}
	c.Rtmp = &RtmpService{g}
	c.Events = &EventsService{g}
	c.Meta = &MetaService{g}
	return c, nil
}

func (c *Client) Close() {
	c.t.closeIdle()
}

type group struct {
	t *transport
}

func Ptr[T any](v T) *T { return &v }

func String(v string) *string { return &v }

func Bool(v bool) *bool { return &v }

func Int64(v int64) *int64 { return &v }

func Float64(v float64) *float64 { return &v }

func trimSlash(s string) string { return strings.TrimRight(s, "/") }
