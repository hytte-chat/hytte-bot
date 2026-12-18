# Changelog

All notable changes to hytte-bot are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.2.0] - 2026-12-18

### Added
- **Signed self-updates (`hytte-bot --update` / `hytte-bot update`):** Download, verify (Ed25519 `checksums.txt.sig` + SHA-256 via `hyttechat.com/hytte/pkg/update`), and install the latest `hytte-bot` release in place.
- Ed25519 release checksum signatures (`checksums.txt.sig`) alongside Sigstore cosign bundles in GitHub Releases.

## [0.1.0] - 2026-12-17

### Added

- `hytte-bot init`: generates the bot's X25519/Ed25519 identity locally,
  registers the public keys with the server and stores the private keys in a
  `0600` key file (or, for CI, `HYTTE_BOT_KEY` via `hytte-bot export-key`).
- `hytte-bot send`: end-to-end encrypted messages from scripts, CI and cron,
  with file attachments, thread replies, stdin input and direct messages.
- `hytte-bot bridge`: webhook-to-E2E bridge for GitHub, GitLab,
  Forgejo/Gitea, Prometheus Alertmanager, Grafana and generic JSON (with Go
  templates), with signature/token verification and retry de-duplication.
- `hytte-bot whoami`, `channels` and `export-key`.
