<!-- Generated from https://api.vocalstack.com/docs/guides/stream-a-microphone.md; edits here are overwritten. -->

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

`POST /v1/realtime/sessions` takes the session's options and answers `{ sessionId, streamUrl, expiresAt }`. `streamUrl` carries its own signed token; connect before `expiresAt`. Options worth knowing: `spokenLanguage` (`en`, or absent to detect it), `translate` (target languages, such as `["es"]`), `speakerLabels` (`auto`, `on`, `off`) and `latencyMode` (`auto`, `fast`, `accuracy`).

This call takes an API key, so it belongs on your server. A web page asks your server for a session and connects to the `streamUrl` it gets back: the key never reaches the browser (the TypeScript tab's `browser.ts`).

## 2. Open the socket

Connect to `streamUrl` as it is, with no header: the token is in the URL. While a machine warms up the server sends `session.loading` heartbeats (`stage`: `download`, then `model`), then `session.ready`. Send audio only after `session.ready`. When every machine is taken, the realtime session waits in line instead of being refused: `session.queued` comes at once and about every 10 s (`position` in line, `waitedS`), and it starts by itself once a machine frees up. Audio sent while it waits is kept (the newest 120 s) and transcribed first.

The SDKs' `connect` resolves at `session.ready` and fails if the server goes quiet for 30 s (`readyDeadlineMs`; `readyDeadline` in Java, C#, Go and Swift, `ready_deadline_s` in Python and Ruby): with no frame at all that is `capacity_exceeded` (every machine is busy), after loading frames `engine_unavailable`. Once ready, a socket that closes before `session.done` (the engine went away mid-stream) ends the iteration with `engine_lost` (retryable: start again), never a quiet end. A refused upgrade carries the error envelope: `401 invalid_token`, `410 session_expired`, `503 unavailable` (retry after `Retry-After`).

## 3. Send audio

Audio goes in as binary frames of raw PCM: 32-bit float little-endian, 16 kHz, mono (`pcm_f32le`). Send it as it is captured, in chunks of about 100 to 250 ms (6,400 to 16,000 bytes); there is no need to wait for the transcript between chunks. In a browser, `streamMicrophone` (`@vocalstack/js-sdk/mic`) asks for the microphone, resamples to 16 kHz, sends the chunks and the `clock` frames that let the server mark gaps when a tab is throttled. On iPhone, iPad and Mac, the Swift SDK's `VocalStackMic` module does the same: `Microphone()` captures, resamples to 16 kHz and streams into a session.

Compressed audio, where `capabilities.audio.codecs` lists `opus` (about 4 KB a second instead of 64): a live stream may send each binary frame as one raw Opus packet of 20 ms, mono, with no container, with `options.audio.encoding: "opus"` on the realtime session or `audio=opus` on a stream URL whose options you do not set (a publish grant's). Every byte count stays in decoded `pcm_f32le` bytes, 1,280 a packet: the resend buffer, `taken=` and `resume_from`, and what `onAudioLost` reports. In a browser with WebCodecs the TypeScript SDK encodes for you: pass `audio: 'opus'` to `transcriptions.publish` or `RealtimeSession.connect` (or `audio: { encoding: 'opus' }` in the session options) and keep calling `sendAudio` with 16 kHz `Float32Array` chunks; `session.encoding` says which one the stream uses, and it stays `pcm_f32le` where the runtime (no WebCodecs, as in Node) or the server cannot. To send packets you encode yourself, pass `Uint8Array` packets with `audio: 'opus'` in the connect options; the other SDKs take such packets too (`opus=True` in Python, `opus: true` in PHP, `opus(true)` in Java, `Opus` in C#). Reconnects lose nothing, as with raw audio: the SDKs keep the packets they sent (`resend`) and send them again from the packet the server names. If a browser stops the encoder (it can in a background tab), the TypeScript SDK goes on with raw audio on the same socket (`audio.format` frame) and calls `onRawAudio`; no audio is lost. Raw `pcm_f32le` is always accepted.

You can change `spokenLanguage`, `translate`, `speakerLabels` or `latencyMode` mid-stream with a `session.update` text frame (`session.update(…)` in the SDKs); it applies to what follows.

## 4. Read the transcript

Text frames come back as JSON with a `type`. Two of them build the transcript, and mixing them up is the most common mistake:

- `transcript.draft` is the **live tail**: the words heard since the last commit, still changing. Each draft is a full replacement. Redraw the tail with it; never append it.
- `transcript.committed` is **final**: one segment, with word timings, numbered by `seq` (0, 1, 2… gapless). Append it, and drop the draft it covers: the next draft starts where the commit ended.

Around them: `transcript.translated` attaches translations to a committed `seq`; `transcript.amended` corrects a committed segment's text or speaker in place (same `seq`); `transcript.words` streams word timings for the tail. Two frames take text back: `transcript.held` marks a stretch whose text is held while the server checks which language is spoken there (show a placeholder), and `transcript.retracted` names committed `seqs` to drop because that stretch is being transcribed again; its new rows follow. `transcript.speakerNumbers` lists every speaker's display `number` and `name`: show those, never a number worked out from the raw `speaker` index. Ignore frame types you do not know: new ones are added without notice.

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

Send `{"type":"eof"}` when the audio ends (`session.eof()` in the SDKs). The server transcribes what it still holds, sends the last commits, then `session.done` with `reason` (`eof`, `max_duration`, `cancelled`, or `max_silence` on a live transcription that ended because nobody spoke) and `stats` (`audioS`, `processingS`, `realtimeFactor`), and closes. `cancel` stops at once and drops the rest.

A socket closed with 1012 ("restarting": the server restarting for a deploy, or a blip of the proxy in front of it) is to be reconnected with the same `streamUrl`, and the session goes on as the same transcription, with no new minimum; the SDKs do it for you, up to three tries in a row, and keep the audio sent meanwhile. The close reason may carry `taken=<bytes>` (as in `restart;taken=48000`), the number of audio bytes of that socket the server took: a client sends its audio again from that byte on the next socket, sends again the control frames it wrote after that byte, states where its audio starts with `resume_from=<bytes>` added to the `streamUrl`'s query (the same count on the closed socket; larger when it no longer has that byte), and says that it does all this with `resend=<ms>` in that query on every connect, the length in milliseconds of the audio it keeps (`resend=30000`; a client that keeps none must not send it, and under 22 seconds the server treats the client as one that does not resend), and for this the SDKs keep by default the last 30 seconds of audio they sent (about 1.9 MB a session at 16 kHz mono) and read a file again from that byte instead of keeping it. After a restart close the same `streamUrl` is accepted past `expiresAt`, once, within 90 seconds of the close (for a live transcription, for as long as it waits for its publisher): `expiresAt` bounds only the first connect. A socket that drops with no close frame because the server it was on died is carried on the same way: the same `streamUrl` is accepted once, as soon as that server has started again, or about 45 seconds after it stopped answering when another server takes over (until then a reconnect is answered 503 with `Retry-After`, or gets no answer). The session, and a live transcription behind it, is kept for that reconnect for 90 seconds after the server's last sign of life; the SDKs keep trying for about 75 seconds and keep the audio sent meanwhile, so the transcription goes on from where its last line ended. Any other dropped connection ends the session: to go on, create a new one. A session lasts at most `limits.maxDurationS` (`GET /v1/realtime/capabilities`), and its audio spends the account's credit per second at the plan's live rate, at least the plan's minimum (`rates.minimumSeconds` on `GET /v1/billing`) per session that receives audio. A new session is a transcription of its own, with its own minimum, except after a drop: a session that starts within 60 seconds of the last audio of one whose connection was lost (it sent no `eof` and no `cancel`) goes on under that one's minimum, as long as their audio does not overlap and they fall on the same UTC day.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys.

### `main.go`

```go
// Go: ffmpeg captures the microphone, the SDK streams it.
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

	created, err := vs.Realtime.CreateSession(ctx, models.SessionOptions{SpokenLanguage: vocalstack.String("en"), Translate: []string{"es"}})
	if err != nil {
		log.Fatal(err)
	}

	session, err := vs.Realtime.ConnectURL(ctx, created.SessionID, created.StreamURL, "", vocalstack.ConnectOptions{
		OnFrame: func(f models.ServerFrame) {
			if l, ok := f.(*models.SessionLoading); ok {
				fmt.Fprintf(os.Stderr, "warming up (%s)…\n", l.Stage)
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	// Raw PCM: f32le, 16 kHz, mono. macOS: -f avfoundation -i :0, Linux: -f pulse -i default.
	mic := exec.Command("ffmpeg", "-loglevel", "error", "-f", "avfoundation", "-i", ":0", "-f", "f32le", "-ac", "1", "-ar", "16000", "-")
	stdout, err := mic.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := mic.Start(); err != nil {
		log.Fatal(err)
	}
	go func() {
		io.Copy(session, stdout)
		session.EOF() // the server flushes, then sends session.done
	}()
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	go func() {
		<-interrupt
		mic.Process.Kill() // Ctrl-C ends the audio
	}()

	for {
		ev, err := session.Recv(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		switch e := ev.(type) {
		case *models.TranscriptDraft:
			// The live tail: replace it, never append it.
			texts := make([]string, 0, len(e.Segments))
			for _, s := range e.Segments {
				texts = append(texts, s.Text)
			}
			fmt.Printf("\r\x1b[K\x1b[2m%s\x1b[0m", strings.Join(texts, " "))
		case *models.TranscriptCommitted:
			// Final: append it (seq 0, 1, 2…), and the tail it covers is gone.
			fmt.Printf("\r\x1b[K%s\n", e.Segment.Text)
		case *models.TranscriptTranslated:
			fmt.Printf("  es: %s\n", e.Translations["es"])
		}
	}

	fmt.Printf("done (%s) %+v\n", session.DoneReason(), session.Stats())
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/stream-a-microphone.md. Every guide: [docs/](./).
