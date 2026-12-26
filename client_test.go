package vocalstack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/vocalstack/go-sdk/v2/models"
)

func jsonHandler(status int, header map[string]string, body any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
}

func envelope(code string, retryable bool, details any) map[string]any {
	return map[string]any{"defined": true, "code": code, "message": code + " happened", "data": map[string]any{"retryable": retryable, "details": details}, "requestId": "req-1"}
}

func TestNewRefusesKeyAndToken(t *testing.T) {
	if _, err := New(WithAPIKey("k"), WithToken("t")); !errors.Is(err, ErrKeyAndToken) {
		t.Fatal(err)
	}
}

func TestRateLimitIsRetriedAfterRetryAfter(t *testing.T) {
	defer leakCheck(t)()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vs_key_test" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		if calls.Add(1) == 1 {
			jsonHandler(429, map[string]string{"Retry-After": "0"}, envelope("rate_limited", true, nil))(w, r)
			return
		}
		jsonHandler(200, nil, map[string]any{"status": "ok"})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	if _, err := vs.Meta.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestUnavailablePostIsRetriedOnlyWithAnIdempotencyKey(t *testing.T) {
	defer leakCheck(t)()
	var calls atomic.Int64
	var keys sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		keys.Store(n, r.Header.Get("Idempotency-Key"))
		jsonHandler(503, map[string]string{"Retry-After": "0"}, envelope("unavailable", true, nil))(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	_, err := vs.Broadcasts.Create(context.Background(), models.CreateBroadcast{Name: "x"})
	var e *APIError
	if !errors.As(err, &e) || e.StatusCode != 503 || e.Code != "unavailable" || !e.Retryable {
		t.Fatalf("err %#v", err)
	}
	if d, ok := e.RetryAfter(); !ok || d != 0 {
		t.Fatalf("retry after %v %v", d, ok)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls without key %d", calls.Load())
	}
	_, _ = vs.Broadcasts.Create(context.Background(), models.CreateBroadcast{}, WithIdempotencyKey("idem-1"))
	if calls.Load() != 1+3 {
		t.Fatalf("calls with key %d", calls.Load())
	}
	if k, _ := keys.Load(int64(4)); k != "idem-1" {
		t.Fatalf("key %v", k)
	}
}

func TestErrorKeepsStatusCodeBodyAndDetails(t *testing.T) {
	defer leakCheck(t)()
	srv := httptest.NewServer(jsonHandler(409, nil, envelope("conflict", false, map[string]any{"suggestions": []string{"taken-2"}})))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	_, err := vs.Broadcasts.Get(context.Background(), "b 1/2")
	var e *APIError
	if !errors.As(err, &e) {
		t.Fatal(err)
	}
	if e.Code != "conflict" || e.StatusCode != 409 || e.RequestID != "req-1" || !bytes.Contains(e.Body, []byte("taken-2")) {
		t.Fatalf("%#v", e)
	}
	d, _ := e.Details.(map[string]any)
	if fmt.Sprint(d["suggestions"]) != "[taken-2]" {
		t.Fatalf("details %#v", e.Details)
	}
	if !errors.Is(err, &APIError{Code: "conflict"}) || errors.Is(err, &APIError{Code: "not_found"}) {
		t.Fatal("errors.Is by code")
	}
	if !strings.Contains(e.Error(), "conflict (409)") {
		t.Fatal(e.Error())
	}
}

func TestListReadsEveryPage(t *testing.T) {
	defer leakCheck(t)()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("lifecycle") != "all" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("cursor") == "" {
			jsonHandler(200, nil, map[string]any{"tags": []any{map[string]any{"id": "1", "name": "a"}}, "nextCursor": "c2"})(w, r)
			return
		}
		jsonHandler(200, nil, map[string]any{"tags": []any{map[string]any{"id": "2", "name": "b"}}, "nextCursor": nil})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	out, err := allPages[models.Tag](context.Background(), vs.t, "tags", func(c string) *request {
		r := get("/v1/tags")
		r.query.set("lifecycle", "all")
		r.query.set("cursor", c)
		return r
	})
	if err != nil || len(out) != 2 || out[1].Name != "b" {
		t.Fatalf("%v %v", out, err)
	}
}

func TestMultipartUploadIsSentAgainOnRetry(t *testing.T) {
	defer leakCheck(t)()
	var calls atomic.Int64
	var gotFile, gotOptions string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("multipart: %v", err)
		}
		f, hdr, err := r.FormFile("file")
		if err == nil {
			b, _ := io.ReadAll(f)
			gotFile = hdr.Filename + ":" + string(b)
		}
		gotOptions = r.FormValue("options")
		if calls.Add(1) == 1 {
			jsonHandler(503, nil, envelope("unavailable", true, nil))(w, r)
			return
		}
		jsonHandler(201, nil, map[string]any{"id": "tx-1"})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	vs.t.waitCeiling = time.Minute
	start := time.Now()
	tx, err := vs.Transcriptions.CreateWithFile(context.Background(), File{Name: "talk.mp3", Reader: strings.NewReader("RIFFdata")}, models.CreateTranscription{Name: String("Talk")}, WithIdempotencyKey("k"))
	if err != nil {
		t.Fatal(err)
	}
	if tx.ID != "tx-1" || gotFile != "talk.mp3:RIFFdata" || gotOptions != `{"name":"Talk"}` || calls.Load() != 2 {
		t.Fatalf("id %q file %q options %q calls %d", tx.ID, gotFile, gotOptions, calls.Load())
	}
	if time.Since(start) < 2*time.Second {
		t.Fatal("unavailable without Retry-After waits 2 s")
	}
}

