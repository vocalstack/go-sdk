# vocalstack

The VocalStack speech API for Go (1.22 or newer): one client,
`*vocalstack.Client`, with one group per resource. Every call takes a
`context.Context` first. Requests go through `net/http`, sockets through
`github.com/coder/websocket` (the only dependency); answers are structs in the
`models` package, generated from the API's one OpenAPI document
(`/v1/openapi.json`).

Read more about the [VocalStack Go SDK](https://vocalstack.com/#developers) and our other SDKs on the [VocalStack website](https://vocalstack.com/).

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	vocalstack "github.com/vocalstack/go-sdk/v2"
	"github.com/vocalstack/go-sdk/v2/models"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")))
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	tx, err := vs.Transcriptions.CreateFromURL(ctx, "https://example.com/talk.mp3", models.CreateTranscription{})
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
	snap, err := vs.Transcriptions.Transcript(ctx, tx.ID, vocalstack.TranscriptParams{})
	if err != nil {
		log.Fatal(err)
	}
	lines := make([]string, 0, len(snap.Sentences))
	for _, s := range snap.Sentences {
		lines = append(lines, s.Text)
	}
	fmt.Println(strings.Join(lines, " "))
	srt, err := vs.Transcriptions.Export(ctx, tx.ID, "srt", vocalstack.ExportParams{})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("talk.srt", srt, 0o644); err != nil {
		log.Fatal(err)
	}
}
```

The base URL defaults to `https://api.vocalstack.com`. To upload a local file
instead of a link, use `vs.Transcriptions.CreateWithFile` with a
`vocalstack.File{Reader: f}`.

## Install

```sh
go get github.com/vocalstack/go-sdk/v2
```

Go 1.22 or newer. Import the client as `vocalstack "github.com/vocalstack/go-sdk/v2"`
and the answer types as `"github.com/vocalstack/go-sdk/v2/models"`.

<!-- sdk-docs: generated from the VocalStack API guides; edits here are overwritten -->

## Guides

