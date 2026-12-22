<!-- Generated from https://api.vocalstack.com/docs/guides/transcribe-a-link.md; edits here are overwritten. -->

# Transcribe a link

> The server fetches a public URL, a YouTube video or a post on a video or audio site, then transcribes it like a file. Asynchronous, with a fetch phase first.

| Endpoint | What it does |
|---|---|
| `GET /v1/transcriptions/probe` | Probe a link |
| `POST /v1/transcriptions` | Create a transcription |
| `GET /v1/transcriptions/{id}/job` | Get a job |
| `GET /v1/transcriptions/{id}/transcript` | Get a transcript |

Give the API a link instead of a file and it fetches the media itself: a public `http(s)` address (an mp3, a video, a podcast episode), a YouTube video, or a public video or audio post on Twitch, Facebook, Instagram, Vimeo, Dailymotion, TikTok, X, SoundCloud, Kick, Mixcloud, Bandcamp, LinkedIn, TED, Internet Archive, Streamable, Odysee, Niconico, VK, BitChute, Wistia, Vidyard, Kaltura, JW Player, Pinterest, Bluesky, Google Drive, Spreaker, iHeartRadio, Audioboom, CNN, Bilibili, Douyin, Xiaoyuzhou (小宇宙), Ximalaya (喜马拉雅) or Loom (only its audio is downloaded when the site offers it alone). A file shared by link from Dropbox, OneDrive, Box, WeTransfer, pCloud, MEGA, iCloud, Google Photos or Frame.io, or a Zoom recording, works the same way when anyone with the link can open it. The rest is [Transcribe a file](transcribe-a-file.md): a job to wait on, then the transcript.

## 1. Check the link

`GET /v1/transcriptions/probe` says what a link is before anything is stored: `kind` is `file` (transcribe it here), `live` (a YouTube or Twitch live, an endless radio stream, an HLS playlist with no end) or `unknown`, and `ok` is `false` with a `problem` sentence when the link did not open as media (a web page, an error). For a link from a video or audio site, `siteName` names the site and `title`, `durationS` and `thumbnailUrl` describe it where the site gives them; a private post, or one that needs a sign-in, is `ok: false` with `reason` `forbidden`. The other reasons are `web_page`, `not_found`, `unreachable`, `not_media`, `copy_protected`, `too_long`, `empty`, `meeting` and `site_not_fetched` (the last two with `siteName`), and `unknown`; `viewerOnly` marks a link that likely works only for the person who opened it. A web page is not a recording (`ok: false`), but `media` lists the recordings and live streams found on it, each with its `kind`: create one transcription for each `file` entry. A link to a list on a site VocalStack reads (a podcast's episodes, a playlist) lists its recordings in `media` the same way, 10 at a time: probe again with `nextCursor` as `cursor` for the next ones. A live link never ends, so it is not a file: record it with a live transcription whose source is the link instead ([Go live](go-live.md)).

The probe is optional, and limited to 60 calls a minute. Links to private, loopback or cloud metadata addresses are refused.

## 2. Create the transcription

`POST /v1/transcriptions` with JSON `{ "url": "…" }` (and optional `name` and `settings`, as for a file) answers `201` at once; the server fetches the link afterwards. `vs.transcriptions.createFromUrl(url)` is the same call (`$vs->transcriptions->createFromUrl($url)` in PHP, `CreateFromUrlAsync` in C#, `CreateFromURL` in Go, `create_from_url` in Ruby). An `Idempotency-Key` makes a retried create return the first transcription instead of a second one. A start time in the link (YouTube `t=` or `start=`, Vimeo and media files `#t=`, Twitch `t=`, Dailymotion `start=`) is where the transcription starts, unless you send `startS` or `endS` yourself. A link the API will not fetch is refused with `details.link` saying why: `private` (a private address), `unresolved` (nothing answers at its host) or `invalid` (not readable as a link) with `400 invalid_options`, `off` with `403 forbidden` when links are switched off for the account.

## 3. Wait for the fetch and the transcription

A link job starts in `fetching`, then moves to `transcribing` and `done` (or `failed`, with `error`). While it fetches, `progress.phase` is `fetching` (bytes arriving: `progress.fetchedBytes` of `progress.fetchTotalBytes`, when the other end says) or `extracting` (the audio is being taken out of a video), and `progress.phasePct` is how far that phase is. A long video takes a while to fetch; poll `GET /v1/transcriptions/{id}/job` every few seconds (`vs.transcriptions.waitForJob` does) rather than in a tight loop.

## 4. Read the transcript

`GET /v1/transcriptions/{id}/transcript`, as for a file: `sentences`, `segments` with word timings, `speakers`, and `lang=` for a translation. The transcription keeps the link it came from (`job.source`).

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys.

### `main.go`

```go
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	vocalstack "github.com/vocalstack/go-sdk/v2"
	"github.com/vocalstack/go-sdk/v2/models"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(vocalstack.WithBaseURL("https://api.vocalstack.com"), vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")))
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()
	link := "https://raw.githubusercontent.com/openai/whisper/main/tests/jfk.flac"
	if len(os.Args) > 1 {
		link = os.Args[1]
	}

	probe, err := vs.Transcriptions.Probe(ctx, link, "")
	if err != nil {
		log.Fatal(err)
	}
	if !probe.Ok {
		log.Fatalf("that link did not open: %s", deref(probe.Problem))
	}
	if probe.Kind == models.LinkKindLive {
		log.Fatal("a live link: record it with a live transcription instead")
	}

	tx, err := vs.Transcriptions.CreateFromURL(ctx, link, models.CreateTranscription{Name: vocalstack.String("From a link")}, vocalstack.WithIdempotencyKey(newKey()))
	if err != nil {
		log.Fatal(err)
	}

	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{
		Interval: 3 * time.Second,
		OnProgress: func(j *models.TranscriptionJob) {
			p := j.Progress
			if j.State == models.JobStateFetching {
				phase := "fetching"
				if p.Phase != nil {
					phase = *p.Phase
				}
				fmt.Printf("%s %d%%\n", phase, derefInt(p.PhasePct))
			} else {
				fmt.Printf("%s %d%%\n", j.State, p.Pct)
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	if job.State != models.JobStateDone {
		log.Fatalf("transcription %s: %s", job.State, deref(job.Error))
	}

	snapshot, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	texts := make([]string, 0, len(snapshot.Sentences))
	for _, s := range snapshot.Sentences {
		texts = append(texts, s.Text)
	}
	fmt.Println(strings.Join(texts, " "))
}

func newKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefInt(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/transcribe-a-link.md. Every guide: [docs/](./).
