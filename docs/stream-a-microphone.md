# Stream a microphone

> Live audio in, transcript events out, over one WebSocket. Drafts replace the live tail; commits append.

| Endpoint | What it does |
|---|---|
| `POST /v1/realtime/sessions` | Create a realtime session |
| `WS /v1/realtime/sessions/{token}/socket` | Connect to the `streamUrl` a realtime session returned (treat it as opaque). |

A realtime session is a signed `streamUrl` and one WebSocket. You send raw audio as it is captured; the server sends the transcript back as it is spoken, a few hundred milliseconds behind. Nothing is stored: the transcript is what the socket sends. To keep it, publish to a live transcription instead ([Go live](go-live.md)).

1. You → VocalStack: `POST /v1/realtime/sessions` (with your API key, on your server)
2. VocalStack → you: `{ sessionId, streamUrl }`
3. You → VocalStack: `open a WebSocket to streamUrl`
4. VocalStack → you: `session.loading … session.ready` (a cold machine warms up first)
5. You → VocalStack: `binary PCM, every ~100 ms`
6. VocalStack → you: `transcript.draft` (replaces the live tail)
7. VocalStack → you: `transcript.committed` (appends a final segment)
8. You → VocalStack: `{"type":"eof"}`
9. VocalStack → you: `session.done` (then the socket closes)

## 1. Create a realtime session

`POST /v1/realtime/sessions` (`vs.Realtime.CreateSession(ctx, models.SessionOptions{...})`) takes the session's options and answers `{ sessionId, streamUrl, expiresAt }`. `streamUrl` carries its own signed token; connect before `expiresAt`. Options worth knowing: `SpokenLanguage` (`en`, or nil to detect it), `Translate` (target languages, such as `[]string{"es"}`), `SpeakerLabels` (`auto`, `on`, `off`) and `LatencyMode` (`auto`, `fast`, `accuracy`).

This call takes an API key, so it belongs on your server. A web page asks your server for a session and connects to the `streamUrl` it gets back: the key never reaches the browser. In one Go program, `vs.Realtime.Connect(ctx, options, vocalstack.ConnectOptions{})` creates the session and connects in one call; `vs.Realtime.ConnectURL(ctx, sessionID, streamURL, "", vocalstack.ConnectOptions{})` connects to one created elsewhere.

## 2. Open the socket

Connect to `streamUrl` as it is, with no header: the token is in the URL. While a machine warms up the server sends `session.loading` heartbeats (`stage`: `download`, then `model`), then `session.ready`. Send audio only after `session.ready`. When every machine is taken, the realtime session waits in line instead of being refused: `session.queued` comes at once and about every 10 s (`position` in line, `waitedS`), and it starts by itself once a machine frees up. Audio sent while it waits is kept (the newest 120 s) and transcribed first. These frames reach `ConnectOptions.OnFrame`, not `Recv`.

`Connect` and `ConnectURL` return at `session.ready` and fail if the server goes quiet for 30 s (`ConnectOptions.ReadyDeadline`, or `vocalstack.WithReadyDeadline` on the client): with no frame at all that is `capacity_exceeded` (every machine is busy), after loading frames `engine_unavailable`. Once ready, a socket that closes before `session.done` (the engine went away mid-stream) makes `Recv` return an `*vocalstack.APIError` with code `engine_lost` (retryable: start again), never a quiet end. A refused upgrade carries the error envelope: `401 invalid_token`, `410 session_expired`, `503 unavailable` (retry after `Retry-After`). The context given to `Connect` bounds the session's whole life: when it ends, the session closes.

## 3. Send audio

Audio goes in as binary frames of raw PCM: 32-bit float little-endian, 16 kHz, mono (`pcm_f32le`). Send it as it is captured, in chunks of about 100 to 250 ms (6,400 to 16,000 bytes), with `session.SendAudio(chunk)`; there is no need to wait for the transcript between chunks. A `*vocalstack.Session` is also an `io.Writer`, so `io.Copy(session, stdout)` feeds it from a pipe in whatever pieces each read returns. The program below reads ffmpeg's output 125 ms at a time instead.

