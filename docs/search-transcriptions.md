# Search your transcriptions

> Find transcriptions by words in their name or link, site, language, kind, tag and date, keep the shared ones, and play each with its share code.

| Endpoint | What it does |
|---|---|
| `GET /v1/transcriptions` | List transcriptions |
| `POST /v1/transcriptions/{id}/share-links` | Create a share link |

`GET /v1/transcriptions` takes the same filters as the dashboard's search: give any of them and every one must match. The server filters before it pages, so `total` is the number of matches and `nextCursor` pages through matches only.

## 1. Filter the list

| Parameter | `TranscriptionFilters` field | Keeps |
|---|---|---|
| `q` | `Q` | Every word in the name, the source's name or its link, in any case: `q=team meeting` |
| `site` | `Site` | Links from that site, by its id: `youtube`, `vimeo`, `loom`, `soundcloud`, `twitch`… |
| `language` | `Language` | That spoken language, set or detected: `en`, `es`… |
| `kind` | `Kind` | `file` (an upload), `link` (a URL) or `live` (a microphone or a stream) |
| `tag` | `Tag` | That tag, by its id or its name (`vs.Tags.List`) |
| `origin` | `Origin` | Where it was made: `dashboard`, `api`, `extension`… |
| `broadcast` | `Broadcast` | The live transcriptions feeding that broadcast, by its id |
| `createdAfter`, `createdBefore` | `CreatedAfter`, `CreatedBefore` | An RFC 3339 time, or a `YYYY-MM-DD` date for the whole day (UTC). In Go these are `time.Time` values, sent as RFC 3339 times. |
| `lifecycle` | `Lifecycle` | `active` (the default), `archived` or `all` |

`GET /v1/transcriptions?q=interview&site=youtube&language=en&createdAfter=2026-01-01` is every English YouTube interview made this year. A value that does not parse (a `kind` of `video`, a date of `yesterday`) is `400 invalid_options`. In Go, `vs.Transcriptions.List(ctx, filters)` reads every page of matches and `vs.Transcriptions.ListPage(ctx, vocalstack.TranscriptionPageParams{...})` reads one (`Cursor`, `Limit`), with `Total` and `NextCursor`.

## 2. Keep the shared ones

`Shared: vocalstack.Bool(true)` (`shared=true`) keeps the transcriptions with a live share link, and each one carries `ShareCode`, the code of its newest link. `Shared: vocalstack.Bool(false)` keeps those with none. A transcription gets a share link when it is created with `ShareLink: vocalstack.Bool(true)`, from the dashboard's Share button, or from `POST /v1/transcriptions/{id}/share-links` (`vs.Transcriptions.CreateShareLink`). A revoked link no longer counts.

## 3. Play them

A share code plays in the open-source [`@vocalstack/player`](https://github.com/vocalstack/player) with no key, so the page that lists your videos needs no credential. Call the API on your server, where the API key stays, and send the page only the codes:

```tsx
import { VocalStackPlayer } from '@vocalstack/player'
import '@vocalstack/player/style.css'

export function Videos({ codes }: { codes: string[] }) {
  return codes.map((code) => <VocalStackPlayer key={code} id={code} />)
}
```

Anyone with a share code can open that transcript at `/v1/shares/{code}`: share only what you mean to publish.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys.

### `main.go`

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	vocalstack "github.com/vocalstack/go-sdk/v2"
)

func main() {
	ctx := context.Background()
	vs, err := vocalstack.New(vocalstack.WithBaseURL("https://api.vocalstack.com"), vocalstack.WithAPIKey(os.Getenv("VOCALSTACK_API_KEY")))
	if err != nil {
		log.Fatal(err)
	}
	defer vs.Close()

	page, err := vs.Transcriptions.ListPage(ctx, vocalstack.TranscriptionPageParams{
		TranscriptionFilters: vocalstack.TranscriptionFilters{
			Q:            "interview",
			Site:         "youtube",
			Language:     "en",
			CreatedAfter: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		Limit: 20,
	})
	if err != nil {
		log.Fatal(err)
	}
	if page.Total != nil {
		fmt.Printf("%d match\n", *page.Total)
	}

	videos, err := vs.Transcriptions.List(ctx, vocalstack.TranscriptionFilters{
		Shared: vocalstack.Bool(true),
		Q:      "interview",
		Site:   "youtube",
	})
	if err != nil {
		log.Fatal(err)
	}

	codes := []string{}
	for _, v := range videos {
		if v.ShareCode != nil {
			codes = append(codes, *v.ShareCode)
		}
	}
	fmt.Println(codes)
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/search-transcriptions.md. Every guide: [docs/](./).
