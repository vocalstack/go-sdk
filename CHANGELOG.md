# Changelog

## 2.9.1

Models and descriptions follow contract 2.9.1: a Notion send can wait for a transcription that is still recording or being transcribed, and a Notion page can be found by its link.

A subscription no longer loses the frames that arrive while its first snapshot is loading when the socket closes in that time: they are delivered after the snapshot, and the closed event comes last.

## 2.9.0 — first release

The VocalStack Go SDK (`github.com/vocalstack/go-sdk/v2`, its major version kept in step with the other VocalStack SDKs): one client grouped by resource, typed models from the API contract, and realtime WebSocket streaming with reconnect and resume.
