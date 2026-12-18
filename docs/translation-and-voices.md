# Live translation and spoken translations

> Translate a stream as it is spoken, and have each translated sentence spoken back in a voice. Text frames and audio clips, over the same socket.

| Endpoint | What it does |
|---|---|
| `GET /v1/languages` | List languages |
| `GET /v1/voices/available` | List available voices |
| `GET /v1/transcriptions/{id}/voice/{sentence}` | Get a spoken sentence |
| `GET /v1/transcriptions/{id}/voice` | Get a transcription's voice tracks |
| `WS /v1/realtime/sessions/{token}/socket` | Connect to the `streamUrl` a realtime session returned (treat it as opaque). |

A realtime session (and every stored transcription, for its listeners) can translate what is said into other languages as it goes, and speak the translation: each finished sentence is synthesised in the language's voice and sent as a short audio clip. Translations follow the transcript by a second or two; a spoken sentence follows its translation.

1. You → VocalStack: `options: translate ["es"], sentences { enabled: true }, voice ["es"]`
2. VocalStack → you: `transcript.committed` (the words as spoken)
3. VocalStack → you: `transcript.sentence (open)` (the sentence so far, a provisional translation)
4. VocalStack → you: `transcript.sentence (closed)` (the sentence and its final translation)
5. VocalStack → you: `transcript.voice` (that sentence, spoken in Spanish (Ogg/Opus))

## 1. Pick the languages

`GET /v1/languages` (`vs.Languages.List`) lists what can be transcribed (`transcription`), translated into (`translation`) and spoken (`voice`), with names. `GET /v1/voices/available?lang=es` (`vs.Voices.Available(ctx, "es", vocalstack.VoicesParams{})`) lists the voices that speak a language, for information: you never pick one. VocalStack picks the voice that reads each speaker, and the only choice is whether cloned voices are used.

## 2. Ask for translations

`Translate: []string{"es", "fr"}` in the session's `models.SessionOptions`. Without sentences, each commit is followed by a `transcript.translated` frame (`*models.TranscriptTranslated`) naming its `Seq`: attach `translations` to that segment. You can change the list mid-stream (`session.Update(vocalstack.UpdateParams{Translate: []string{…}})`); it applies to what follows.

## 3. Read them by sentence

With `Sentences: &models.SentenceOptions{Enabled: vocalstack.Bool(true)}`, the server also assembles commits into sentences and translates whole sentences, which reads far better. `transcript.sentence` (`*models.TranscriptSentence`) is a full replacement of one sentence, keyed by `sentenceId`: `status` goes `open` → `closed` (or `dropped`: discard it), `seqs` lists the commits it covers, and `translations` are provisional while it is open and final once it closes. Upsert by `sentenceId`; never append.

## 4. Speak them

`Voice: []string{"es"}` (it needs `Sentences`) speaks each closed sentence's Spanish translation. VocalStack picks the voice: each speaker is read in a distinct stock voice of their gender or, with `voiceCloning` on, in their own consented cloned voice. That is the only choice: cloned or not. An entry names a language only (`"es"`); each clip's `voice` says what read it. Each clip arrives as a `transcript.voice` frame (`*models.TranscriptVoice`): `sentenceId`, `lang`, `durationS`, and `audio`, the clip itself (base64 Ogg/Opus, 24 kHz mono; `Audio` is a `*string`, decode it with `base64.StdEncoding`). A long sentence comes in pieces (`part` of `parts`) so the first can play while the rest are made: play them back to back, in order. With `translationTiming` `phrase` (the default), a long sentence's first pieces arrive while it is still being spoken, before it closes: a piece with `more: true` says another piece of that sentence is coming (its `parts` is only `part + 1`), so after playing it wait for the next; the last piece has no `more` and the true `parts`. A line spoken in pieces is closed either by a piece without `more` or by a `transcript.voiceStatus` with state `done` for that sentence (`sentenceId`, `parts`); audio is never repeated. A line already heard may later get one further part (`part` n, `parts` n + 1, no `more`) carrying only words added to it after it was spoken (a correction joined the next words to it): play only that part, once, and do not play the line again.

```text
+0.0s {"type":"session.ready"}
+2.6s {"type":"transcript.committed","segment":{"seq":0,"start":0.0,"end":1.4,"text":"Good morning, everyone.","speaker":0,"words":[]}}
+2.7s {"type":"transcript.sentence","sentence":{"sentenceId":0,"status":"open","text":"Good morning, everyone.","seqs":[0],"speaker":0,"start":0.0,"end":1.4,"translations":{"es":"Buenos días a todos."}}}
+3.9s {"type":"transcript.sentence","sentence":{"sentenceId":0,"status":"closed","text":"Good morning, everyone.","seqs":[0],"speaker":0,"start":0.0,"end":1.4,"translations":{"es":"Buenos días a todos."}}}
+5.0s {"type":"transcript.voice","sentenceId":0,"generation":0,"lang":"es","voice":"es_ES-davefx-medium","format":"ogg","durationS":1.3,"synthS":0.4,"part":0,"parts":1,"voiceKey":"","audio":"T2dnUwACAAAA…"}
```

## 5. For a transcription's listeners

