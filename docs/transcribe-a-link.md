# Transcribe a link

> The server fetches a public URL, a YouTube video or a post on a video or audio site, then transcribes it like a file. Asynchronous, with a fetch phase first.

| Endpoint | What it does |
|---|---|
| `GET /v1/transcriptions/probe` | Probe a link |
| `POST /v1/transcriptions` | Create a transcription |
| `GET /v1/transcriptions/{id}/job` | Get a job |
| `GET /v1/transcriptions/{id}/transcript` | Get a transcript |

Give the API a link instead of a file and it fetches the media itself: a public `http(s)` address (an mp3, a video, a podcast episode), a YouTube video, or a public video or audio post on Twitch, Facebook, Instagram, Vimeo, Dailymotion, TikTok, X, SoundCloud, Kick, Mixcloud, Bandcamp, LinkedIn, TED, Internet Archive, Streamable, Odysee, Niconico, VK, BitChute, Wistia, Vidyard, Kaltura, JW Player, Pinterest, Bluesky, Google Drive, Spreaker, iHeartRadio, Audioboom, CNN or Loom (only its audio is downloaded when the site offers it alone). The rest is [Transcribe a file](transcribe-a-file.md): a job to wait on, then the transcript.

## 1. Check the link

`GET /v1/transcriptions/probe` (`vs.Transcriptions.Probe(ctx, url, "")`) says what a link is before anything is stored: `Kind` is `file` (transcribe it here), `live` (a YouTube or Twitch live, an endless radio stream, an HLS playlist with no end) or `unknown`, and `Ok` is `false` with a `Problem` sentence when the link did not open as media (a web page, an error). For a link from a video or audio site, `SiteName` names the site and `Title`, `DurationS` and `ThumbnailURL` describe it where the site gives them; a private post, or one that needs a sign-in, is `Ok: false` with `Reason` `forbidden`. A live link never ends, so it is not a file: record it with a live transcription whose source is the link instead ([Go live](go-live.md)).

The probe is optional, and limited to 60 calls a minute. Links to private, loopback or cloud metadata addresses are refused.

## 2. Create the transcription

`POST /v1/transcriptions` with JSON `{ "url": "…" }` (and optional `name` and `settings`, as for a file) answers `201` at once; the server fetches the link afterwards. `vs.Transcriptions.CreateFromURL(ctx, url, models.CreateTranscription{...})` is the same call as `vs.Transcriptions.Create` with `URL` set. An idempotency key (`vocalstack.WithIdempotencyKey(key)`) makes a retried create return the first transcription instead of a second one.

## 3. Wait for the fetch and the transcription

A link job starts in `fetching`, then moves to `transcribing` and `done` (or `failed`, with `Error`). While it fetches, `Progress.Phase` is `fetching` (bytes arriving: `Progress.FetchedBytes` of `Progress.FetchTotalBytes`, when the other end says) or `extracting` (the audio is being taken out of a video), and `Progress.PhasePct` is how far that phase is. A long video takes a while to fetch; poll `GET /v1/transcriptions/{id}/job` every few seconds (`vs.Transcriptions.WaitForJob` does, every `WaitOptions.Interval`) rather than in a tight loop.

## 4. Read the transcript

`GET /v1/transcriptions/{id}/transcript`, as for a file: `Sentences`, `Segments` with word timings, `Speakers`, and `Lang` for a translation. The transcription keeps the link it came from (`job.Source`).

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys.

### `main.go`

```go
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	vocalstack "github.com/vocalstack/go-sdk/v2"
	"github.com/vocalstack/go-sdk/v2/models"
)

func newKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func show(job *models.TranscriptionJob) {
	p := job.Progress
	if job.State == models.JobStateFetching {
		phase, pct := "fetching", int64(0)
		if p.Phase != nil {
			phase = *p.Phase
		}
		if p.PhasePct != nil {
			pct = *p.PhasePct
		}
		fmt.Printf("%s %d%%\n", phase, pct)
		return
	}
	fmt.Printf("%s %d%%\n", job.State, p.Pct)
}

func main() {
	link := "https://raw.githubusercontent.com/openai/whisper/main/tests/jfk.flac"
	if len(os.Args) > 1 {
		link = os.Args[1]
	}

	ctx := context.Background()
	vs, err := vocalstack.New(vocalstack.WithBaseURL("https://api.vocalstack.com"), vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")))
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	probe, err := vs.Transcriptions.Probe(ctx, link, "")
	if err != nil {
		log.Fatal(err)
	}
	if !probe.Ok {
		problem := ""
		if probe.Problem != nil {
			problem = *probe.Problem
		}
		log.Fatalf("that link did not open: %s", problem)
	}
	if probe.Kind == models.LinkKindLive {
		log.Fatal("a live link: record it with a live transcription instead")
	}

	tx, err := vs.Transcriptions.CreateFromURL(ctx, link, models.CreateTranscription{
		Name: vocalstack.String("From a link"),
	}, vocalstack.WithIdempotencyKey(newKey()))
	if err != nil {
		log.Fatal(err)
	}

	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{Interval: 3 * time.Second, OnProgress: show})
	if err != nil {
		log.Fatal(err)
	}
	if job.State != models.JobStateDone {
		if job.Error != nil {
			log.Fatalf("transcription %s: %s", job.State, *job.Error)
		}
		log.Fatalf("transcription %s", job.State)
	}

	snapshot, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	lines := make([]string, 0, len(snapshot.Sentences))
	for _, s := range snapshot.Sentences {
		lines = append(lines, s.Text)
	}
	fmt.Println(strings.Join(lines, " "))
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/transcribe-a-link.md. Every guide: [docs/](./).