Compressed audio, where `capabilities.audio.codecs` lists `opus` (about 4 KB a second instead of 64): a live stream may send each binary frame as one raw Opus packet of 20 ms, mono, with no container, with `options.audio.encoding: "opus"` on the realtime session or `audio=opus` on a stream URL whose options you do not set (a publish grant's). Every byte count stays in decoded `pcm_f32le` bytes, 1,280 a packet: the resend buffer, `taken=` and `resume_from`, and what `OnAudioLost` reports. The Go SDK does not encode: encode the packets yourself, set `Audio: &models.AudioFormat{Encoding: vocalstack.Ptr(models.AudioEncodingOpus)}` in the session options (or `Opus: true` in `PublishOptions`), and send each packet with one `SendAudio` call. When the server refuses Opus on a new session (`invalid_options`), `Connect` creates the session again without it, and `Publish` uses Opus only when the capabilities list it: `session.Encoding()` says which one the stream uses (`opus` or `pcm_f32le`). Reconnects lose nothing, as with raw audio: the SDK keeps the packets it sent (`resend`) and sends them again from the packet the server names. Raw `pcm_f32le` is always accepted.

You can change `spokenLanguage`, `translate`, `speakerLabels` or `latencyMode` mid-stream with a `session.update` text frame (`session.Update(vocalstack.UpdateParams{...})`); it applies to what follows.

## 4. Read the transcript

Text frames come back as JSON with a `type`; `session.Recv(ctx)` returns each `transcript.*` frame as a `models.ServerFrame` to switch on. Two of them build the transcript, and mixing them up is the most common mistake:

- `transcript.draft` (`*models.TranscriptDraft`) is the **live tail**: the words heard since the last commit, still changing. Each draft is a full replacement. Redraw the tail with it; never append it.
- `transcript.committed` (`*models.TranscriptCommitted`) is **final**: one segment, with word timings, numbered by `seq` (0, 1, 2… gapless). Append it, and drop the draft it covers: the next draft starts where the commit ended.

Around them: `transcript.translated` attaches translations to a committed `seq`; `transcript.amended` corrects a committed segment's text or speaker in place (same `seq`); `transcript.words` streams word timings for the tail. Ignore frame types you do not know: new ones are added without notice.

```text
+0.0s {"type":"session.loading","stage":"model"}
+1.2s {"type":"session.ready"}
+2.0s {"type":"transcript.draft","segments":[{"start":0.0,"text":"Good","speaker":0,"tentative":true}]}
+2.5s {"type":"transcript.draft","segments":[{"start":0.0,"text":"Good morning every","speaker":0,"tentative":true}]}
+3.1s {"type":"transcript.committed","segment":{"seq":0,"start":0.0,"end":1.4,"text":"Good morning, everyone.","speaker":0,"words":[{"start":0.0,"end":0.3,"text":"Good"},{"start":0.3,"end":0.8,"text":"morning,"},{"start":0.8,"end":1.4,"text":"everyone."}]}}
+3.4s {"type":"transcript.translated","seq":0,"translations":{"es":"Buenos días a todos."}}
+3.9s {"type":"transcript.draft","segments":[{"start":1.6,"text":"Thanks for","speaker":0,"tentative":true}]}
+4.6s {"type":"transcript.draft","segments":[{"start":1.6,"text":"Thanks for coming in","speaker":0,"tentative":true}]}
+5.3s {"type":"transcript.committed","segment":{"seq":1,"start":1.6,"end":3.0,"text":"Thanks for coming in today.","speaker":0,"words":[{"start":1.6,"end":1.9,"text":"Thanks"},{"start":1.9,"end":2.1,"text":"for"},{"start":2.1,"end":2.5,"text":"coming"},{"start":2.5,"end":2.6,"text":"in"},{"start":2.6,"end":3.0,"text":"today."}]}}
+5.5s {"type":"transcript.translated","seq":1,"translations":{"es":"Gracias por venir hoy."}}
+5.9s {"type":"session.done","reason":"eof","stats":{"audioS":3.2,"processingS":1.4,"realtimeFactor":2.3}}
```

## 5. Stop

Send `{"type":"eof"}` when the audio ends (`session.EOF()`). The server transcribes what it still holds, sends the last commits, then `session.done` with `reason` (`eof`, `max_duration`, `cancelled`) and `stats` (`audioS`, `processingS`, `realtimeFactor`), and closes: `Recv` then returns `io.EOF`, and `session.DoneReason()` and `session.Stats()` hold what it said. `cancel` (`session.Cancel()`) stops at once and drops the rest. `session.Close()` closes the socket from your side.

A socket closed with 1012 ("restarting": the server restarting for a deploy, or a blip of the proxy in front of it) is to be reconnected with the same `streamUrl`, and the session goes on as the same transcription, with no new minimum; the SDK does it for you, up to three tries in a row, and keeps the audio sent meanwhile. The close reason may carry `taken=<bytes>` (as in `restart;taken=48000`), the number of audio bytes of that socket the server took: a client sends its audio again from that byte on the next socket, sends again the control frames it wrote after that byte, states where its audio starts with `resume_from=<bytes>` added to the `streamUrl`'s query (the same count on the closed socket; larger when it no longer has that byte), and says that it does all this with `resend=<ms>` in that query on every connect, the length in milliseconds of the audio it keeps (`resend=30000`; a client that keeps none must not send it, and under 22 seconds the server treats the client as one that does not resend), and for this the SDK keeps by default the last 30 seconds of audio it sent (about 1.9 MB a session at 16 kHz mono; `ConnectOptions.ResendBuffer` changes it) and reads a file again from that byte instead of keeping it. After a restart close the same `streamUrl` is accepted past `expiresAt`, once, within 90 seconds of the close (for a live transcription, for as long as it waits for its publisher): `expiresAt` bounds only the first connect. A socket that drops with no close frame because the server it was on died is carried on the same way: the same `streamUrl` is accepted once, as soon as that server has started again, or about 45 seconds after it stopped answering when another server takes over (until then a reconnect is answered 503 with `Retry-After`, or gets no answer). The session, and a live transcription behind it, is kept for that reconnect for 90 seconds after the server's last sign of life; the SDK keeps trying for up to about 90 seconds and keeps the audio sent meanwhile, so the transcription goes on from where its last line ended. Any other dropped connection ends the session: to go on, create a new one. A session lasts at most `limits.maxDurationS` (`GET /v1/realtime/capabilities`), and its audio spends the account's credit per second at the plan's live rate, at least the plan's minimum (`rates.minimumSeconds` on `GET /v1/billing`) per session that receives audio; a new session after a drop is a transcription of its own, with its own minimum.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys. It needs `ffmpeg` on PATH: on Linux, use `-f pulse -i default` in place of `-f avfoundation -i :0`. Ctrl-C ends the audio; the program then prints the last lines and exits.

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
	"strings"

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

	created, err := vs.Realtime.CreateSession(ctx, models.SessionOptions{
		SpokenLanguage: vocalstack.String("en"),
		Translate:      []string{"es"},
	})
	if err != nil {
		log.Fatal(err)
	}

	session, err := vs.Realtime.ConnectURL(ctx, created.SessionID, created.StreamURL, "", vocalstack.ConnectOptions{})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	mic := exec.Command("ffmpeg", "-loglevel", "error", "-f", "avfoundation", "-i", ":0",
		"-f", "f32le", "-ac", "1", "-ar", "16000", "-")
	stdout, err := mic.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := mic.Start(); err != nil {
		log.Fatal(err)
	}

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	go func() {
		<-interrupt
		mic.Process.Signal(os.Interrupt)
	}()

	go func() {
		chunk := make([]byte, 8000)
		for {
			n, err := io.ReadFull(stdout, chunk)
			if n > 0 {
				if serr := session.SendAudio(chunk[:n]); serr != nil {
					return
				}
			}
			if err != nil {
				break
			}
		}
		session.EOF()
	}()

	for {
		event, err := session.Recv(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		switch e := event.(type) {
		case *models.TranscriptDraft:
			tail := make([]string, 0, len(e.Segments))
			for _, s := range e.Segments {
				tail = append(tail, s.Text)
			}
			fmt.Printf("\r\x1b[K\x1b[2m%s\x1b[0m", strings.Join(tail, " "))
		case *models.TranscriptCommitted:
			fmt.Printf("\r\x1b[K%s\n", e.Segment.Text)
		case *models.TranscriptTranslated:
			fmt.Printf("  es: %s\n", e.Translations["es"])
		}
	}
	mic.Process.Kill()
	mic.Wait()
	fmt.Printf("done (%s) %+v\n", session.DoneReason(), session.Stats())
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/stream-a-microphone.md. Every guide: [docs/](./).