func TestQueryAndPathEscaping(t *testing.T) {
	defer leakCheck(t)()
	var path, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.EscapedPath(), r.URL.RawQuery
		w.WriteHeader(204)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	if err := vs.Billing.DeletePaymentMethod(context.Background(), "pm_1/a b"); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/billing/payment-methods/pm_1%2Fa%20b" {
		t.Fatal(path)
	}
	_, _ = vs.Speakers.AppearanceSamples(context.Background(), "tx-1", 1, []models.SampleSpan{{Start: 1, End: 4.5}})
	if query != "transcription=tx-1&appearance=1&spans=1-4.5" {
		t.Fatal(query)
	}
}

func TestAudioReturnsTheRedirect(t *testing.T) {
	defer leakCheck(t)()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://media.example.com/a.mp3", http.StatusFound)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	u, err := vs.Transcriptions.Audio(context.Background(), "tx", AudioParams{Kind: "source"})
	if err != nil || u != "https://media.example.com/a.mp3" {
		t.Fatal(u, err)
	}
}

func TestConnectTokenSendsAFormAndReadsOAuthErrors(t *testing.T) {
	defer leakCheck(t)()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Header.Get("Authorization") != "" || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code_verifier") != "v" {
			t.Errorf("form %v auth %q", r.PostForm, r.Header.Get("Authorization"))
		}
		jsonHandler(400, nil, map[string]any{"error": "invalid_grant", "error_description": "used"})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	_, err := vs.Connect.Token(context.Background(), ConnectTokenParams{Code: "c", CodeVerifier: "v", RedirectURI: "https://x/cb"})
	var e *APIError
	if !errors.As(err, &e) || e.Code != "invalid_grant" || e.StatusCode != 400 || e.Message != "used" {
		t.Fatalf("%v", err)
	}
}

