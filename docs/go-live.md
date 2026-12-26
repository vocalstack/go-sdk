<!-- Generated from https://api.vocalstack.com/docs/guides/go-live.md; edits here are overwritten. -->

# Go live

> Publish live audio to a stored transcription, and put it on a broadcast link listeners open. Control is HTTP; audio is one WebSocket.

| Endpoint | What it does |
|---|---|
| `POST /v1/transcriptions/live` | Create a live transcription |
| `POST /v1/broadcasts` | Create a broadcast |
| `PUT /v1/transcriptions/{id}/broadcasts/{broadcast}` | Attach a broadcast |
| `POST /v1/transcriptions/{id}/start` | Start a live transcription |
| `POST /v1/transcriptions/{id}/pause` | Pause a transcription |
| `POST /v1/transcriptions/{id}/resume` | Resume a transcription |
| `POST /v1/transcriptions/{id}/stop` | Stop a transcription |
| `WS /v1/realtime/sessions/{token}/socket` | Connect to the `streamUrl` a realtime session returned (treat it as opaque). |

A realtime session is gone when its socket closes. To keep what is said, and let other people follow it as it happens, publish to a **live transcription**: it is stored as it is spoken, listed under Transcriptions, and can be read, translated, exported and shared afterwards. A **broadcast** is the link listeners open (`code`, `shareUrl`); it is fed by the live transcriptions attached to it. The order: create the live transcription, optionally put it on a broadcast, start it, publish audio to its `streamUrl`, and control it over HTTP.

## 1. Create a live transcription

`POST /v1/transcriptions/live` with a `name` and optional `settings` (`spokenLanguage`, `speakerLabels`, `latencyMode`…) creates it idle (`state: "idle"`). Nothing is recorded until you start it. Its `source` can also be a stream the server pulls itself (a YouTube, Twitch or Kick live, an internet radio address), in which case there is no audio for you to send. Or an RTMP encoder (OBS, vMix…): the `source.url` is the `serverUrl` of `GET /v1/rtmp`, and the encoder publishes there with a stream key. An app that drives the encoder (a plugin in it, say) makes a key of its own with `POST /v1/rtmp/keys` rather than taking the account's, which another encoder may be using: every key of the account feeds the same source.

## 2. Put it on a broadcast

`POST /v1/broadcasts` creates the link (`code`, and `shareUrl` to hand out; `access: "private"` and a `password` keep it to the people you give them). `PUT /v1/transcriptions/{id}/broadcasts/{broadcast}` feeds it from the live transcription. A transcription feeds one broadcast at a time (attaching it to another moves it there), and a broadcast can be fed by several transcriptions. Listeners follow it with the subscribe socket ([Listen](listen.md)).

## 3. Start it

`POST /v1/transcriptions/{id}/start` starts it and answers with a publish grant (starting, pausing, resuming and stopping need the key's **Stream audio** permission, the scope `recordings:publish`, beside **Write** for the creates above; without it they answer `403 forbidden`): `transcription` (the same transcription, now `pending`), `sessionId` and `streamUrl`. A transcription runs once: it can be paused and resumed as often as you like, but once stopped it cannot be started again (create a new one). A `409 conflict` with `details.takeover` means another device is sending its audio now; repeat with `{ "takeover": true }` to send it from here instead. For a transcription that is already started, `POST /v1/transcriptions/{id}/publish-token` gives a new grant, to send its audio again after a lost connection or from another device.

## 4. Publish audio

Connect to `streamUrl` and publish exactly as on a realtime session ([Stream a microphone](stream-a-microphone.md)): wait for `session.ready`, send raw PCM (`pcm_f32le`, 16 kHz, mono) as binary frames, and read commits back. The difference is that every commit is also stored and fanned out to the transcription's subscribers, translated into the languages they read. A cold machine can take a minute to become ready: give `connect` a long ready deadline (`readyDeadlineMs`; `ready_deadline_s` in Python and Ruby; `readyDeadline` in seconds in PHP and Swift, as a `Duration` in Java, a `TimeSpan` in C#, a `time.Duration` in Go).

## 5. Pause, resume and stop

Control is HTTP, never a frame on the socket: `pause` (idempotent), `resume`, and `stop`, which is allowed only from paused. Sending `eof` on the publisher socket also ends it. A transcription moves `live` ⇄ `paused` → `ended` → `finalized` (its transcript settled); paused and resumed as often as you like, it stays one transcript. Listeners stay connected through `ended`. One left paused longer than `settings.maxPauseS` ends by itself. One live for `settings.maxSilenceS` with nobody speaking (3600 s, an hour, unless set, at most 3600; music, noise and a quiet room count as silence, time paused does not) ends by itself too, with `endReason` `max_silence`. With `settings.silenceAutoPauseS` (120 s or more, and not longer than `maxSilenceS`) it is paused after that much silence instead of ended.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys.

### `main.go`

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
	"os/signal"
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

	tx, err := vs.Transcriptions.CreateLive(ctx, models.CreateLiveTranscription{Name: "Town hall", Settings: &models.Settings{SpokenLanguage: vocalstack.String("en")}})
	if err != nil {
		log.Fatal(err)
	}

	broadcast, err := vs.Broadcasts.Create(ctx, models.CreateBroadcast{Name: "Town hall"})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := vs.Transcriptions.AttachBroadcast(ctx, tx.ID, broadcast.ID); err != nil {
		log.Fatal(err)
	}
	fmt.Println("listeners open", broadcast.ShareURL)

	grant, err := vs.Transcriptions.Start(ctx, tx.ID, models.StartLiveTranscription{})
	if err != nil {
		log.Fatal(err)
	}

	stream, err := vs.Transcriptions.Publish(ctx, grant, vocalstack.PublishOptions{
		ConnectOptions: vocalstack.ConnectOptions{ReadyDeadline: 3 * time.Minute}, // a cold machine can take a while
	})
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()
	// -re reads the file at its own pace, as a microphone would arrive. For a
	// microphone: -f avfoundation -i :0 (macOS), -f pulse -i default (Linux).
	ffmpeg := exec.Command("ffmpeg", "-loglevel", "error", "-re", "-i", "./talk.mp3", "-f", "f32le", "-ac", "1", "-ar", "16000", "-")
	pcm, err := ffmpeg.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := ffmpeg.Start(); err != nil {
		log.Fatal(err)
	}

	// eof ends the transcription when the audio does; pause, resume and stop are HTTP.
	go func() {
		io.Copy(stream, pcm)
		stream.EOF()
	}()
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	go func() {
		<-interrupt
		ffmpeg.Process.Kill()
		if _, err := vs.Transcriptions.Pause(ctx, tx.ID); err != nil {
			log.Println(err)
		}
		if _, err := vs.Transcriptions.Stop(ctx, tx.ID, ""); err != nil { // only from paused
			log.Println(err)
		}
	}()

	for {
		ev, err := stream.Recv(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		if c, ok := ev.(*models.TranscriptCommitted); ok {
			fmt.Printf("#%d %s\n", c.Segment.Seq, c.Segment.Text)
		}
	}

	ended, err := vs.Transcriptions.Get(ctx, tx.ID, vocalstack.Access{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("ended:", ended.State)
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/go-live.md. Every guide: [docs/](./).
