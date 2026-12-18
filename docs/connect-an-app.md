# Connect an app with one click

> Let the people who use your app connect their VocalStack account with one Authenticate click — OAuth 2.0 authorization code with PKCE, where the access token is an API key — instead of pasting a key.

| Endpoint | What it does |
|---|---|
| `POST /v1/connect/token` | Redeem a connect code |
| `GET /v1/me` | Get the current account |

If your app runs on your users' own servers (a CMS plugin, a self-hosted tool), each of them needs an API key for their own VocalStack account. One-click Connect gets it for them: your app opens VocalStack's dashboard, the person signs in and clicks **Authenticate**, and your server receives a key named after your app. Nobody copies a key, and the key never passes through a browser.

It is OAuth 2.0's authorization code flow with PKCE (RFC 7636, `S256` only), and the access token it issues is an ordinary API key. There is nothing to register: the consent screen shows the person the host of your `redirect_uri`, so they can tell whose server will hold the key.

1. You → VocalStack: `open {dashboard}/connect?response_type=code&client_name=…&redirect_uri=…&state=…&code_challenge=…&code_challenge_method=S256&scope=read write` (in a new tab)
2. VocalStack → you: `the consent screen: sign in, pick the workspace, Authenticate` (owners and admins only)
3. VocalStack → you: `redirect_uri?code=…&state=…` (or ?error=access_denied&state=… on Cancel)
4. You → VocalStack: `POST /v1/connect/token  grant_type=authorization_code, code, code_verifier, redirect_uri` (from your server)
5. VocalStack → you: `{ access_token: "vs_key_…", token_type: "api_key", key_id, scope, reach, account: { name }, workspace: { id, name, personal, iconUrl } }`

## 1. Send the person to the consent screen

Make a random `state` and a PKCE verifier (43 to 128 characters of `A-Z a-z 0-9 - . _ ~`; 32 or more random bytes, base64url-encoded, are right; `vocalstack.NewPKCEState()` and `vocalstack.NewPKCEVerifier()` make them), keep both on your server for a few minutes (in your session store; the program below keeps them in memory), and open the dashboard's `/connect` page with:

| Parameter | Value |
|---|---|
| `response_type` | `code` |
| `client_name` | Your app as the person will recognise it, at most 100 characters: `drbc.org (Payload CMS)`. The key is named after it. |
| `redirect_uri` | Where the dashboard sends the browser back to: absolute `https`, or `http` for `localhost` / `127.0.0.1` while you develop. No fragment. |
| `state` | Your random value; it comes back unchanged. |
| `code_challenge` | `BASE64URL(SHA256(verifier))`, without padding (43 characters): `vocalstack.PKCEChallenge(verifier)`. |
| `code_challenge_method` | `S256` (`vocalstack.PKCEMethod`) |
| `scope` | `read`, `write` or `read write`. `write` is enough to transcribe files and links and to open realtime sessions. An app on the person's computer (a `localhost` / `127.0.0.1` redirect) may add `recordings:publish`, with `write`, to start and stop live transcriptions. Keys with full access, or a web app's key with `recordings:publish`, are made by hand in the dashboard. |
| `reach` | Optional. `own` (the default with `write`): the key reaches only what your app creates with it, its transcriptions and broadcasts and everything in them; the account's other ones answer `404`. `account`: everything on the account, whoever made it (the default, and the only reach, without `write`). |
| `workspace` | Optional. The `id` of the workspace your app is connected to now (`workspace.id` from the token answer or `GET /v1/me`): the consent screen starts on it when the person connects again to change workspace. Anything else is ignored, and the person can still pick another. |

A link that breaks a rule gets an error page and never redirects, so check it while you build.

## 2. The person authenticates

The dashboard asks the person to sign in if they are not, then shows your `redirect_uri`'s host (and whether it is https or a site on their own computer), the name you sent (marked as not checked), the account the key will act for — they choose when they belong to several — what the scopes allow and what the key reaches. Only owners and admins of an organization can connect an app to it.

**Authenticate** sends the browser to `redirect_uri?code=…&state=…`. **Cancel** sends it to `redirect_uri?error=access_denied&state=…`. Either way, check `state` against the one you kept before you do anything else.

## 3. Redeem the code on your server

Within two minutes, post the code with the verifier and the same `redirect_uri` to `POST /v1/connect/token`, form-encoded, from your server: `vs.Connect.Token(ctx, vocalstack.ConnectTokenParams{Code, CodeVerifier, RedirectURI})` on a client made with no key. No API key is needed: the code and its verifier are the proof. The answer carries the key (`access_token`), its id, the granted `scope`, its `reach` and the `workspace` the person picked (its `id`, `name`, whether it is their `personal` one, and `iconUrl`); store the key as you would one your user pasted. It is shown once, in this answer.