func TestTokenSourceIsReadPerRequest(t *testing.T) {
	defer leakCheck(t)()
	var seen []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		jsonHandler(200, nil, map[string]any{"status": "ok"})(w, r)
	}))
	defer srv.Close()
	var n atomic.Int64
	vs, err := New(WithBaseURL(srv.URL), WithTokenSource(func(context.Context) (string, error) {
		return fmt.Sprintf("tok-%d", n.Add(1)), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()
	_, _ = vs.Meta.Health(context.Background())
	_, _ = vs.Meta.Health(context.Background())
	if len(seen) != 2 || seen[0] != "Bearer tok-1" || seen[1] != "Bearer tok-2" {
		t.Fatal(seen)
	}
}

func TestWaitForJobStopsOnASettledState(t *testing.T) {
	defer leakCheck(t)()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := "transcribing"
		if calls.Add(1) >= 3 {
			state = "done"
		}
		jsonHandler(200, nil, map[string]any{"state": state, "transcriptionId": "tx"})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	var progress int
	job, err := vs.Transcriptions.WaitForJob(context.Background(), "tx", WaitOptions{Interval: 10 * time.Millisecond, OnProgress: func(*models.TranscriptionJob) { progress++ }})
	if err != nil || job.State != models.JobStateDone || progress != 3 {
		t.Fatal(job, err, progress)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	calls.Store(-100)
	if _, err := vs.Transcriptions.WaitForJob(ctx, "tx", WaitOptions{Interval: 10 * time.Millisecond}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestUploadsSendPutsEveryPart(t *testing.T) {
	defer leakCheck(t)()
	data := bytes.Repeat([]byte("abcdefghij"), 25)
	var mu sync.Mutex
	parts := map[string]string{}
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/uploads":
			var body models.CreateFileUpload
			_ = json.NewDecoder(r.Body).Decode(&body)
			var ps []map[string]any
			for i := int64(0); i*100 < body.Bytes; i++ {
				n := min(100, body.Bytes-i*100)
				ps = append(ps, map[string]any{"number": i + 1, "bytes": n, "url": fmt.Sprintf("%s/store/%d", srvURL, i+1)})
			}
			jsonHandler(201, nil, map[string]any{"id": "up-1", "name": body.Name, "bytes": body.Bytes, "partBytes": 100, "parts": ps, "state": "pending", "expiresAt": "x"})(w, r)
		case strings.HasPrefix(r.URL.Path, "/store/"):
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			parts[r.URL.Path] = string(b)
			mu.Unlock()
			w.Header().Set("ETag", `"e`+strings.TrimPrefix(r.URL.Path, "/store/")+`"`)
		case r.URL.Path == "/v1/uploads/up-1/complete":
			var body models.CompleteFileUpload
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Parts) != 3 || body.Parts[2].Etag != `"e3"` {
				t.Errorf("complete %+v", body)
			}
			jsonHandler(200, nil, map[string]any{"id": "up-1", "state": "complete"})(w, r)
		}
	}))
	srvURL = srv.URL
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	var last int64
	up, err := vs.Uploads.Send(context.Background(), bytes.NewReader(data), int64(len(data)), UploadParams{Name: "a.mp3", OnProgress: func(sent, total int64) { last = sent }})
	if err != nil || up.State != "complete" || last != 250 || parts["/store/3"] != string(data[200:]) {
		t.Fatal(up, err, last, parts)
	}
}

func TestSubscriptionCatchesUpAGap(t *testing.T) {
	defer leakCheck(t)()
	var snaps atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/subscribe") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			ctx := context.Background()
			send := func(v any) { b, _ := json.Marshal(v); _ = c.Write(ctx, websocket.MessageText, b) }
			send(map[string]any{"type": "subscribe.ready", "lastSeq": 2})
			for snaps.Load() < 1 {
				time.Sleep(5 * time.Millisecond)
			}
			send(map[string]any{"type": "transcript.corrected", "seq": 3})
			send(map[string]any{"type": "transcript.corrected", "seq": 6})
			for snaps.Load() < 2 {
				time.Sleep(5 * time.Millisecond)
			}
			send(map[string]any{"type": "transcript.corrected", "seq": 7})
			c.Close(websocket.StatusNormalClosure, "")
			return
		}
		if r.URL.Query().Get("role") != "listener" || r.Header.Get("Authorization") != "" {
			t.Errorf("snapshot %s auth %q", r.URL.RawQuery, r.Header.Get("Authorization"))
		}
		last := 2
		if snaps.Add(1) == 2 {
			if r.URL.Query().Get("after") != "3" {
				t.Errorf("catch-up after %q", r.URL.Query().Get("after"))
			}
			last = 6
		}
		jsonHandler(200, nil, map[string]any{"lastSeq": last, "segments": []any{}, "sentences": []any{}, "speakers": []any{}, "spans": []any{}})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	sub, err := vs.Transcriptions.Subscribe(context.Background(), "tx", SubscribeParams{AsListener: true, Lang: "es"})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	var kinds []string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		ev, err := sub.Recv(ctx)
		if err != nil {
			break
		}
		k := string(ev.Kind)
		if ev.Seq != nil {
			k += fmt.Sprint(*ev.Seq)
		}
		kinds = append(kinds, k)
	}
	want := "snapshot frame3 snapshot frame7 closed"
	if strings.Join(kinds, " ") != want || sub.Cursor() != 7 {
		t.Fatalf("got %v cursor %d", kinds, sub.Cursor())
	}
}

