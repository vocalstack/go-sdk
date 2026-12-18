---
name: vocalstack
description: Use when writing Go code that calls the VocalStack speech API with the github.com/vocalstack/go-sdk/v2 module, for example to transcribe an audio or video URL or a local file, stream live audio for realtime transcription, fetch or export a transcript (PDF, XLSX, SRT, VTT, text, Markdown, JSON), or search transcripts. Covers installing, API keys, base URLs, five copy-paste programs and error handling (401, 402, 403, 429).
---

# VocalStack Go SDK

The VocalStack API transcribes speech (files, links, live audio), with speaker
labels and translation. The `github.com/vocalstack/go-sdk/v2` module (package
`vocalstack`) has one client, `*vocalstack.Client`, with one group per
resource: `vs.Transcriptions`, `vs.Broadcasts`, `vs.Search`, `vs.Realtime` and
a few more (listed at the end). Every method takes a `context.Context` first.
Answers are structs from the `models` subpackage; optional fields are pointers.

## What is what

- A **transcription** is a file, a link, a microphone or a stream, transcribed
  and stored. Create one with `vs.Transcriptions.Create(ctx, ...)` (a link),
  `CreateWithFile` (a local file) or `CreateLive`. Its `ID` is what you read
  the transcript and exports with: `vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})`.
  A live one is one continuous transcript however often it is paused and resumed.
- A **job** is a file or link transcription's work:
  `vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{})` polls it
  until it is `done` or `failed` (`OnProgress: func(job *models.TranscriptionJob) {...}`
  sees each read: `job.State`, `job.Progress.Pct`). It stops when `ctx` ends.
- A **broadcast** is a link listeners open to follow a live transcription.
- A **realtime session** (`vs.Realtime`) is a socket you stream audio into and
  read the transcript from. Nothing is stored. "Session" means only this.

## Install

```sh
go mod init example
go get github.com/vocalstack/go-sdk/v2
```

Go 1.22 or newer. Live transcription (program 4) also needs `ffmpeg` on PATH.

Speaker numbers start at 0. A speaker of `-1` means speaker labels were off
for that transcription, so print the text without a speaker.

## Auth and base URL

- Read the key from `VOCALSTACK_API_KEY` and pass it with
  `vocalstack.WithAPIKey`. It goes out as `Authorization: Bearer <key>`, also
  on sockets.
- An API key starts with `vs_key_`. There is one kind of key: every call is
  real usage on the account's tier and quotas.
- Keys are for servers. Never put a key in browser code or in a URL. The API
  refuses a key sent from a web page (`Origin` header) or in a query string.
- Scopes: `read` (read transcripts, search, export), `write` (transcribe
  files and links, open realtime sessions, change things), `recordings:publish`
  (start, pause and stop a stored live transcription and send it audio), or `*`.
- Base URL: `https://api.vocalstack.com` (the default). Override it with
  `VOCALSTACK_BASE_URL` (for example, a local or staging server).

Every program below opens the client the same way (an empty base URL means
the default):

```go
vs, err := vocalstack.New(
	vocalstack.WithBaseURL(os.Getenv("VOCALSTACK_BASE_URL")),
	vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")),
)
if err != nil {
	log.Fatal(err)
}
defer vs.Close()
```

## 1. Transcribe a URL and wait for the result