A code works once. A second redemption, a wrong verifier, a different `redirect_uri` or an expired code answers `400` with `{"error": "invalid_grant", "error_description": "…"}` (and spends the code; in Go an `*vocalstack.APIError` whose `Code` is `invalid_grant`); a missing or repeated parameter is `invalid_request`, any `grant_type` but `authorization_code` is `unsupported_grant_type`. A request from a web page is refused: keys are for servers.

A standard OAuth 2.0 client (an automation platform's built-in OAuth 2 sign-in, an OAuth library) works as it is: give it `https://app.vocalstack.com/connect` as the authorization URL and `https://api.vocalstack.com/v1/connect/token` as the token URL, with PKCE (`S256`), any client ID, no secret and the scope `read write`, and add `client_name` (and `reach` if you want it) to the authorization URL's parameters. Because it sends its `client_id` (or HTTP Basic client authentication), the answer's `token_type` is `Bearer`, so the client sends the key as `Authorization: Bearer`. The answer has no `expires_in` or `refresh_token`: the key lasts until it is revoked.

## 4. Afterwards

The key is listed in Developers → API keys under your `client_name`, marked as a connected app, where the person can revoke it. Use it like any key (`vocalstack.WithAPIKey(token.AccessToken)`): `GET /v1/me` (`vs.Me.Get`) says who it is and names its `workspace` again, so a rename or a new icon reaches your app. A key belongs to one workspace: everything it makes lands there and is billed there, and to work in another workspace the person connects again and picks it. `workspace.iconUrl` is the workspace's own icon (a PNG), a link relative to the API's address that needs no key; it is null when the workspace has none. Connecting again makes a new key and leaves the old one working until it is revoked, so revoke the key you replace, or let the person do it. An app that streams to the account over RTMP makes a stream key of its own with `POST /v1/rtmp/keys` (`vs.Rtmp.CreateKey`); it works while the app's key does, so revoking the app stops its stream too.

## Complete code

Each program runs as it is once `VOCALSTACK_API_KEY` holds one of your API keys. This one needs none: it serves `/connect`, which sends the person to the consent screen, and the callback, which redeems the code and keeps the key in `vocalstack.key`.

### `main.go`

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"

	vocalstack "github.com/vocalstack/go-sdk/v2"
)

const redirectURI = "https://example.com/api/vocalstack/callback"

var (
	mu      sync.Mutex
	pending = map[string]string{}
)

func dashboard() string {
	if d := os.Getenv("VOCALSTACK_DASHBOARD_URL"); d != "" {
		return d
	}
	return "https://app.vocalstack.com"
}

func connectURL() (string, error) {
	state, err := vocalstack.NewPKCEState()
	if err != nil {
		return "", err
	}
	verifier, err := vocalstack.NewPKCEVerifier()
	if err != nil {
		return "", err
	}
	mu.Lock()
	pending[state] = verifier
	mu.Unlock()
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_name", "example.com (My CMS)")
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", vocalstack.PKCEChallenge(verifier))
	q.Set("code_challenge_method", vocalstack.PKCEMethod)
	q.Set("scope", "read write")
	return dashboard() + "/connect?" + q.Encode(), nil
}

func callback(ctx context.Context, q url.Values) (string, error) {
	mu.Lock()
	verifier, ok := pending[q.Get("state")]
	delete(pending, q.Get("state"))
	mu.Unlock()
	if !ok {
		return "", errors.New("unknown or reused state")
	}
	if e := q.Get("error"); e != "" {
		return "", fmt.Errorf("not connected: %s", e)
	}

	anon, err := vocalstack.New(vocalstack.WithBaseURL("https://api.vocalstack.com"))
	if err != nil {
		return "", err
	}
	defer anon.Close()
	token, err := anon.Connect.Token(ctx, vocalstack.ConnectTokenParams{
		Code:         q.Get("code"),
		CodeVerifier: verifier,
		RedirectURI:  redirectURI,
	})
	if err != nil {
		return "", err
	}
	fmt.Printf("connected to %s (%s)\n", token.Workspace.Name, token.Scope)

	vs, err := vocalstack.New(vocalstack.WithBaseURL("https://api.vocalstack.com"), vocalstack.WithAPIKey(token.AccessToken))
	if err != nil {
		return "", err
	}
	defer vs.Close()
	me, err := vs.Me.Get(ctx)
	if err != nil {
		return "", err
	}
	fmt.Println(me.APIKeyID != nil && *me.APIKeyID == token.KeyID)
	return token.AccessToken, nil
}

func main() {
	http.HandleFunc("/connect", func(w http.ResponseWriter, r *http.Request) {
		u, err := connectURL()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, u, http.StatusFound)
	})
	http.HandleFunc("/api/vocalstack/callback", func(w http.ResponseWriter, r *http.Request) {
		key, err := callback(r.Context(), r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := os.WriteFile("vocalstack.key", []byte(key), 0o600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprintln(w, "connected")
	})
	log.Fatal(http.ListenAndServe(":8080", nil))
}
```

---

The same guide for every SDK and for plain HTTP + WebSocket: https://api.vocalstack.com/docs/guides/connect-an-app.md. Every guide: [docs/](./).
