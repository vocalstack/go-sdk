# Listen

> Follow a transcription as it happens, in any language: subscribe, catch up from a snapshot, then apply live frames in order.

| Endpoint | What it does |
|---|---|
| `GET /v1/transcriptions/{id}/transcript` | Get a transcript |
| `GET /v1/transcriptions/{id}` | Get a transcription |
| `WS /v1/transcriptions/{id}/subscribe` | Follow a recording: first frame `subscribe.ready {lastSeq}`, then `GET /v1/transcriptions/{id}/transcript` and discard buffered frames with `seq <= lastSeq`. |

Anyone allowed to read a transcription can follow it live over its subscribe socket: the owner with an API key, a reader with a share link's code, anyone at all on a public broadcast. The socket sends what changes from the moment it opens; what was said before is read once, from a snapshot. Getting the two to meet without a gap or a duplicate is the whole trick, and the cursor makes it exact. In Go, `vs.Transcriptions.Subscribe` does all of it for you.

## 1. Find the transcription

Subscribing takes a transcription id. The owner has it already: the transcription's `ID` (the publish grant's `Transcription.ID` is the same), or a broadcast's `CurrentTranscription.TranscriptionID`. Each press of Record on a broadcast makes a new transcription, so a screen waiting for a broadcast to go live opens its events socket (`vs.Broadcasts.Events(ctx, id, vocalstack.Access{})`, or `vs.Transcriptions.Events` for one transcription) and gets `transcription.started` (`*models.TranscriptionStarted`) with the `TranscriptionID` the moment it does. An events socket that falls behind (it reads frames more slowly than they are sent) is closed with code 4004 (`*vocalstack.CloseError` from `Recv`): reconnect. On open it sends the current `transcription.started` when a transcription is live and nothing else again, so a `transcription.ended` sent meanwhile is missed: read the transcription (`vs.Transcriptions.Get`) or, as its owner, the broadcast once after reconnecting.

## 2. Subscribe

`vs.Transcriptions.Subscribe(ctx, id, vocalstack.SubscribeParams{...})` opens `WS /v1/transcriptions/{id}/subscribe`. The owner's client sends its API key as `Authorization: Bearer …` (never in the URL); a share link's reader sets `Access: vocalstack.Access{ShareCode: "…"}` and `AsListener: true`; a public broadcast's listener sets only `AsListener: true`, which sends no key. `Lang: "es"` reads it translated (through a share link, the link must allow translation), and VocalStack picks the voice that speaks it ([Live translation and spoken translations](translation-and-voices.md)). The first frame is `subscribe.ready`: the transcription's `state` and `lastSeq`, the cursor the live sequence is at. `Subscribe` waits for it, reads the snapshot, and returns a `*vocalstack.Subscription`. Its context bounds only that opening; the subscription then lives until you `Close` it or the socket closes.

## 3. Catch up

Read `GET /v1/transcriptions/{id}/transcript` (same `lang`, same credential): every sentence and segment up to the snapshot's own `lastSeq`. Every durable frame on the socket carries a `cursor`, gapless per transcription; skip the frames whose `cursor` is at or below the snapshot's `lastSeq` (they are in it already) and apply the rest in order. A listener gets a `noop` frame in place of one withheld from it, so the cursor never skips. If it does jump (a dropped frame, `subscribe.gap`), read the transcript again with `after=<cursor>` and carry on from its `lastSeq`.

The `Subscription` does all of this. `Recv(ctx)` hands over `SubscriptionEvent`s in order: first a `SubscriptionSnapshot` (`Snapshot`, `Reason` `initial`), then a `SubscriptionFrame` for each live frame (`Frame`, and `Seq`, its cursor), with the duplicates and `noop` frames left out. On a gap it holds the frames that arrive, reads what was missed, and sends a `SubscriptionSnapshot` with `Reason` `gap` (only what changed after the cursor) before the held frames. When that read fails (a rate limit, a network blip) it asks again, waiting 1, 2, 4 and up to 30 seconds between tries, or as long as a rate limit asks (`SubscribeParams.CatchUp` changes the waits). If the transcript still cannot be read after a minute, or the answer is a refusal, the subscription ends with a `SubscriptionClosed` event whose `Reason` is `catch-up failed` (`vocalstack.CatchUpFailed`): subscribe again to start from a fresh snapshot. `Snapshot()` is the transcript so far, gaps merged, and `Cursor()` the last cursor applied. To come back after any dropped subscription without reading the whole transcript again, pass the old subscription's cursor as `Since` (`vocalstack.SubscribeParams{Since: vocalstack.Int64(sub.Cursor())}`): its first snapshot is then only what changed after that cursor, merged like a gap. A subscriber that falls behind (it reads frames more slowly than they are sent) is closed with code 4004: subscribe again and come back from the last cursor you applied, the same way.