The server fetches the link itself, so it must be a public http(s) address.
Private, loopback and cloud-metadata addresses are refused. The job goes
`queued`, `fetching`, `transcribing`, then `done` or `failed`.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	vocalstack "github.com/vocalstack/go-sdk/v2"
	"github.com/vocalstack/go-sdk/v2/models"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(
		vocalstack.WithBaseURL(os.Getenv("VOCALSTACK_BASE_URL")),
		vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	tx, err := vs.Transcriptions.Create(ctx, models.CreateTranscription{
		URL:  vocalstack.String("https://raw.githubusercontent.com/openai/whisper/main/tests/jfk.flac"),
		Name: vocalstack.String("JFK sample"),
	})
	if err != nil {
		log.Fatal(err)
	}
	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{})
	if err != nil {
		log.Fatal(err)
	}
	if job.State != models.JobStateDone {
		if job.Error != nil {
			log.Fatalf("transcription %s: %s", job.State, *job.Error)
		}
		log.Fatalf("transcription %s", job.State)
	}
	snap, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range snap.Sentences {
		if s.Speaker >= 0 {
			fmt.Printf("[speaker %d] %s\n", s.Speaker, s.Text)
		} else {
			fmt.Println(s.Text)
		}
	}
	fmt.Println("transcription id", tx.ID)
}
```

## 2. Transcribe a local file

Any mp3, wav, flac, ogg, m4a or mp4 works. `vocalstack.File` takes any
`io.Reader`; an `*os.File` (or another reader that can seek) lets a retried
upload send it again. Both settings are optional: `SpeakerLabels` is `auto`
by default, or `on` / `off`. Off unless asked for: the settings `Summary`,
`Title`, `SummaryTranslations`, `TranslationTTS` (text-to-speech of
translations), and `ShareLink: vocalstack.Bool(true)` (a public share link).

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	vocalstack "github.com/vocalstack/go-sdk/v2"
	"github.com/vocalstack/go-sdk/v2/models"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(
		vocalstack.WithBaseURL(os.Getenv("VOCALSTACK_BASE_URL")),
		vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	f, err := os.Open(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	tx, err := vs.Transcriptions.CreateWithFile(ctx, vocalstack.File{Reader: f}, models.CreateTranscription{
		Settings: &models.SettingsPatch{
			SpokenLanguage: vocalstack.String("en"),
			SpeakerLabels:  vocalstack.Ptr(models.SpeakerLabelsOn),
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{})
	if err != nil {
		log.Fatal(err)
	}
	if job.State != models.JobStateDone {
		if job.Error != nil {
			log.Fatalf("transcription %s: %s", job.State, *job.Error)
		}
		log.Fatalf("transcription %s", job.State)
	}
	snap, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	lines := make([]string, 0, len(snap.Sentences))
	for _, s := range snap.Sentences {
		lines = append(lines, s.Text)
	}
	fmt.Println(strings.Join(lines, " "))
}
```

## 3. Fetch a transcript or an export file

The transcript holds segments (with word timings), sentences and speakers.
Export formats are `pdf`, `xlsx`, `srt`, `vtt`, `txt`, `md` and `json`; in
`vocalstack.ExportParams` add `Lang: "<code>"` for a translated file,
`SpeakerLabels: "off"` (or `"on"`, `"auto"`), `Timestamps: "off"`,
`StartS`/`EndS` for one part and `Summary: true`. `Export` returns the file's
bytes. `Transcriptions.Get` and `Transcriptions.Summary` carry `KeyPoints`
(`keyPoints` on the wire: 3 to 7 sentences) beside the summary of a
transcription over five minutes.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	vocalstack "github.com/vocalstack/go-sdk/v2"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(
		vocalstack.WithBaseURL(os.Getenv("VOCALSTACK_BASE_URL")),
		vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	txID := os.Args[1]
	snap, err := vs.Transcriptions.Transcript(ctx, txID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(snap.Segments), "segments,", len(snap.Sentences), "sentences, state", snap.State)
	srt, err := vs.Transcriptions.Export(ctx, txID, "srt", vocalstack.ExportParams{})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("transcript.srt", srt, 0o644); err != nil {
		log.Fatal(err)
	}
}
```

## 4. Live transcription from a microphone or a file

A live transcription takes raw PCM: 32-bit float little-endian, 16 kHz, mono.
Create it, start it, and open the publisher socket the grant names. Here
ffmpeg decodes a file, and `vocalstack.PaceRealtime` sends it at realtime
speed and then calls `EOF()`, which ends the transcription. A cold engine can
take a while to load, so the program allows a long ready deadline. For a
microphone, start ffmpeg with `cmd.StdoutPipe()` (`-f avfoundation -i :0` on
macOS, `-f pulse -i default` on Linux) and `io.Copy(stream, stdout)`: a
session is an `io.Writer`. Then call `stream.EOF()`.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	vocalstack "github.com/vocalstack/go-sdk/v2"
	"github.com/vocalstack/go-sdk/v2/models"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(
		vocalstack.WithBaseURL(os.Getenv("VOCALSTACK_BASE_URL")),
		vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	tx, err := vs.Transcriptions.CreateLive(ctx, models.CreateLiveTranscription{
		Name:     "Live demo",
		Settings: &models.Settings{SpokenLanguage: vocalstack.String("en")},
	})
	if err != nil {
		log.Fatal(err)
	}
	grant, err := vs.Transcriptions.Start(ctx, tx.ID, models.StartLiveTranscription{})
	if err != nil {
		log.Fatal(err)
	}

	pcm, err := exec.Command("ffmpeg", "-loglevel", "error", "-i", os.Args[1],
		"-f", "f32le", "-ac", "1", "-ar", "16000", "-").Output()
	if err != nil {
		log.Fatal(err)
	}

	stream, err := vs.Transcriptions.Publish(ctx, grant, vocalstack.PublishOptions{
		ConnectOptions: vocalstack.ConnectOptions{ReadyDeadline: 3 * time.Minute},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()
	go func() {
		if err := vocalstack.PaceRealtime(ctx, stream, pcm, 0, 1); err != nil {
			log.Println(err)
		}
	}()
	for {
		event, err := stream.Recv(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		if c, ok := event.(*models.TranscriptCommitted); ok {
			fmt.Printf("[speaker %d] %s\n", c.Segment.Speaker, c.Segment.Text)
		}
	}

	snap, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	lines := make([]string, 0, len(snap.Sentences))
	for _, s := range snap.Sentences {
		lines = append(lines, s.Text)
	}
	fmt.Println("final:", strings.Join(lines, " "))
}
```