- [Quickstart](https://github.com/vocalstack/go-sdk/blob/main/docs/quickstart.md): An API key, the SDK, and your first transcript in a dozen lines.
- [Transcribe a file](https://github.com/vocalstack/go-sdk/blob/main/docs/transcribe-a-file.md): Upload a file, wait for its job, read the transcript and export it. Asynchronous; nothing to keep open.
- [Transcribe a link](https://github.com/vocalstack/go-sdk/blob/main/docs/transcribe-a-link.md): The server fetches a public URL, a YouTube video or a post on a video or audio site, then transcribes it like a file. Asynchronous, with a fetch phase first.
- [Search your transcriptions](https://github.com/vocalstack/go-sdk/blob/main/docs/search-transcriptions.md): Find transcriptions by words in their name or link, site, language, kind, tag and date, keep the shared ones, and play each with its share code.
- [Stream a microphone](https://github.com/vocalstack/go-sdk/blob/main/docs/stream-a-microphone.md): Live audio in, transcript events out, over one WebSocket. Drafts replace the live tail; commits append.
- [Stream a file at full speed](https://github.com/vocalstack/go-sdk/blob/main/docs/stream-a-file.md): Send a file's bytes through a realtime session and read the transcript as fast as the server makes it. Nothing is stored.
- [Go live](https://github.com/vocalstack/go-sdk/blob/main/docs/go-live.md): Publish live audio to a stored transcription, and put it on a broadcast link listeners open. Control is HTTP; audio is one WebSocket.
- [Listen](https://github.com/vocalstack/go-sdk/blob/main/docs/listen.md): Follow a transcription as it happens, in any language: subscribe, catch up from a snapshot, then apply live frames in order.
- [Live translation and spoken translations](https://github.com/vocalstack/go-sdk/blob/main/docs/translation-and-voices.md): Translate a stream as it is spoken, and have each translated sentence spoken back in a voice. Text frames and audio clips, over the same socket.
- [Connect an app with one click](https://github.com/vocalstack/go-sdk/blob/main/docs/connect-an-app.md): Let the people who use your app connect their VocalStack account with one Authenticate click — OAuth 2.0 authorization code with PKCE, where the access token is an API key — instead of pasting a key.
- [Errors, retries and limits](https://github.com/vocalstack/go-sdk/blob/main/docs/errors-and-limits.md): One error envelope everywhere; what to retry (429, 503 unavailable) and how to make a retry safe (Idempotency-Key); credit, plan limits and the 402s.

<!-- /sdk-docs -->

## What is what

| Name | What it is | Group |
|---|---|---|
| realtime session | a signed token plus one socket; nothing stored | `vs.Realtime` |
| broadcast | the link listeners open | `vs.Broadcasts` |
| transcription | a file, link, microphone or stream, transcribed and stored | `vs.Transcriptions` |
| job | a file or link transcription's work | `vs.Transcriptions.Job`, `vs.Transcriptions.WaitForJob` |

The other groups: `vs.Uploads`, `vs.Corrections`, `vs.ShareLinks`, `vs.Tags`,
`vs.Notion`, `vs.MetadataFields`, `vs.Speakers`, `vs.SpeakerInvites`,
`vs.Voices`, `vs.Search`, `vs.Support`, `vs.Me`, `vs.Connect`, `vs.Billing`,
`vs.Languages`, `vs.Rtmp`, `vs.Events`, `vs.Meta`.
Method names are the document's `operationId`s in PascalCase
(`Transcriptions.AttachBroadcast` is `PUT /v1/transcriptions/{id}/broadcasts/{broadcast}`).
Request bodies are `models` structs whose optional fields are pointers: set them
with `vocalstack.String`, `vocalstack.Bool`, `vocalstack.Int64`,
`vocalstack.Float64`, or `vocalstack.Ptr` for the enum types
(`vocalstack.Ptr(models.SpeakerLabelsOn)`). Query parameters come in params
structs (`TranscriptParams`, `ExportParams`, `TranscriptionFilters`…).
`List` methods read every page and return a slice; `ListPage` reads one.
Binary answers (`Transcriptions.Export`, `Transcriptions.AudioClip`,
`Speakers.Sample`, ...) return `[]byte`.

`vocalstack.New(opts ...vocalstack.Option)` takes:

| Option | What it sets |
|---|---|
| `WithBaseURL(u)` | the API's address; empty means `https://api.vocalstack.com` |
| `WithAPIKey(key)` | an API key (`vs_key_...`), for a server |
| `WithToken(t)` or `WithTokenSource(f)` | or: an access token, or a function returning one per request (not together with a key: `ErrKeyAndToken`) |
| `WithActingPrincipal(id)` | act for an organization (`X-Acting-Principal`) |
| `WithDeviceID(id)` | the device id sent with requests and subscriptions |
| `WithMaxRetries(n)` | 429s, and 503 unavailable on safe calls, retried after `Retry-After` (2 by default) |
| `WithTimeout(d)` | the HTTP client's timeout per request (300 s by default) |
| `WithHTTPClient(c)` | your own `*http.Client` for HTTP calls (its timeout then applies) |
| `WithReadyDeadline(d)` | how long a socket may take to report ready (30 s by default) |
| `WithUserAgent(ua)` | the `User-Agent` (`vocalstack-go/<version>` by default) |

Timeouts and cancellation go through the context: every call, every wait and
every socket stops when its `ctx` ends and returns `ctx.Err()`.

## Realtime sessions and live recordings

```go
f, err := os.Open("meeting.mp3")
if err != nil {
	log.Fatal(err)
}
defer f.Close()
result, err := vs.Realtime.TranscribeFile(ctx, f, models.SessionOptions{SpokenLanguage: vocalstack.String("en")}, vocalstack.TranscribeOptions{})
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.Text())

tx, err := vs.Transcriptions.CreateLive(ctx, models.CreateLiveTranscription{Name: "Standup"})
if err != nil {
	log.Fatal(err)
}
grant, err := vs.Transcriptions.Start(ctx, tx.ID, models.StartLiveTranscription{})
if err != nil {
	log.Fatal(err)
}
stream, err := vs.Transcriptions.Publish(ctx, grant, vocalstack.PublishOptions{})
if err != nil {
	log.Fatal(err)
}
defer stream.Close()
go vocalstack.PaceRealtime(ctx, stream, pcm, 0, 1)
for {
	event, err := stream.Recv(ctx)
	if errors.Is(err, io.EOF) {
		break
	}
	if err != nil {
		log.Fatal(err)
	}
	if c, ok := event.(*models.TranscriptCommitted); ok {
		fmt.Println(c.Segment.Speaker, c.Segment.Text)
	}
}
```

Nothing is stored by the first call: a file goes through one socket. The
second part starts a stored live transcription and streams raw PCM (f32le,
16 kHz, mono) into its publisher socket; `PaceRealtime` sends `pcm` at real
time, then `EOF()`. A `*vocalstack.Session` reads the transcript with
`Recv(ctx)`, which returns `io.EOF` once the session is done; `DoneReason()`
and `Stats()` then say how it ended. It is also an `io.Writer`, so `io.Copy`
can feed it; `SendAudio`, `EOF`, `Cancel`, `Update` and `Close` do the rest.

- `*models.TranscriptDraft` frames **fully replace** the live tail; never append them.
- `*models.TranscriptCommitted` segments are immutable, gapless by `Segment.Seq`,
  and carry word timings.
- `Recv` hands over the `transcript.*` frames. Every other frame
  (`session.loading`, `session.queued`, `session.ready`...) reaches
  `ConnectOptions.OnFrame`, which sees all of them. An `error` frame ends the
  session, and `Recv` returns it as a `*vocalstack.APIError`.
- The context given to `Realtime.Connect`, `Realtime.ConnectURL`,
  `Realtime.TranscribeFile` or `Transcriptions.Publish` bounds the session's
  whole life: when it ends, the session closes, reconnects included. The
  context given to `Recv` or `SendFile` bounds only that call.
- A reconnect of a live session says `last_seq=<n>` in the stream URL's query,
  the highest `seq` of the committed lines it received (nothing before the
  first), so the server sends only the lines after it. A server that does not
  read it sends first the committed lines the client may not have received,
  with their own `seq` and `sentenceId`, and a line that did arrive then comes
  a second time: `Recv` delivers it twice (keep lines by `seq`).
- A connection that dies without closing (a network change, a frozen path) is
  noticed: every connect says `heartbeat=1` in the stream URL's query, and a
  server that answers with `heartbeatS` on `session.ready` sends a
  `session.heartbeat` frame that often, whatever the session is doing. When
  nothing at all arrived for three times `heartbeatS` the socket is dropped and
  the session goes on as after a socket lost with no close frame. The
  reconnect after any live socket lost with no close frame (also one whose
  server died) offers the audio still kept (`kept_from=<byte>`), and sends it
  again from the byte `session.ready` names (`resumeFrom`), so what the lost
  socket swallowed is not lost; when it names none, nothing is sent again. A
  server that sends no `heartbeatS` is never judged by its silence, and a
  client whose own timers stood still (a sleeping machine) starts the count
  again. `NoHeartbeat: true` in `ConnectOptions` turns it off.
  `TranscribeFile` and `TranscribeURL`, and their `OnCommit`, are for file and
  link sessions, which start over instead; they keep one line per `seq`, the
  last received.
- A reconnect try after such a drop that gets no answer at all is made again
  after 2, 3 and 4 seconds, three such tries at most, then the session ends
  with `engine_lost`; an answered refusal for good still ends it at once.
- A dropped connection ends the realtime session (to go on, create a new one),
  except after a restart close (1012) or when the server it was on died: the
  SDK then reconnects to the same `streamUrl` and the realtime session goes on.
  A restart close that comes before `session.ready` is followed the same way
  inside `Connect` (about 1, 2 and 4 s apart, three more tries at most), so it
  is not an error of the first connect.
- After a restart close (1012, a server being replaced), when the server says
  how many bytes it took (`taken=`, said only for `input.kind` `live`), the SDK
  sends the audio after that byte again. For this a session keeps the last 30
  seconds of audio sent, about 1.9 MB at 16 kHz mono. `ResendBuffer` (a
  duration) or `ResendBufferBytes` (`vocalstack.Int64(0)` keeps nothing) in
  `ConnectOptions` changes the size, and `OnAudioLost(bytes)` is called when
  some audio could not be sent again. A source given to `SendFile` or
  `TranscribeFile` that can be read again is not kept: on a live session it is
  read again from the byte the server named; on a file session (`input.kind`
  `file`), where the server names no byte and keeps nothing of an upload it
  did not finish, it is sent again from its first byte. A source can be read
  again when it is an `*os.File` of a regular file, or a reader with `ReadAt`
  and `Size` (`*bytes.Reader`, `*strings.Reader`, `*io.SectionReader`). So
  give one of those rather than a source that can be read only once (a pipe,
  a device: with one a reconnect ends the file session with `engine_lost`).
  The session does the reconnecting in a goroutine of its own as soon as the
  close is seen, so a caller that only sends audio and reads later is carried
  on as well; the frames read meanwhile are kept for `Recv`. `Publish` sizes
  the buffer for the publisher's format, 16 kHz mono f32le (64,000 bytes a
  second).
- When the session could not be carried on (the reconnect was refused for
  good, or its tries ran out) it ends with an error. `Recv` and `Err()` return
  it. A caller that only sends learns of it too: `OnAudioLost` is called with
  the bytes that were waiting for the next socket and then with the size of
  every `SendAudio` made after the end, and those `SendAudio` calls return the
  session's error. After `Close`, `SendAudio` returns
  `vocalstack.ErrSessionClosed`; after `session.done`, it returns nil and sends
  nothing.
- A file or link session's socket URL says `refile=1` when the client can
  start over: for a file, that it can be read and sent again; for a link, that
  whoever collects the lines drops them when the run starts again. Only then
  does the server, when its machine stops or its engine is lost mid-way, drop
  the socket and transcribe again from the start on the next one; without
  `refile` such a session ends with a retryable `engine_lost` (create a new
  session). `TranscribeFile` says it by itself for a source it can read again
  and `TranscribeURL` always does; with `Connect`, pass `Refile: true` in
  `ConnectOptions` when you send a source you can read again with `SendFile`,
  or collect a link's lines yourself and start them over. When a run starts
  again the transcript starts over: `seq` and `sentenceId` begin at 0 again,
  times are those of the new run, `Reruns()` counts one more, and `OnCommit`
  and `Recv` deliver the lines again from the first. `TranscribeFile`,
  `TranscribeURL` and `vocalstack.Collect` return the last run alone.
- The first connect follows an upgrade answered 503 with `Retry-After` (a
  server that is stopping while another has a place): it waits that long, 30
  seconds at most, and opens the same `streamUrl` again, three more tries at
  most, the same tries a restart close before `session.ready` gets. A 503
  without `Retry-After` is the connect's error.
- `SendFile` returns when the whole source and `eof` are handed over, and also
  when the session ended first (closed by you, ended by the server, or
  failed) or its `ctx` ended. How a session ended comes once, from `Recv`,
  which returns the session's error (also a file that changed or could not be
  read again after a restart). `SendFile` returns only what reading the source
  returns on its first pass, and the session is then closed. So
  `go session.SendFile(ctx, f)` beside a `Recv` loop is safe.
- Every connect of a session that keeps audio adds `resend=<ms>` to the stream
  URL's query, the length of its buffer in milliseconds (`resend=30000` by
  default), so the server knows this client sends again after a restart and
  how far back; a session with the buffer set to 0 does not. With a buffer
  under 22 seconds the server keeps the old behaviour on a restart.
- A reconnect the server answers with 503 "try again" is tried for up to about
  90 seconds before the session ends with `engine_lost`. To stop sooner,
  `Close()` the session yourself, or end the context it was connected with.
- A 503 that carries `Retry-After` is tried again after exactly that long
  (spread upward only, by 30% at most), not after the longer of it and the
  session's own 1, 2, 4, 8, 15 s waits, and does not move those waits on; a
  503 without it keeps them. The 90 seconds in all are the same.
- A connect that fails before the server answers returns a `*vocalstack.APIError`
  `engine_unavailable`, on the first connect too (the library's own error is
  behind `errors.Unwrap`); a stream URL that is not one is not retryable.

## Errors

A failed call returns a `*vocalstack.APIError` (take it with `errors.As`). It
carries `Code` (the contract's closed enum), `Message`, `StatusCode`,
`Retryable`, `Details` (quota numbers, code suggestions), `Header`, `Body`,
`RequestID` and `RetryAfter()`. `vocalstack.ErrorCode(err)` and
`vocalstack.IsRetryable(err)` read them off any error; a context that ended
returns `ctx.Err()` as it is.

Verified against a language-agnostic conformance suite shared by every
VocalStack SDK and against a running API. For agents: `SKILL.md`.
