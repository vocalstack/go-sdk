<!-- Generated from https://api.vocalstack.com/docs/guides/transcribe-a-file.md; edits here are overwritten. -->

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

`POST /v1/transcriptions` takes the file as `multipart/form-data` (`file`, plus an optional `options` part, JSON) and answers `201` with the transcription. Its `id` is what everything that follows is addressed by.

`settings` are optional: `spokenLanguage` (a code such as `en`; absent, the language is detected), `speakerLabels` (`auto` by default: lines are labelled once a second speaker is heard; `on` or `off`). The extras are off unless asked for: `summary` and `title` (the language model's summary and title, read with `GET /v1/transcriptions/{id}/summary`), `summaryTranslations`, and `translationTts` (text-to-speech of translations: each translation language a listener reads is spoken). `translate` lists up to 10 languages every line is translated into as the file is transcribed, kept with the transcript; with `translationTts` on, the finished file is also read aloud in each ([Translation](translation-and-voices.md)). `shareLink: true` beside `settings` makes a public share link to the transcript. A transcription under a minute never gets a summary, a title or voices; one with under two minutes of speech in it gets no summary either, however long it runs (its title is still written); one over five minutes also gets `keyPoints` beside its summary (3 to 7 of the most important points made, one sentence each, in the summary's language) and, when people agreed to do something, `actionItems` (`who`, `what`, and `due` when a date was said), on the transcription and on the summary. Most audio and video files (mp3, wav, flac, ogg, m4a, mp4…) up to the size in `GET /v1/realtime/capabilities` (`limits.maxUploadBytes`) are accepted. A video keeps only its audio unless you send `keepVideo: true` beside `settings` and the plan keeps video (`limits.retentionVideoDays` on `GET /v1/billing` is not 0). A large file, or many at once, can go straight to storage instead of through this call: `POST /v1/uploads` answers with links to PUT its parts to, `POST /v1/uploads/{id}/complete` closes it, and the transcription is then created with `uploadId` in place of the file.

Send an `Idempotency-Key` with the upload. If the API answers `503 unavailable` while it wakes, the SDKs retry a create only when it carries one, and a retry with the same key returns the first answer instead of a second transcription.

## 2. Wait for the job

A job moves `queued` → `transcribing` → `done`, or `failed` with `error` and, when it is machine-readable, `errorCode` (`insufficient_credit`: the file costs more than the account's credit; `usage_cap_reached`: more than the API key's usage cap has left). `POST /v1/transcriptions/{id}/stop` ends one before it is done: its state is then `stopped`, which is not a failure, and what was transcribed until then is kept and billed. A job created with `crop: true` waits in `cropping` until `POST /v1/transcriptions/{id}/job/start` names the part to transcribe. A link job passes through `fetching` first ([Transcribe a link](transcribe-a-link.md)).

There are no webhooks. Read `GET /v1/transcriptions/{id}/job` until the state is `done`, `failed` or `stopped`: `vs.transcriptions.waitForJob` (`wait_for_job` in Python and Ruby, `WaitForJobAsync` in C#, `WaitForJob` in Go) does it every 2 s, and hands each read to `onProgress` (`on_progress` in Python and Ruby, `OnProgress` in C# and Go) with `progress.pct` (0 to 100) and `progress.processedS`, the media seconds done so far; the program prints a line only when the state or the percentage changes. A page that is open anyway can follow the transcription's events socket instead (`WS /v1/transcriptions/{id}/events`, a `job.progress` frame per step).

## 3. Read the transcript

`GET /v1/transcriptions/{id}/transcript` answers with the whole transcript: `sentences` (what to show people, with `speaker`, `start` and `end` in seconds), `segments` (with word timings in `words`) and `speakers`. A line's `speaker` is an index, not a number to show (`-1`: no speaker was told apart): `speakers` gives each one's `number` and `name`, so show the name, or "Speaker" and the `number` when it has none, and show no speaker at all when the snapshot's `speakerLabels` is `off`. Add `lang=es` to read it translated.

## 4. Export it

`GET /v1/transcriptions/{id}/export` returns a file: `format=pdf`, `xlsx`, `srt`, `vtt`, `txt`, `md` or `json`, with `lang=` for a translated one, `speakerLabels=auto|on|off`, `timestamps=paragraph|line|off`, `startS`/`endS` for one part, and `summary=true` to put the summary (and its key points) first. In the SDKs, `vs.transcriptions.export` returns the response; read its bytes (PHP's `$vs->transcriptions->export` returns them as a string).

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
	}, vocalstack.WithIdempotencyKey(newKey())) // makes a retried upload safe
	if err != nil {
		log.Fatal(err)
	}

	last := ""
	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{
		// Called on every read of the job: print it when it changes.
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
		log.Fatalf("transcription %s: %s", job.State, deref(job.Error))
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

	srt, err := vs.Transcriptions.Export(ctx, tx.ID, "srt", vocalstack.ExportParams{}) // the file's bytes
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("talk.srt", srt, 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote talk.srt")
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
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/transcribe-a-file.md. Every guide: [docs/](./).
