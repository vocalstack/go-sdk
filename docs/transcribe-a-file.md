# Transcribe a file

> Upload a file, wait for its job, read the transcript and export it. Asynchronous; nothing to keep open.

| Endpoint | What it does |
|---|---|
| `POST /v1/transcriptions` | Create a transcription |
| `GET /v1/transcriptions/{id}/job` | Get a job |
| `GET /v1/transcriptions/{id}/transcript` | Get a transcript |
| `GET /v1/transcriptions/{id}/export` | Export a transcription |

A file transcription is stored: it is listed under Transcriptions, can be shared and exported, and its transcript can be read any time later. The work is asynchronous. The upload answers at once; the server transcribes at full speed (much faster than the audio plays) while you wait on its job: upload, then read the job until it is `done`, then read the transcript.

To transcribe without storing anything, stream the file through a realtime session instead ([Stream a file at full speed](stream-a-file.md)).

## 1. Upload the file

`POST /v1/transcriptions` takes the file as `multipart/form-data` (`file`, plus an optional `options` part, JSON) and answers `201` with the transcription. Its `id` is what everything that follows is addressed by. In Go, `vs.Transcriptions.CreateWithFile(ctx, vocalstack.File{Reader: f}, options)` sends it: `File` takes any `io.Reader`, with an optional `Name` and `Type`, and `options` is a `models.CreateTranscription`.

`Settings` (a `*models.SettingsPatch`) are optional: `SpokenLanguage` (a code such as `en`; absent, the language is detected), `SpeakerLabels` (`auto` by default: lines are labelled once a second speaker is heard; `on` or `off`). The extras are off unless asked for: `Summary` and `Title` (the language model's summary and title, read with `GET /v1/transcriptions/{id}/summary`), `SummaryTranslations`, and `TranslationTTS` (text-to-speech of translations: each translation language a listener reads is spoken). `Translate` lists up to 10 languages every line is translated into as the file is transcribed, kept with the transcript; with `TranslationTTS` on, the finished file is also read aloud in each ([Translation](translation-and-voices.md)). `ShareLink: vocalstack.Bool(true)` beside `Settings` makes a public share link to the transcript. A transcription under a minute never gets a summary, a title or voices; one over five minutes also gets `keyPoints` beside its summary (3 to 7 of the most important points made, one sentence each, in the summary's language), on the transcription and on the summary. Most audio and video files (mp3, wav, flac, ogg, m4a, mp4…) up to the size in `GET /v1/realtime/capabilities` (`limits.maxUploadBytes`) are accepted; a video keeps only its audio.

Send an `Idempotency-Key` with the upload (`vocalstack.WithIdempotencyKey(key)` as the last argument). If the API answers `503 unavailable` while it wakes, the SDK retries a create only when it carries one, and a retry with the same key returns the first answer instead of a second transcription. A retried upload reads the file again, so give a reader that can seek (an `*os.File`); a reader that cannot is never retried.

## 2. Wait for the job

A job moves `queued` → `transcribing` → `done`, or `failed` with `Error` and, when it is machine-readable, `ErrorCode` (`insufficient_credit`: the file costs more than the account's credit). A link job passes through `fetching` first ([Transcribe a link](transcribe-a-link.md)).

There are no webhooks. Read `GET /v1/transcriptions/{id}/job` until the state is `done` or `failed`: `vs.Transcriptions.WaitForJob` does it every 2 s (`WaitOptions.Interval`), and hands each read to `WaitOptions.OnProgress` with `Progress.Pct` (0 to 100) and `Progress.ProcessedS`, the media seconds done so far; the program prints a line only when the state or the percentage changes. It returns when the job settles, and with `ctx.Err()` when its context ends first: use `context.WithTimeout` to wait no longer than you want. A page that is open anyway can follow the transcription's events socket instead (`WS /v1/transcriptions/{id}/events`, `vs.Transcriptions.Events`, a `job.progress` frame per step).

## 3. Read the transcript

`GET /v1/transcriptions/{id}/transcript` (`vs.Transcriptions.Transcript`) answers with the whole transcript: `Sentences` (what to show people, with `Speaker`, `Start` and `End` in seconds), `Segments` (with word timings in `Words`) and `Speakers`. Speakers are numbered from 0; `-1` means speaker labels were off. Add `Lang: "es"` in `TranscriptParams` to read it translated.

## 4. Export it

`GET /v1/transcriptions/{id}/export` returns a file: format `pdf`, `xlsx`, `srt`, `vtt`, `txt`, `md` or `json`, with `lang` for a translated one, `speakerLabels=auto|on|off`, `timestamps=paragraph|line|off`, `startS`/`endS` for one part, and `summary=true` to put the summary (and its key points) first. In Go, `vs.Transcriptions.Export(ctx, id, "srt", vocalstack.ExportParams{...})` returns the file's bytes; `ExportParams` has `Lang`, `SpeakerLabels`, `Timestamps`, `StartS`, `EndS` and `Summary`.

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

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(vocalstack.WithBaseURL("https://api.vocalstack.com"), vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")))
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	f, err := os.Open("./talk.mp3")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	tx, err := vs.Transcriptions.CreateWithFile(ctx, vocalstack.File{Reader: f}, models.CreateTranscription{
		Name: vocalstack.String("Talk"),
		Settings: &models.SettingsPatch{
			SpokenLanguage: vocalstack.String("en"),
			SpeakerLabels:  vocalstack.Ptr(models.SpeakerLabelsOn),
		},
	}, vocalstack.WithIdempotencyKey(newKey()))
	if err != nil {
		log.Fatal(err)
	}

	last := ""
	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{
		OnProgress: func(j *models.TranscriptionJob) {
			line := fmt.Sprintf("%s %d%%", j.State, j.Progress.Pct)
			if line != last {
				last = line
				fmt.Println(line)
			}
		},
	})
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
	for _, s := range snapshot.Sentences {
		if s.Speaker >= 0 {
			fmt.Printf("[speaker %d] %s\n", s.Speaker, s.Text)
		} else {
			fmt.Println(s.Text)
		}
	}

	srt, err := vs.Transcriptions.Export(ctx, tx.ID, "srt", vocalstack.ExportParams{})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("talk.srt", srt, 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote talk.srt")
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/transcribe-a-file.md. Every guide: [docs/](./).
