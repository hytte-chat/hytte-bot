// Command commandbot is an example hytte bot with slash commands and
// buttons (hytte 1.3):
//
//	/roll [NdM]     roll dice, publicly (default 1d6)
//	/whoami         an ephemeral reply only you see
//	/deploy <env>   asks for approval with Approve / Deny buttons
//
// Commands and clicks are sealed to the bot and signed by the person, so
// ctx.Invoker is verified against the bot's pinned key for them: a hytte
// server can't run /deploy in someone else's name.
//
// It reuses the identity `hytte-bot init` saved:
//
//	hytte-bot init --server https://chat.example.com --token hytte_bot_…
//	go run . [-config ~/.config/hytte-bot/bot.json]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"hyttechat.com/hytte/pkg/client"
	"hyttechat.com/hytte/pkg/e2e"
)

// botFile is the part of hytte-bot's bot.json this example needs.
type botFile struct {
	Server string `json:"server"`
	Token  string `json:"token"`
	KeyID  int64  `json:"keyId"`
	DH     string `json:"dh"`
	Sign   string `json:"sign"`
}

func defaultConfig() string {
	if p := os.Getenv("HYTTE_BOT_CONFIG"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "bot.json"
	}
	return filepath.Join(dir, "hytte-bot", "bot.json")
}

func load(path string) (*botFile, *e2e.Identity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w (run `hytte-bot init` first)", err)
	}
	var b botFile
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	dh, err1 := e2e.UnB64(b.DH)
	sign, err2 := e2e.UnB64(b.Sign)
	if err1 != nil || err2 != nil || b.Server == "" || b.Token == "" {
		return nil, nil, errors.New("incomplete bot config")
	}
	id, err := e2e.ImportIdentity(e2e.PrivateBundle{DH: dh, Sign: sign})
	if err != nil {
		return nil, nil, err
	}
	id.KeyID = b.KeyID
	return &b, id, nil
}

var diceRE = regexp.MustCompile(`^(\d{1,2})?d(\d{1,4})$`)

func roll(spec string) (string, error) {
	spec = strings.ToLower(strings.TrimSpace(spec))
	if spec == "" {
		spec = "1d6"
	}
	m := diceRE.FindStringSubmatch(spec)
	if m == nil {
		return "", errors.New("usage: /roll [NdM], e.g. /roll 2d20")
	}
	n, sides := 1, 0
	if m[1] != "" {
		n, _ = strconv.Atoi(m[1])
	}
	sides, _ = strconv.Atoi(m[2])
	if n < 1 || n > 20 || sides < 2 {
		return "", errors.New("roll 1–20 dice with at least 2 sides")
	}
	var parts []string
	total := 0
	for range n {
		r := rand.IntN(sides) + 1
		total += r
		parts = append(parts, strconv.Itoa(r))
	}
	return fmt.Sprintf("🎲 %s: **%d** (%s)", spec, total, strings.Join(parts, " + ")), nil
}

func main() {
	cfgPath := flag.String("config", defaultConfig(), "hytte-bot config (bot.json)")
	flag.Parse()
	cfg, id, err := load(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	// Same pins as the hytte-bot CLI: people's keys are trusted on first
	// sight and then must not change without approval.
	trust, err := client.OpenFileTrust(filepath.Join(filepath.Dir(*cfgPath), "pins.json"))
	if err != nil {
		log.Fatal(err)
	}
	c, err := client.New(client.Config{
		Server: cfg.Server, BotToken: cfg.Token, Identity: id, Trust: trust,
		UserAgent: "hytte-commandbot", Logf: log.Printf, RequireVerified: true,
	})
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if _, err := c.RegisterCommands(ctx, []client.BotCommand{
		{Name: "roll", Description: "Roll dice", Usage: "[NdM]"},
		{Name: "whoami", Description: "Show who the bot thinks you are"},
		{Name: "deploy", Description: "Request a deploy (needs approval)", Usage: "<env>"},
	}); err != nil {
		log.Fatalf("registering commands: %v", err)
	}

	var mu sync.Mutex
	pending := map[int]string{} // deploy request message -> "env by @user"

	c.Handle(client.Handlers{
		Command: func(x *client.CommandCtx) {
			var err error
			switch x.Command {
			case "roll":
				var text string
				if text, err = roll(x.Args); err != nil {
					err = x.Respond(ctx, err.Error(), true)
				} else {
					err = x.Respond(ctx, "@"+x.Invoker+" "+text, false)
				}
			case "whoami":
				err = x.Respond(ctx, "You are **@"+x.Invoker+"**: your signature on this command matched the key I have pinned for you.", true)
			case "deploy":
				env := strings.Fields(x.Args)
				if len(env) != 1 {
					err = x.Respond(ctx, "usage: /deploy <env>", true)
					break
				}
				var m *client.Message
				m, err = x.Reply(ctx, e2e.MessagePayload{
					Text: fmt.Sprintf("🚀 @%s wants to deploy to **%s**. Approve?", x.Invoker, env[0]),
					UI: &e2e.UI{Buttons: []e2e.UIButton{
						{ID: "approve", Label: "Approve", Style: "primary"},
						{ID: "deny", Label: "Deny", Style: "danger", Confirm: "Deny this deploy?"},
					}},
				})
				if err == nil {
					mu.Lock()
					pending[m.ID] = fmt.Sprintf("**%s** for @%s", env[0], x.Invoker)
					mu.Unlock()
				}
			default:
				err = x.Respond(ctx, "I don't know /"+x.Command, true)
			}
			if err != nil {
				log.Printf("/%s from @%s: %v", x.Command, x.Invoker, err)
			}
		},
		Interaction: func(x *client.InteractionCtx) {
			mu.Lock()
			what, ok := pending[x.Message]
			if ok {
				delete(pending, x.Message)
			}
			mu.Unlock()
			if !ok {
				_ = x.Respond(ctx, "This request was already handled.", true)
				return
			}
			text := "✅ Deploy " + what + " approved by @" + x.Invoker
			if x.Action == "deny" {
				text = "❌ Deploy " + what + " denied by @" + x.Invoker
			}
			if err := x.Update(ctx, text, nil); err != nil {
				log.Printf("updating %d: %v", x.Message, err)
			}
		},
	})
	log.Printf("commandbot connecting to %s", cfg.Server)
	if err := c.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}