```text
+0.0s {"type":"subscribe.ready","transcriptionId":"5c0d…","lastSeq":41,"state":"live","instance":"api-1"}
+0.2s {"type":"(snapshot)","lastSeq":42,"text":"Good morning, everyone. Thanks for coming in today."}
+0.6s {"type":"transcript.committed","cursor":42,"seq":42,"segment":{"seq":17,"start":5.1,"end":6.0,"text":"Thanks for coming in today.","speaker":0,"words":[]}}
+1.9s {"type":"transcript.committed","cursor":43,"seq":43,"segment":{"seq":18,"start":6.4,"end":8.2,"text":"Let us start with the budget.","speaker":0,"words":[]}}
+2.2s {"type":"transcript.translated","cursor":44,"seq":18,"translations":{"es":"Empecemos por el presupuesto."}}
+3.0s {"type":"noop","cursor":45,"seq":45}
+4.4s {"type":"recording.state","cursor":46,"seq":46,"transcriptionId":"5c0d…","state":"paused"}
```

## 4. Follow it live

From there, frames arrive as the transcription goes: `transcript.committed` appends a segment (a subscriber gets no drafts), `transcript.sentence` replaces a whole sentence by `sentenceId`, `transcript.translated` fills a segment's translations, `transcript.amended` (the engine) and `transcript.corrected` (a person) rewrite one in place, and `recording.state` (`*models.RecordingStateFrame`) says `live`, `paused`, `ended`, `finalized`. Change language without reopening: `sub.SetLanguage("fr")` sends `{"type":"subscribe.update","lang":"fr"}`; then read the snapshot again in it (`vs.Transcriptions.Transcript` with `Lang: "fr"`).

## 5. When it ends

At `ended` the socket stays open: corrections and the last translations can still arrive until `finalized`. Close it when you are done (`sub.Close()`; `Recv` then returns the `SubscriptionClosed` event, then `io.EOF`). Afterwards, the snapshot is the whole transcript, and `GET /v1/transcriptions/{id}` says how it ended (`State`, `EndReason`).

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys. Give it a transcription's id, or a broadcast's `CurrentTranscription.TranscriptionID`.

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

	transcriptionID := os.Args[1]

	sub, err := vs.Transcriptions.Subscribe(ctx, transcriptionID, vocalstack.SubscribeParams{Lang: "es"})
	if err != nil {
		log.Fatal(err)
	}
	defer sub.Close()

	for {
		ev, err := sub.Recv(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		switch ev.Kind {
		case vocalstack.SubscriptionSnapshot:
			if ev.Reason == "initial" {
				fmt.Println("state:", ev.Snapshot.State)
				for _, s := range ev.Snapshot.Sentences {
					fmt.Println(s.Text, s.Translations["es"])
				}
			} else {
				for _, seg := range ev.Snapshot.Segments {
					fmt.Println(seg.Text)
				}
			}
		case vocalstack.SubscriptionFrame:
			switch f := ev.Frame.(type) {
			case *models.TranscriptCommitted:
				fmt.Println(f.Segment.Text)
			case *models.TranscriptTranslated:
				fmt.Println("  es:", f.Translations["es"])
			case *models.RecordingStateFrame:
				fmt.Printf("[%s]\n", f.State)
				if f.State == models.RecordingStateFinalized {
					sub.Close()
				}
			}
		case vocalstack.SubscriptionClosed:
			if ev.Reason != "" {
				fmt.Println("closed:", ev.Reason)
			}
		}
	}
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/listen.md. Every guide: [docs/](./).