To end it without `EOF()`: `vs.Transcriptions.Pause(ctx, tx.ID)`, then
`vs.Transcriptions.Stop(ctx, tx.ID, "")`. A stopped transcription cannot be
started again: create a new one.

To transcribe without storing anything, use a realtime session instead:
`vs.Realtime.TranscribeFile(ctx, f, models.SessionOptions{}, vocalstack.TranscribeOptions{})`
returns a `*vocalstack.RealtimeTranscript`; `Text()` joins its segments.

## 5. Search transcripts

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	vocalstack "github.com/vocalstack/go-sdk/v2"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(
		vocalstack.WithBaseURL(os.Getenv("VOCALSTACK_BASE_URL")),
		vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	res, err := vs.Search.Query(ctx, os.Args[1], vocalstack.SearchParams{Limit: 5})
	if err != nil {
		log.Fatal(err)
	}
	for _, h := range res.Hits {
		fmt.Printf("%s @ %.1fs [speaker %d]: %s (transcription %s)\n", h.LinkName, h.MediaStart, h.Speaker, h.Text, h.TranscriptionID)
	}
}
```

The query needs 2 or more characters.

By meaning, in any language, even with none of the words (vector search). Each
hit's `Passage` is its whole paragraph: give the passages to your own model as
context to answer questions about what was said (RAG). Pay as you go counts 60
an hour (`Allowance`); Premium and Enterprise have no limit.

```go
res, err := vs.Search.Vector(ctx, "how much does housing cost", vocalstack.VectorParams{})
if err != nil {
	log.Fatal(err)
}
for _, h := range res.Hits {
	fmt.Printf("%.2f %.1f %s\n", h.Similarity, h.Passage.MediaStart, h.Passage.Text)
}
```

## Errors

A failed call returns a `*vocalstack.APIError` with `Code`, `Message`,
`StatusCode`, `Retryable`, `Details` (the body's `data.details`), `Header`,
`RequestID` and `RetryAfter()` (from `Retry-After`). Take it with `errors.As`,
or read the code with `vocalstack.ErrorCode(err)`. A `429`, and a
`503 unavailable` on a call that is safe to repeat, is retried for you after
its `Retry-After`, twice by default (`vocalstack.WithMaxRetries` on the
client). A context that ended returns `ctx.Err()`, not an `APIError`.

| Status | `Code` | What to do |
|---|---|---|
| 401 | `invalid_token`, `key_expired`, `key_revoked` | Check `VOCALSTACK_API_KEY`. Use the replacement key, or create a new one. |
| 403 | `forbidden` | Usually a missing scope: the message names it, and `apiErr.Header.Get("WWW-Authenticate")` lists the scopes the route needs. A suspended key or account gets `suspended`. |
| 403 | `terms_acceptance_required` | The account has not accepted the current Terms of Service and Privacy Policy: someone signs in to the Dashboard and accepts them (an organisation's keys work once an owner or admin has). Not retryable until then. |
| 402 | `insufficient_credit` | The account's credit is out, or does not cover the transcription: every transcription is billed at least the plan's minimum (`rates.minimumSeconds`, 5 minutes). `Details`: `balance`, `plan`, `topUpUrl`, and `required` when the cost was known up front. Add credit; `vs.Billing.Get(ctx)` shows the balance. |
| 409 | `payment_method_required` | Auto top-up (`vs.Billing.SetAutoTopUp`) and the portal (`vs.Billing.Portal`) need a payment first (`vs.Billing.CreateCheckout(ctx, models.CreateCheckout{Kind: "topup", Amount: vocalstack.Float64(25), AcceptTerms: vocalstack.Bool(true)})` opens one; a signed-in person's token, never an API key). |
| 402 | `quota_exceeded` | The plan's transcriptions-at-once limit is reached. `Details`: `metric` (`concurrent_transcriptions`), `limit`, `used`, `plan`, `topUpUrl`. |
| 429 | `rate_limited` | Retried automatically; if it still fails, wait `apiErr.RetryAfter()`. Every response carries `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset`. |
| 503 | `unavailable` | The service is waking (its database was asleep). Retried automatically after `Retry-After` (2 s) on calls that are safe to repeat: GET, HEAD, DELETE, or any call with `vocalstack.WithIdempotencyKey(key)`. A create without a key is not retried: retry it yourself, with an idempotency key so it cannot run twice. A realtime socket refused this way returns `unavailable`; a bare 503 there is `capacity_exceeded`. |

`Details` is the decoded JSON (`map[string]any` for an object).

```go
_, err := vs.Search.Query(ctx, "country", vocalstack.SearchParams{})
var apiErr *vocalstack.APIError
if errors.As(err, &apiErr) {
	switch apiErr.Code {
	case "insufficient_credit", "quota_exceeded":
		fmt.Println("billing:", apiErr.Message, apiErr.Details)
	default:
		fmt.Println(apiErr.StatusCode, apiErr.Code, apiErr.Message)
	}
}
```

## More

- The other groups: `vs.Transcriptions` (also `List`, `ListPage`, `Get`,
  `Update`, `Archive`, `Restore`, `Purge`, `ListShareLinks`,
  `CreateShareLink`, `ListScripts`, `Pause`, `Resume`, `Stop`, `Summarize`,
  `Summary`, `Translation`, `Audio`, `Subscribe`, `History`, `Corrections`,
  `ApplyCorrections`, `RequestVoice`), `vs.Corrections` (`Revert`),
  `vs.ShareLinks`, `vs.Speakers` (with `Invite`, `ListInvites`,
  `RenewInvite`, `CancelInvite`), `vs.SpeakerInvites` (the invited person's
  link, no key), `vs.Voices`, `vs.Broadcasts`, `vs.Uploads`, `vs.Tags`,
  `vs.Notion`, `vs.Me` (`Get`), `vs.Billing` (`Get`, `Usage`, ...),
  `vs.Languages`, `vs.Rtmp`, `vs.Events`, `vs.Support` (`CreateTicket`, a
  message to support; `ListTickets`, `GetTicket`, `ReplyTicket`,
  `CloseTicket` to read support's answers and reply), `vs.MetadataFields`
  (`List`, `Create`, `Update`, `Delete`: the workspace's metadata fields;
  `vs.Transcriptions.List(ctx, vocalstack.TranscriptionFilters{Metadata: map[string]string{"preacher": "John Smith"}})`
  filters by them), `vs.Meta`. Each method is its operation's name in the
  OpenAPI document, in PascalCase (`Transcriptions.Create` is
  `POST /v1/transcriptions`).
- `<base>/llms.txt` lists every operation in a form written for agents.
  `<base>/llms-full.txt` adds parameters, auth mode, tier and scopes.
- `<base>/docs` is the interactive reference. `<base>/v1/openapi.json` is
  the OpenAPI document; the SDK's models are generated from it.
