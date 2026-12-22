# commandbot

An example hytte bot with slash commands and buttons (needs hytte 1.3):

| Command | What it does |
|---|---|
| `/roll [NdM]` | Rolls dice and posts the result |
| `/whoami` | Replies only to you (ephemeral) |
| `/deploy <env>` | Posts an approval request with **Approve** / **Deny** buttons and updates it when someone clicks |

Commands and clicks are encrypted to the bot and signed by the person who
sent them. The bot checks the signature against the key it has pinned for
that person, so `ctx.Invoker` can be trusted for actions like `/deploy`. The
hytte server relays them without storing them and can't read or forge them.

## Run it

Set up the bot's identity with `hytte-bot init` (see the main README), then:

```sh
go run . # or: go run . -config /path/to/bot.json
```

It shares `bot.json` and `pins.json` with the `hytte-bot` CLI. Type `/` in a
conversation the bot is in to see its commands.
