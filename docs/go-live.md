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

`POST /v1/transcriptions/live` (`vs.Transcriptions.CreateLive(ctx, models.CreateLiveTranscription{...})`) with a `Name` and optional `Settings` (`SpokenLanguage`, `SpeakerLabels`, `LatencyMode`…) creates it idle (`state: "idle"`). Nothing is recorded until you start it. Its `Source` can also be a stream the server pulls itself (a YouTube, Twitch or Kick live, an internet radio address), in which case there is no audio for you to send. Or an RTMP encoder (OBS, vMix…): the source URL is the `serverUrl` of `GET /v1/rtmp` (`vs.Rtmp.Status`), and the encoder publishes there with a stream key. An app that drives the encoder (a plugin in it, say) makes a key of its own with `POST /v1/rtmp/keys` (`vs.Rtmp.CreateKey`) rather than taking the account's, which another encoder may be using: every key of the account feeds the same source.

## 2. Put it on a broadcast

`POST /v1/broadcasts` (`vs.Broadcasts.Create`) creates the link (`Code`, and `ShareURL` to hand out; `Access` `private` and a `Password` keep it to the people you give them). `PUT /v1/transcriptions/{id}/broadcasts/{broadcast}` (`vs.Transcriptions.AttachBroadcast`) feeds it from the live transcription. A transcription feeds one broadcast at a time (attaching it to another moves it there), and a broadcast can be fed by several transcriptions. Listeners follow it with the subscribe socket ([Listen](listen.md)).

## 3. Start it

`POST /v1/transcriptions/{id}/start` (`vs.Transcriptions.Start`) starts it and answers with a publish grant (`*models.PublishGrant`): `Transcription` (the same transcription, now `pending`), `SessionID` and `StreamURL`. A transcription runs once: it can be paused and resumed as often as you like, but once stopped it cannot be started again (create a new one). A `409 conflict` with `details.takeover` means another device is sending its audio now; repeat with `models.StartLiveTranscription{Takeover: vocalstack.Bool(true)}` to send it from here instead.

## 4. Publish audio

`vs.Transcriptions.Publish(ctx, grant, vocalstack.PublishOptions{})` connects to `StreamURL` and publishes exactly as on a realtime session ([Stream a microphone](stream-a-microphone.md)): it waits for `session.ready`, then you send raw PCM (`pcm_f32le`, 16 kHz, mono) with `SendAudio` (or `io.Copy`, or `vocalstack.PaceRealtime` for audio you already hold), and read commits back with `Recv`. The difference is that every commit is also stored and fanned out to the transcription's subscribers, translated into the languages they read. A cold machine can take a minute to become ready: give it a long ready deadline (`ConnectOptions.ReadyDeadline` inside `PublishOptions`). The context given to `Publish` bounds the publisher's whole life.

## 5. Pause, resume and stop

Control is HTTP, never a frame on the socket: `Pause` (idempotent), `Resume`, and `Stop`, which is allowed only from paused. Sending `eof` on the publisher socket (`EOF()`) also ends it. A transcription moves `live` ⇄ `paused` → `ended` → `finalized` (its transcript settled); paused and resumed as often as you like, it stays one transcript. Listeners stay connected through `ended`. One left paused longer than `settings.maxPauseS` ends by itself. One live for `settings.maxSilenceS` with nobody speaking (3600 s, an hour, unless set, at most 3600; music, noise and a quiet room count as silence, time paused does not) ends by itself too, with `endReason` `max_silence`.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys. ffmpeg decodes `talk.mp3`; `-re` is not needed, since `PaceRealtime` sends the PCM at its own pace and then calls `EOF()`, which ends the transcription. To end it without `EOF()`, call `vs.Transcriptions.Pause`, then `vs.Transcriptions.Stop`.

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

	tx, err := vs.Transcriptions.CreateLive(ctx, models.CreateLiveTranscription{
		Name:     "Town hall",
		Settings: &models.Settings{SpokenLanguage: vocalstack.String("en")},
	})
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

	pcm, err := exec.Command("ffmpeg", "-loglevel", "error", "-i", "./talk.mp3",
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