func TestSubscriptionKeepsFramesWhenTheSocketClosesDuringTheSnapshot(t *testing.T) {
	defer leakCheck(t)()
	asked := make(chan struct{})
	closed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/subscribe") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			ctx := context.Background()
			send := func(v any) { b, _ := json.Marshal(v); _ = c.Write(ctx, websocket.MessageText, b) }
			send(map[string]any{"type": "subscribe.ready", "lastSeq": 2})
			<-asked
			send(committed(3, "after the snapshot"))
			c.Close(websocket.StatusNormalClosure, "")
			close(closed)
			return
		}
		close(asked)
		<-closed
		time.Sleep(50 * time.Millisecond)
		jsonHandler(200, nil, map[string]any{"lastSeq": 2, "segments": []any{}, "sentences": []any{}, "speakers": []any{}, "spans": []any{}})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	sub, err := vs.Transcriptions.Subscribe(context.Background(), "tx", SubscribeParams{AsListener: true, Lang: "es"})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	var kinds []string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		ev, err := sub.Recv(ctx)
		if err != nil {
			break
		}
		k := string(ev.Kind)
		if ev.Seq != nil {
			k += fmt.Sprint(*ev.Seq)
		}
		kinds = append(kinds, k)
	}
	if got := strings.Join(kinds, " "); got != "snapshot frame closed" {
		t.Fatalf("got %v cursor %d", kinds, sub.Cursor())
	}
}

func TestPKCEChallengeMatchesRFC7636(t *testing.T) {
	if got := PKCEChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatal(got)
	}
	v, err := NewPKCEVerifier()
	if err != nil || len(v) != 64 {
		t.Fatal(v, err)
	}
}

func TestParseFrames(t *testing.T) {
	if f, err := models.ParseServerFrame([]byte(`{"type":"future.thing"}`)); f != nil || err != nil {
		t.Fatal(f, err)
	}
	f, err := models.ParseServerFrame([]byte(`{"type":"session.done","reason":"eof","stats":{"audioS":"x"}}`))
	if d, ok := f.(*models.SessionDone); err != nil || !ok || d.Reason != "eof" {
		t.Fatal(f, err)
	}
	if _, err := models.ParseServerFrame([]byte(`nope`)); err == nil {
		t.Fatal("garbage parsed")
	}
	sf, _ := models.ParseSubscriberFrame([]byte(`{"type":"transcript.speakerNumbers","numbers":[]}`))
	if _, ok := sf.(*models.SubscriberTranscriptSpeakerNumbers); !ok {
		t.Fatalf("%T", sf)
	}
	if parseAnyFrame([]byte(`{"type":"lists.changed"}`)).FrameType() != "lists.changed" {
		t.Fatal("unknown frame type lost")
	}
}

func TestMetadataFieldUpdateCanResetFields(t *testing.T) {
	defer leakCheck(t)()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		jsonHandler(200, nil, map[string]any{"id": "f", "key": "location"})(w, r)
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	if _, err := vs.MetadataFields.Update(context.Background(), "location", models.UpdateMetadataField{Public: Bool(true)}, "capture", "icon"); err != nil {
		t.Fatal(err)
	}
	if v, ok := got["capture"]; !ok || v != nil || got["public"] != true {
		t.Fatalf("%v", got)
	}
}

func TestEventsSocketReadsFramesAndCloses(t *testing.T) {
	defer leakCheck(t)()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vs_key_test" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := context.Background()
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"events.ready"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"transcription.started","transcriptionId":"tx"}`))
		c.Close(websocket.StatusCode(4004), "fell behind")
	}))
	defer srv.Close()
	vs := client(t, srv.URL)
	defer vs.Close()
	sock, err := vs.Events.Account(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	ctx := context.Background()
	f1, err := sock.Recv(ctx)
	if err != nil || f1.FrameType() != "events.ready" {
		t.Fatal(f1, err)
	}
	f2, err := sock.Recv(ctx)
	if _, ok := f2.(*models.TranscriptionStarted); err != nil || !ok {
		t.Fatalf("%T %v", f2, err)
	}
	_, err = sock.Recv(ctx)
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != 4004 {
		t.Fatal(err)
	}
}
