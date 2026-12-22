# Changelog

All notable changes to hytte-bot are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.4.0] - 2026-12-22

### Added
- **Example: slash commands and buttons** (`examples/commandbot`, hytte 1.3): a bot with `/roll`, `/whoami` (a reply only you see) and `/deploy <env>`, which posts an approval request with **Approve** / **Deny** buttons and updates it when someone clicks. Commands and clicks are encrypted to the bot and signed by the person who sent them, so the bot can trust who ran a command. It reuses the identity `hytte-bot init` saved.

### Changed
- Requires `hyttechat.com/hytte` v1.3.0.

## [0.3.0] - 2026-12-21

### Security
- **Pinned keys for CI runs:** `hytte-bot export-key` now embeds the bot's pinned user keys, or you can supply them with the new `HYTTE_BOT_PINS` (a `pins.json` path or its JSON). Without pins, a CI run (`HYTTE_BOT_KEY`) logs a warning, trusts keys on first sight, and never shares channel keys with anyone.
- **No key sharing from one-shot commands:** `send` and `channels` never share channel keys with other users.
- **Verified messages only:** messages whose signature doesn't verify are dropped instead of being processed.
- **Replay protection survives restarts:** seen message IDs are kept in `seen.json` next to `pins.json`.
- **Webhook replays:** a signed payload sent again under a new delivery ID is ignored for one hour. Senders that repeat identical alerts later, such as Alertmanager, still get through.
- **Alert formatting:** Alertmanager severity and label values can no longer break out of their code spans or ping users with `@mentions`.
- **Route secrets:** a route secret that looks like an unexpanded variable (`$SECRET`, `${SECRET}`) is refused at startup; use `env:NAME`.

### Changed
- Requires `hyttechat.com/hytte` v1.2.0.

### Upgrading
- For CI bots, run the bot once locally (for example `hytte-bot channels`) and then `hytte-bot export-key` again, or set `HYTTE_BOT_PINS`, so the bot can keep sharing channel keys.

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
