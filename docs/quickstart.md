# Quickstart

> An API key, the SDK, and your first transcript in a dozen lines.

| Endpoint | What it does |
|---|---|
| `POST /v1/transcriptions` | Create a transcription |
| `GET /v1/transcriptions/{id}/job` | Get a job |
| `GET /v1/transcriptions/{id}/transcript` | Get a transcript |

Three steps: create an API key, install the SDK, transcribe a file. The program at the end uploads `talk.mp3` (any mp3, wav, flac, ogg, m4a or mp4 works), waits for its job and prints the transcript.

## 1. Create an API key

Open Developers → API keys and create a key with the **Read** and **Write** permissions. It is shown once: copy it into `VOCALSTACK_API_KEY`. By default a key reaches only what it creates; to read transcriptions made in the dashboard too, pick **Everything on this account** on its **Reach** tab (you can change it later with **Edit key**).

A key is for servers and scripts. The API refuses one sent from a web page or in a URL, so never put it in browser code; a browser streams through a session your server creates (see [Stream a microphone](stream-a-microphone.md)).

## 2. Install the SDK

The Go SDK is one client (`*vocalstack.Client`, made by `vocalstack.New`), grouped by resource: `vs.Transcriptions`, `vs.Broadcasts`, `vs.Realtime` and a few more. It needs Go 1.22 or newer and has one dependency, a WebSocket library. Every call takes a `context.Context` first: it bounds the call, and any wait inside it.

```sh
go get github.com/vocalstack/go-sdk/v2
```

There are SDKs for TypeScript, Python and PHP too, each from its own registry. With HTTP + WebSocket there is nothing to install.

## 3. Transcribe a file

Transcribing a file is asynchronous: the upload answers at once with a transcription and its job, the job runs on the server, and the transcript is read when the job is done. There are no webhooks: `vs.Transcriptions.WaitForJob` polls the job for you (every 2 s by default) and stops when its context ends.

Every transcription is real usage: its audio spends the account's credit at the plan's rate per hour, billed per second with at least the plan's minimum per transcription (`rates.minimumSeconds` on `GET /v1/billing`), and when the credit does not cover a new one the API answers `402 insufficient_credit` ([Errors, retries and limits](errors-and-limits.md)). [Transcribe a file](transcribe-a-file.md) covers the job's states, progress and exports.

## 4. Next

- [Transcribe a link](transcribe-a-link.md): the server fetches a public URL, a YouTube video, or a video on Vimeo, SoundCloud, TikTok, X and other sites.
- [Stream a microphone](stream-a-microphone.md): live audio in, transcript events out, over one WebSocket.
- [Errors, retries and limits](errors-and-limits.md): what to do with a 402, a 429 or a 503.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys.

### `Terminal`

```bash
export VOCALSTACK_API_KEY="<your API key>"
go mod init quickstart
go get github.com/vocalstack/go-sdk/v2
go run .
```

### `main.go`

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

	tx, err := vs.Transcriptions.CreateWithFile(ctx, vocalstack.File{Reader: f}, models.CreateTranscription{})
	if err != nil {
		log.Fatal(err)
	}
	job, err := vs.Transcriptions.WaitForJob(ctx, tx.ID, vocalstack.WaitOptions{})
	if err != nil {
		log.Fatal(err)
	}
	if job.State != models.JobStateDone {
		log.Fatalf("transcription %s", job.State)
	}

	snapshot, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	for _, sentence := range snapshot.Sentences {
		fmt.Println(sentence.Text)
	}
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/quickstart.md. Every guide: [docs/](./).
