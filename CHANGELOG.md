# Changelog

## 2.9.4

Models and descriptions follow contract 2.9.5: `CreateTranscription` takes an optional `page`, the web page a link was found on; the transcribe-a-file guide says when a summary is not made.

## 2.9.3

Docs follow contract 2.9.3: the quickstart and the transcribe-a-link guide are brought up to date (new job error codes for links, probe wording).

## 2.9.2

Models and descriptions follow contract 2.9.2: a blocked transcription says whether it is still under review or was removed (`state` on `Blocked`, `BlockedState`), and a refused link says why in the error's details (`link`: `off`, `private`, `unresolved` or `invalid`).

## 2.9.1

Models and descriptions follow contract 2.9.1: a Notion send can wait for a transcription that is still recording or being transcribed, and a Notion page can be found by its link.

A subscription no longer loses the frames that arrive while its first snapshot is loading when the socket closes in that time: they are delivered after the snapshot, and the closed event comes last.

## 2.9.0 — first release

The VocalStack Go SDK (`github.com/vocalstack/go-sdk/v2`, its major version kept in step with the other VocalStack SDKs): one client grouped by resource, typed models from the API contract, and realtime WebSocket streaming with reconnect and resume.
