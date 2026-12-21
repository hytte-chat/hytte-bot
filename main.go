// hytte-bot is the command-line bot client for hytte: it sends end-to-end
// encrypted messages from scripts, CI and cron, and bridges webhooks
// (GitHub, GitLab, Forgejo/Gitea, Alertmanager, Grafana, generic JSON)
// into hytte channels without the server ever seeing their contents.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
	"hyttechat.com/hytte-bot/internal/bridge"
	"hyttechat.com/hytte-bot/internal/config"
	"hyttechat.com/hytte/pkg/client"
	"hyttechat.com/hytte/pkg/e2e"
	"hyttechat.com/hytte/pkg/update"
)

var (
	version          = "dev"
	releasePubKeyHex = "790aeec464373a158ce257bb90adc5b84c3a2e8c7b56fbdd9f71078ac79a0825"
)

func newUpdater() *update.Client {
	return &update.Client{
		Repo:       "hytte-chat/hytte-bot",
		BinaryName: "hytte-bot",
		PubKeyHex:  releasePubKeyHex,
	}
}

const usage = `hytte-bot — end-to-end encrypted bot client for hytte

Usage:
  hytte-bot init --server URL --token TOKEN [--force]
  hytte-bot send --channel NAME [--thread ID] [--file PATH]... [TEXT | -]
  hytte-bot bridge [--listen ADDR] BRIDGE.yaml
  hytte-bot whoami
  hytte-bot channels
  hytte-bot export-key
  hytte-bot update [--update]
  hytte-bot version

Every command accepts --config PATH (default: %s,
or $HYTTE_BOT_CONFIG). In CI, set HYTTE_BOT_KEY to the output of
"hytte-bot export-key" instead of keeping a key file.

Channels are given by name ("deploys" or "#deploys"), by ID, or as "@user"
for a direct message.
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("hytte-bot: ")
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, usage, config.DefaultPath())
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch cmd {
	case "init":
		err = cmdInit(ctx, args)
	case "send":
		err = cmdSend(ctx, args)
	case "bridge":
		err = cmdBridge(ctx, args)
	case "whoami":
		err = cmdWhoami(ctx, args)
	case "channels":
		err = cmdChannels(ctx, args)
	case "export-key":
		err = cmdExport(args)
	case "update", "--update":
		err = newUpdater().Run(ctx, version, os.Stdout)
	case "version", "--version", "-v":
		fmt.Println("hytte-bot", version)
	case "help", "--help", "-h":
		fmt.Printf(usage, config.DefaultPath())
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n"+usage, cmd, config.DefaultPath())
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func newFlags(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	cfgPath := fs.String("config", "", "bot key file (default "+config.DefaultPath()+")")
	return fs, cfgPath
}

// ── init ─────────────────────────────────────────────────────────────────────

func cmdInit(ctx context.Context, args []string) error {
	fs, cfgPath := newFlags("init")
	server := fs.String("server", os.Getenv(config.EnvServer), "hytte server URL, e.g. https://chat.example.com")
	token := fs.String("token", os.Getenv(config.EnvToken), "bot token from Admin → Bots (hytte_bot_...)")
	force := fs.Bool("force", false, "replace existing keys (old messages stay readable only with the old keys)")
	fs.Parse(args)
	if *server == "" || *token == "" {
		return errors.New("--server and --token are required")
	}
	path := *cfgPath
	if path == "" {
		path = config.DefaultPath()
	}
	if _, err := os.Stat(path); err == nil && !*force {
		return fmt.Errorf("%s already exists; pass --force to create new keys", path)
	}

	id, err := e2e.GenerateIdentity()
	if err != nil {
		return err
	}
	c, err := client.New(client.Config{Server: *server, BotToken: *token, Identity: id, UserAgent: "hytte-bot/" + version})
	if err != nil {
		return err
	}
	me, err := c.BotMe(ctx)
	if err != nil {
		return fmt.Errorf("checking the token: %w", err)
	}
	if me.KeyID > 0 && !*force {
		return fmt.Errorf("bot @%s already has E2E keys (key #%d) registered; pass --force to replace them", me.Username, me.KeyID)
	}
	if _, err := c.RegisterBotKeys(ctx, id, *force); err != nil {
		return fmt.Errorf("registering keys: %w", err)
	}
	b := &config.Bot{Server: strings.TrimRight(*server, "/"), Token: *token, Username: me.Username}
	b.SetIdentity(id)
	if err := b.Save(path); err != nil {
		return err
	}
	fmt.Printf("Initialized bot @%s (identity key #%d).\nKeys saved to %s (mode 0600).\n\n", me.Username, id.KeyID, path)
	fmt.Println("Members who are online now share channel keys with the bot automatically.")
	fmt.Println(`Try: hytte-bot send --channel <name> "Hello from hytte-bot 👋"`)
	return nil
}

// ── connecting ───────────────────────────────────────────────────────────────

type session struct {
	cfg    *config.Bot
	client *client.Client
	done   chan error
}

// connect logs in. oneShot clients (send, channels) never share channel keys
// with others: they may run without persistent pins (L-8).
func connect(ctx context.Context, cfgPath string, keyWait time.Duration, verbose, oneShot bool) (*session, error) {
	b, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	id, err := b.Identity()
	if err != nil {
		return nil, err
	}
	var trust client.TrustStore
	persistent := false
	if p := b.PinsPath(); p != "" {
		if trust, err = client.OpenFileTrust(p); err != nil {
			return nil, err
		}
		persistent = true
	} else {
		pins, err := b.InlinePins()
		if err != nil {
			return nil, err
		}
		if pins == nil {
			log.Printf("warning: no pinned user keys (set %s or re-run `hytte-bot export-key` next to pins.json); trusting keys on first sight for this run", config.EnvPins)
			trust = client.NewMemoryTrust()
		} else if trust, err = client.NewMemoryTrustFrom(pins); err != nil {
			return nil, fmt.Errorf("pinned keys: %w", err)
		}
	}
	logf := func(string, ...any) {}
	if verbose {
		logf = log.Printf
	}
	c, err := client.New(client.Config{
		Server: b.Server, BotToken: b.Token, Identity: id, Trust: trust,
		UserAgent: "hytte-bot/" + version, Logf: logf, KeyWait: keyWait,
		NoFulfil: oneShot || !persistent, RequireVerified: true,
		SeenPath: b.SeenPath(),
	})
	if err != nil {
		return nil, err
	}
	s := &session{cfg: b, client: c, done: make(chan error, 1)}
	go func() { s.done <- c.Run(ctx) }()
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case err := <-s.done:
		return nil, fmt.Errorf("connecting to %s: %w", b.Server, err)
	case <-waitReady(wctx, c):
	}
	if wctx.Err() != nil {
		return nil, fmt.Errorf("connecting to %s: timed out", b.Server)
	}
	if c.Identity().KeyID != b.KeyID && b.KeyID != 0 {
		log.Printf("warning: the server's key for this bot differs from %s; run `hytte-bot init --force` if the keys were reset", b.Path)
	}
	return s, nil
}

func waitReady(ctx context.Context, c *client.Client) <-chan struct{} {
	ch := make(chan struct{})
	go func() { c.WaitReady(ctx); close(ch) }()
	return ch
}

// resolve finds a channel by name, "#name", numeric ID or "@user" (DM).
func resolve(ctx context.Context, c *client.Client, name string) (client.Channel, error) {
	name = strings.TrimSpace(name)
	if user, ok := strings.CutPrefix(name, "@"); ok {
		if _, known := c.User(user); !known {
			return client.Channel{}, fmt.Errorf("no user @%s", user)
		}
		return c.OpenDM(ctx, user)
	}
	if id, err := strconv.ParseInt(name, 10, 64); err == nil {
		if ch, ok := c.Channel(id); ok {
			return ch, nil
		}
	}
	if ch, ok := c.ChannelByName(name); ok {
		return ch, nil
	}
	var names []string
	for _, ch := range c.Channels() {
		if ch.Name != "" {
			names = append(names, "#"+ch.Name)
		}
	}
	hint := "this bot isn't in any channel yet: add it in Admin → Bots"
	if len(names) > 0 {
		hint = "this bot can post to: " + strings.Join(names, ", ")
	}
	return client.Channel{}, fmt.Errorf("unknown channel %q (%s)", name, hint)
}

// ── send ─────────────────────────────────────────────────────────────────────

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func cmdSend(ctx context.Context, args []string) error {
	fs, cfgPath := newFlags("send")
	channel := fs.String("channel", "", "channel name, ID or @user (required)")
	fs.StringVar(channel, "c", "", "shorthand for --channel")
	thread := fs.Int("thread", 0, "reply in the thread of this message ID")
	wait := fs.Duration("wait", 30*time.Second, "how long to wait for the channel key to be shared with the bot")
	verbose := fs.Bool("verbose", false, "log connection details")
	var files multiFlag
	fs.Var(&files, "file", "attach a file (repeatable)")
	fs.Var(&files, "f", "shorthand for --file")
	fs.Parse(args)
	if *channel == "" {
		return errors.New("--channel is required")
	}

	text := strings.Join(fs.Args(), " ")
	if text == "-" || (text == "" && !isTerminal(os.Stdin)) {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		if err != nil {
			return err
		}
		text = string(data)
	}
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" && len(files) == 0 {
		return errors.New("nothing to send: give a message, pipe one on stdin, or attach --file")
	}

	s, err := connect(ctx, *cfgPath, *wait, *verbose, true)
	if err != nil {
		return err
	}
	c := s.client
	ch, err := resolve(ctx, c, *channel)
	if err != nil {
		return err
	}
	payload := e2e.MessagePayload{Text: text}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		att, err := c.Upload(ctx, ch.ID, filepath.Base(f), data)
		if err != nil {
			return fmt.Errorf("uploading %s: %w", f, err)
		}
		payload.Attachments = append(payload.Attachments, att)
	}
	m, err := c.SendPayload(ctx, ch.ID, *thread, payload)
	if err != nil {
		if errors.Is(err, client.ErrNoKey) {
			return fmt.Errorf("%w\n(the key is shared by a member's app while they're online; try again later or raise --wait)", err)
		}
		return err
	}
	if *verbose {
		log.Printf("sent message %d to %s", m.ID, label(ch))
	}
	return nil
}

func label(ch client.Channel) string {
	if ch.Name != "" {
		return "#" + ch.Name
	}
	return strings.Join(ch.Members, ", ")
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// ── bridge ───────────────────────────────────────────────────────────────────

// botSender posts bridge messages through the long-lived client, resolving
// and caching channels.
type botSender struct {
	c  *client.Client
	mu sync.Mutex
}

func (s *botSender) Ready() bool { return s.c.Connected() }

func (s *botSender) Post(ctx context.Context, channel, text string) error {
	s.mu.Lock()
	ch, err := resolve(ctx, s.c, channel)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	_, err = s.c.Send(ctx, ch.ID, text)
	return err
}

func cmdBridge(ctx context.Context, args []string) error {
	fs, cfgPath := newFlags("bridge")
	listen := fs.String("listen", "", "listen address (overrides the config's listen)")
	verbose := fs.Bool("verbose", false, "log connection details")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: hytte-bot bridge [--listen ADDR] BRIDGE.yaml (see examples/bridge.yaml)")
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	var bc bridge.Config
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&bc); err != nil {
		return fmt.Errorf("%s: %w", fs.Arg(0), err)
	}
	if *listen != "" {
		bc.Listen = *listen
	}
	if err := bc.Prepare(); err != nil {
		return fmt.Errorf("%s: %w", fs.Arg(0), err)
	}

	s, err := connect(ctx, *cfgPath, 30*time.Second, *verbose, false)
	if err != nil {
		return err
	}
	s.client.Handle(client.Handlers{
		Ready:        func() { log.Printf("connected to %s as @%s", s.cfg.Server, s.client.Me()) },
		Disconnected: func(err error) { log.Printf("disconnected (%v); reconnecting…", err) },
		ServerError:  func(msg string) { log.Printf("server: %s", msg) },
	})

	srv := &http.Server{
		Addr:              bc.Listen,
		Handler:           bridge.New(&bc, &botSender{c: s.client}, log.Printf),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("bridge listening on http://%s (%d routes) as @%s", bc.Listen, len(bc.Routes), s.client.Me())
	for _, r := range bc.Routes {
		log.Printf("  POST %s  %-12s → %s", r.Path, r.Type, r.Channel)
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case err := <-s.done:
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("hytte connection ended: %w", err)
	}
}

// ── whoami / channels / export-key ──────────────────────────────────────────

func cmdWhoami(ctx context.Context, args []string) error {
	fs, cfgPath := newFlags("whoami")
	fs.Parse(args)
	b, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	id, err := b.Identity()
	if err != nil {
		return err
	}
	c, err := client.New(client.Config{Server: b.Server, BotToken: b.Token, Identity: id, UserAgent: "hytte-bot/" + version})
	if err != nil {
		return err
	}
	me, err := c.BotMe(ctx)
	if err != nil {
		return err
	}
	match := "matches"
	if me.PubDH != id.PubDH || me.PubSign != id.PubSign {
		match = "DIFFERS from the server — run `hytte-bot init --force`"
	}
	fmt.Printf("@%s on %s\nidentity key #%d (local keys %s)\n", me.Username, b.Server, me.KeyID, match)
	return nil
}

func cmdChannels(ctx context.Context, args []string) error {
	fs, cfgPath := newFlags("channels")
	fs.Parse(args)
	s, err := connect(ctx, *cfgPath, time.Second, false, true)
	if err != nil {
		return err
	}
	chs := s.client.Channels()
	if len(chs) == 0 {
		fmt.Println("This bot isn't in any conversation yet: add it to channels in Admin → Bots.")
		return nil
	}
	for _, ch := range chs {
		fmt.Printf("%6d  %-8s %s\n", ch.ID, ch.Kind, label(ch))
	}
	return nil
}

func cmdExport(args []string) error {
	fs, cfgPath := newFlags("export-key")
	fs.Parse(args)
	path := *cfgPath
	if path == "" {
		path = config.DefaultPath()
	}
	b, err := config.Load(path)
	if err != nil {
		return err
	}
	// L-8: embed the pinned user keys so CI runs start from them.
	if p := b.PinsPath(); p != "" {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			b.Pins = data
		}
	}
	if len(b.Pins) == 0 {
		fmt.Fprintln(os.Stderr, "Note: no pins.json yet, so CI runs will trust users' keys on first sight. Run the bot once locally (e.g. `hytte-bot channels`) first to pin them.")
	}
	enc, err := b.Export()
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Store this as the secret HYTTE_BOT_KEY in your CI (it contains the bot's token and private keys):")
	fmt.Println(enc)
	return nil
}
