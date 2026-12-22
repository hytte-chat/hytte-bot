# hytte-bot

End-to-end encrypted bots for [hytte](https://hyttechat.com): post from CI,
cron and scripts, and bridge webhooks from GitHub, GitLab, Forgejo/Gitea,
Prometheus Alertmanager, Grafana or anything that speaks JSON into your hytte
channels, **without the hytte server ever seeing the contents**.

A hytte bot is a real end-to-end identity with its own X25519/Ed25519 keys.
Messages are encrypted and signed on the machine running `hytte-bot`, exactly
like in the browser. The server only stores ciphertext, and a bot can read
and post only in the conversations an admin added it to.

## Setup

1. **Create the bot** on your hytte server, either in **Admin → Bots →
   Create bot** (choose its channels there) or on the command line:

   ```sh
   hytte --create-bot deploybot --bot-channels deploys,alerts
   ```

   Both print a bearer token (`hytte_bot_…`), shown only once.

2. **Initialize its keys** where the bot will run:

   ```sh
   hytte-bot init --server https://chat.example.com --token hytte_bot_…
   ```

   This generates the bot's identity, registers the public keys with the
   server, and saves token and private keys to
   `~/.config/hytte-bot/bot.json` (mode `0600`). Members' apps that are online
   share the channel keys with the bot automatically.

3. **Send something:**

   ```sh
   hytte-bot send --channel deploys "Deployed v2.4.1 to prod ✅"
   ```

## Sending messages

```sh
hytte-bot send -c deploys "Deployed **v2.4.1** to prod ✅"   # Markdown
hytte-bot send -c alerts --file report.png "Nightly build failed"
make test 2>&1 | tail -20 | hytte-bot send -c ci              # from stdin
hytte-bot send -c deploys --thread 1234 "Rolled back"        # thread reply
hytte-bot send -c @alice "Your export is ready"              # direct message
```

`--channel` takes a channel name (`deploys` or `#deploys`), an ID, or `@user`
for a direct message. `hytte-bot channels` lists where the bot can post.

If a channel's key hasn't been shared with the bot yet (it was just added and
no member has been online since), `send` waits up to `--wait` (default 30s)
and then explains what's missing.

### In CI

Keep the key file out of the runner and store it as one secret:

```sh
hytte-bot export-key        # prints a base64 string for HYTTE_BOT_KEY
```

```yaml
# GitHub Actions
- run: hytte-bot send -c deploys "Deployed ${{ github.sha }} ✅"
  env:
    HYTTE_BOT_KEY: ${{ secrets.HYTTE_BOT_KEY }}
```

Run the bot once locally first (e.g. `hytte-bot channels`) so `export-key`
embeds the pinned security keys of the users it talks to; without them a CI
run trusts keys on first sight, warns, and never shares channel keys.
`HYTTE_BOT_PINS` (a `pins.json` path or its JSON) supplies pins separately.

`HYTTE_SERVER` and `HYTTE_BOT_TOKEN` override the server URL and token;
`HYTTE_BOT_CONFIG` (or `--config`) points to another key file.

## Webhook bridge

```sh
hytte-bot bridge bridge.yaml
```

The bridge listens for webhooks (on `127.0.0.1:8090` by default), checks
each request's signature or token, turns it into a short Markdown message,
encrypts it and posts it to the configured channel. Senders get `200` when
the message was posted and `502` when it couldn't be, so they retry;
retried deliveries (GitHub, Forgejo/Gitea, GitLab delivery IDs or an
`Idempotency-Key`) are posted only once. `GET /healthz` reports whether the
bot is connected.

| type           | verifies                                         | posts                                                     |
| -------------- | ------------------------------------------------ | --------------------------------------------------------- |
| `github`       | `X-Hub-Signature-256` (HMAC-SHA256)              | pushes, tags, PRs, issues, releases, finished workflow runs |
| `gitlab`       | `X-Gitlab-Token`                                 | pushes, tags, MRs, issues, finished pipelines, releases   |
| `forgejo`/`gitea` | `X-Forgejo-Signature` / `X-Gitea-Signature`   | pushes, tags, PRs, issues, releases                       |
| `alertmanager` | `Authorization: Bearer` or basic-auth password   | firing/resolved alert groups with summaries and labels    |
| `grafana`      | `Authorization: Bearer` or basic-auth password   | unified and legacy alerts with dashboard/panel links      |
| `generic`      | `Authorization: Bearer` or `X-Hytte-Token`       | a `text`/`message` field, a template, or the JSON         |

See [`examples/bridge.yaml`](examples/bridge.yaml) for every option. Any route
can use a Go `template` instead of the built-in formatting, and `events`
limits which events are posted. Text from webhooks is escaped, so commit
messages or alert labels can't inject links or @-mention people.

Run it as a service, e.g. with systemd:

```ini
[Service]
ExecStart=/usr/local/bin/hytte-bot bridge /etc/hytte-bot/bridge.yaml
Environment=HYTTE_BOT_CONFIG=/etc/hytte-bot/bot.json
EnvironmentFile=/etc/hytte-bot/secrets.env
User=hytte-bot
Restart=always
```

## Slash commands and buttons

With hytte 1.3, a bot built on the Go SDK can offer slash commands, buttons and replies only the sender sees. Commands and clicks are encrypted to the bot and signed by the person who sent them, so the bot can trust who ran a command. [`examples/commandbot`](examples/commandbot) is a complete bot with `/roll`, `/whoami` and `/deploy <env>` (Approve / Deny buttons); it reuses the identity `hytte-bot init` saved:

```sh
cd examples/commandbot && go run .
```

See [the bot docs](https://docs.hyttechat.com/admin/bots/#5-slash-commands-and-buttons) for the details.

## Security notes

- The key file holds the bot's token and private keys: keep it `0600`
  (`hytte-bot` refuses to read a group/world-readable one).
- Revoke a leaked token in **Admin → Bots**; open connections using it are
  dropped immediately. Re-run `hytte-bot init --force` to rotate keys.
- Bots never get admin rights and can't use account or admin endpoints.
- Like browsers, the bot pins other users' identity keys on first sight
  (`pins.json` next to the key file) and won't share channel keys with a user
  whose key changed.

## Updating

```sh
hytte-bot --update     # or: hytte-bot update
```

Checks GitHub Releases, verifies the Ed25519 signature (`checksums.txt.sig`) and SHA-256 checksum, and replaces the binary in place.

## Building

```sh
go install hyttechat.com/hytte-bot@latest
```

Or build from source:

```sh
git clone https://github.com/hytte-chat/hytte-bot
cd hytte-bot && go build .
```

## License

[MIT](LICENSE.md)