A listener on the subscribe socket asks with `lang=es` (translations filtered to Spanish, [Listen](listen.md)); a clip reaches every listener on that language, synthesised once. VocalStack picks the voice, and the host's `settings.voiceCloning` says whether cloned voices are used. A transcription speaks only when its settings ask for it: `settings: { translationTts: true }` on the transcription, or on the broadcast it is made in. `translationTts` is text-to-speech of translations only, off unless asked for: when on, every translation language a listener reads (up to the transcription's 10 translation languages, the same limit as translations) is spoken live as each sentence lands. A file, or a recording that has ended, is read aloud in a language only once it is asked for: listed in `settings.translate` when it is created, or picked by a listener (`POST /v1/transcriptions/{id}/voice`, below). Reading its text in a language starts no voice. A line already in the language picked plays its original audio; off, nothing is spoken. On a stored transcription, `transcript.voice` carries a `url` instead of `audio`: fetch it with `GET /v1/transcriptions/{id}/voice/{sentence}?lang=es` (`vs.Transcriptions.VoiceClip`; Ogg/Opus, `Format: "caf"` for Apple). `transcript.voiceStatus` says when a voice is still `preparing` (its clips are held and will come) or `unavailable`; `done` only closes a line spoken in pieces and shows nothing. Once it has ended, `GET /v1/transcriptions/{id}/voice` (`vs.Transcriptions.Voice`) lists every clip left behind, language by language, and `POST /v1/transcriptions/{id}/voice` (`vs.Transcriptions.RequestVoice`) reads the rest with `voices: "cloned"` (and `consent: true`) or `voices: "synthetic"`: the row whose `chosenFor` names that kind is the reading to play, its clips fetched with `voice=<voiceKey>`.

## 6. Read a finished transcription in another language

A transcription is translated only into the languages asked for: nothing is translated into English or any other language by itself. Read it with `lang=fr` (`GET /v1/transcriptions/{id}/transcript`) and the lines not yet in French are translated in the background, 40 at a time, many batches at once. The answer comes within a few seconds with what is ready; `translationPending: true` means more are coming. They arrive as `translation.lines` frames (`*models.TranslationLines`) on the subscribe socket (merge each line by `sentenceId`), or read again after a few seconds. `translationPending` false means nothing more is coming.

An export in a language not yet translated (SRT, WebVTT, PDF, DOCX, XLSX, JSON, Markdown) never comes back half translated: it answers `503` with the code `translation_pending` and a `Retry-After` header, and is ready when asked again after that many seconds. Treat it as a wait, not a failure. MCP's `get_transcription` waits for it by itself.

A line the translator refused, after every retry, has no entry for that language in its `translations` (the key is absent, never `null`). In a JSON export its `text` is `""` with `untranslated: true`; SRT and WebVTT leave the cue out, and Markdown leaves the line out. Show such a line as missing, not in its original language.

A recording takes at most 10 languages besides the one it was spoken in; an 11th is `409 language_limit_reached`.

To have a file read aloud in a language, ask for it with `POST /v1/transcriptions/{id}/voice` and `langs: ["fr"]` when the listener picks the language (`vs.Transcriptions.RequestVoice(ctx, id, []string{"fr"}, vocalstack.RequestVoiceParams{})`). While the file is still being transcribed, add `whenFinished: true` (`WhenFinished: vocalstack.Bool(true)`): its lines are voiced as they are transcribed and the whole file is read once it is finished. Anyone who can listen may ask, up to 10 languages, as with a broadcast.

## 7. Translate as it is transcribed

`settings: { translate: ["es", "de"] }` on a new transcription (`POST /v1/transcriptions` for a file or a link, `POST /v1/transcriptions/live`) or a new broadcast (`POST /v1/broadcasts`) lists up to 10 languages that every line is translated into as it is transcribed. The translations are kept with the transcript, so reading or exporting it in one of these languages does not wait. A file's lines are translated while it is transcribed, and any left over once it is finished. With `translationTts` on, a file is also read aloud in each of these languages once it is finished. Live, they are written only: spoken translations still start only when a listener picks a language. With `spokenLanguage` set, it may be listed too and is left out (it does not count towards the 10); when the language is detected, a line already in a listed language is simply not translated into it. Changing the list (`PATCH /v1/transcriptions/{id}`, `PATCH /v1/broadcasts/{id}`) applies at once to a recording still running and to later ones; a language taken out keeps what was already translated, and a recording that has already finished is translated into a new language only when someone reads it in that language.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys. It streams a file at full speed; a microphone works the same ([Stream a microphone](stream-a-microphone.md)). The voice catalogue is read for information only: VocalStack picks the voice that reads each speaker.

### `main.go`

```go
package main

import (
	"context"
	"encoding/base64"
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

	catalogue, err := vs.Voices.Available(ctx, "es", vocalstack.VoicesParams{})
	if err != nil {
		log.Fatal(err)
	}
	if len(catalogue.Voices) == 0 {
		log.Fatal("no voice speaks Spanish")
	}

	f, err := os.Open("./talk.mp3")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	session, err := vs.Realtime.Connect(ctx, models.SessionOptions{
		Input:          &models.InputOptions{Kind: vocalstack.Ptr(models.InputKindFile)},
		SpokenLanguage: vocalstack.String("en"),
		Translate:      []string{"es"},
		Sentences:      &models.SentenceOptions{Enabled: vocalstack.Bool(true)},
		Voice:          []string{"es"},
	}, vocalstack.ConnectOptions{Refile: true})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	go func() {
		if err := session.SendFile(ctx, f); err != nil {
			log.Println(err)
		}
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
		case *models.TranscriptSentence:
			if e.Sentence.Status == models.SentenceStatusClosed {
				fmt.Println(e.Sentence.Text)
				fmt.Println("  es:", e.Sentence.Translations["es"])
			}
		case *models.TranscriptVoice:
			if e.Audio == nil {
				continue
			}
			clip, err := base64.StdEncoding.DecodeString(*e.Audio)
			if err != nil {
				log.Fatal(err)
			}
			part := int64(0)
			if e.Part != nil {
				part = *e.Part
			}
			if err := os.WriteFile(fmt.Sprintf("es-%d-%d.ogg", e.SentenceID, part), clip, 0o644); err != nil {
				log.Fatal(err)
			}
		}
	}
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/translation-and-voices.md. Every guide: [docs/](./).
