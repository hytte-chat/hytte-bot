// Package bridge turns incoming webhooks (GitHub, GitLab, Forgejo/Gitea,
// Prometheus Alertmanager, Grafana, or any JSON via Go templates) into
// Markdown chat messages that the bot encrypts end to end and posts into
// hytte channels. The hytte server never sees the webhook contents.
package bridge

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"
)

// MaxBody is the largest webhook body accepted.
const MaxBody = 1 << 20

// MaxText caps one chat message.
const MaxText = 8000

// Sender posts Markdown text into a channel (by name, "#name" or "@user" for a DM).
type Sender interface {
	Post(ctx context.Context, channel, text string) error
	Ready() bool
}

// Route maps one webhook path to a channel.
type Route struct {
	Path    string `yaml:"path"`
	Type    string `yaml:"type"`    // github, gitlab, forgejo (gitea), alertmanager, grafana, generic
	Channel string `yaml:"channel"` // channel name, or @user for a DM
	// Secret verifies requests: the HMAC secret for github/forgejo, the
	// X-Gitlab-Token for gitlab, and a bearer token (or basic-auth
	// password) for alertmanager/grafana/generic. "env:NAME" reads it from
	// the environment.
	Secret string `yaml:"secret"`
	// Events limits which events are posted (default: all supported).
	Events []string `yaml:"events"`
	// Template overrides the built-in formatting. It receives the decoded
	// JSON payload; an empty result posts nothing.
	Template string `yaml:"template"`
	// InsecureNoAuth allows a route without a secret (local testing only).
	InsecureNoAuth bool `yaml:"insecure_no_auth"`

	secret  string
	tmpl    *template.Template
	adapter adapter
}

// Config is the bridge configuration file.
type Config struct {
	Listen string  `yaml:"listen"` // default 127.0.0.1:8090
	Routes []Route `yaml:"routes"`
}

// adapter understands one webhook source.
type adapter interface {
	// verify checks the request's signature or token.
	verify(r *http.Request, body []byte, secret string) bool
	// event names the event ("push", "alert", ...).
	event(r *http.Request, body []byte) string
	// delivery is a unique ID for de-duplicating retries ("" if none).
	delivery(r *http.Request) string
	// format renders the default message ("" to ignore the event).
	format(event string, body []byte) (string, error)
}

var adapters = map[string]adapter{
	"github":       githubAdapter{},
	"gitlab":       gitlabAdapter{},
	"forgejo":      forgejoAdapter{},
	"gitea":        forgejoAdapter{},
	"alertmanager": alertmanagerAdapter{},
	"grafana":      grafanaAdapter{},
	"generic":      genericAdapter{},
}

// Prepare validates cfg, resolves env: secrets and compiles templates.
func (cfg *Config) Prepare() error {
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8090"
	}
	if len(cfg.Routes) == 0 {
		return errors.New("no routes configured")
	}
	seen := map[string]bool{}
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		if !strings.HasPrefix(r.Path, "/") {
			return fmt.Errorf("route %d: path must start with /", i+1)
		}
		if r.Path == "/healthz" || seen[r.Path] {
			return fmt.Errorf("route %s: path is reserved or used twice", r.Path)
		}
		seen[r.Path] = true
		r.Type = strings.ToLower(strings.TrimSpace(r.Type))
		a, ok := adapters[r.Type]
		if !ok {
			return fmt.Errorf("route %s: unknown type %q (github, gitlab, forgejo, gitea, alertmanager, grafana, generic)", r.Path, r.Type)
		}
		r.adapter = a
		if strings.TrimSpace(r.Channel) == "" {
			return fmt.Errorf("route %s: channel is required", r.Path)
		}
		r.secret = r.Secret
		if name, ok := strings.CutPrefix(r.Secret, "env:"); ok {
			r.secret = os.Getenv(name)
			if r.secret == "" {
				return fmt.Errorf("route %s: environment variable %s is empty", r.Path, name)
			}
		} else if looksLikeUnexpandedEnv(r.Secret) {
			return fmt.Errorf("route %s: secret %q looks like an unexpanded environment variable; use env:NAME instead", r.Path, r.Secret)
		}
		if r.secret == "" && !r.InsecureNoAuth {
			return fmt.Errorf("route %s: a secret is required (or set insecure_no_auth: true for local testing)", r.Path)
		}
		if r.Template != "" {
			t, err := template.New(r.Path).Funcs(funcs).Option("missingkey=zero").Parse(r.Template)
			if err != nil {
				return fmt.Errorf("route %s: template: %w", r.Path, err)
			}
			r.tmpl = t
		}
	}
	return nil
}

// Handler serves the configured routes plus GET /healthz.
type Handler struct {
	cfg    *Config
	sender Sender
	logf   func(string, ...any)

	mu   sync.Mutex
	seen map[string]time.Time // delivery IDs, for de-duplicating retries
}

// New returns the bridge HTTP handler; cfg must be Prepare()d.
func New(cfg *Config, sender Sender, logf func(string, ...any)) *Handler {
	if logf == nil {
		logf = log.Printf
	}
	return &Handler{cfg: cfg, sender: sender, logf: logf, seen: map[string]time.Time{}}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		if h.sender.Ready() {
			io.WriteString(w, "ok\n")
		} else {
			http.Error(w, "not connected to hytte", http.StatusServiceUnavailable)
		}
		return
	}
	var route *Route
	for i := range h.cfg.Routes {
		if h.cfg.Routes[i].Path == r.URL.Path {
			route = &h.cfg.Routes[i]
		}
	}
	if route == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if !route.InsecureNoAuth || route.secret != "" {
		if !route.adapter.verify(r, body, route.secret) {
			h.logf("bridge: %s: rejected request with a bad signature/token from %s", route.Path, r.RemoteAddr)
			http.Error(w, "invalid signature or token", http.StatusUnauthorized)
			return
		}
	}
	event := route.adapter.event(r, body)
	if len(route.Events) > 0 && !slices.Contains(route.Events, event) {
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, "event not enabled for this route\n")
		return
	}
	if id := route.adapter.delivery(r); id != "" && h.duplicate(route.Path+"|"+id, 24*time.Hour) {
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "duplicate delivery\n")
		return
	}
	// A captured signed body replayed under a new delivery ID (the ID header
	// isn't signed) is also a duplicate. Only for an hour: senders such as
	// Alertmanager legitimately repeat an identical body later.
	sum := sha256.Sum256(body)
	bodyKey := route.Path + "|" + event + "|body:" + hex.EncodeToString(sum[:])
	if h.duplicate(bodyKey, bodyDedupWindow) {
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "duplicate payload\n")
		return
	}

	text, err := h.render(route, event, body)
	if err != nil {
		h.logf("bridge: %s: %s: %v", route.Path, event, err)
		http.Error(w, "could not parse payload: "+err.Error(), http.StatusBadRequest)
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, "ignored\n")
		return
	}
	if len(text) > MaxText {
		text = truncate(text, MaxText)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := h.sender.Post(ctx, route.Channel, text); err != nil {
		h.forget(route.adapter.delivery(r), route.Path)
		h.mu.Lock()
		delete(h.seen, bodyKey)
		h.mu.Unlock()
		h.logf("bridge: %s: posting to %s: %v", route.Path, route.Channel, err)
		http.Error(w, "posting to hytte failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	h.logf("bridge: %s: posted %s event to %s", route.Path, orDefault(event, route.Type), route.Channel)
	io.WriteString(w, "posted\n")
}

func (h *Handler) render(route *Route, event string, body []byte) (string, error) {
	if route.tmpl == nil {
		return route.adapter.format(event, body)
	}
	data, err := decodeAny(body)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	tmpl, err := route.tmpl.Clone()
	if err != nil {
		return "", err
	}
	tmpl.Funcs(template.FuncMap{"event": func() string { return event }})
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func decodeAny(body []byte) (any, error) {
	var data any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}
	return data, nil
}

// duplicate reports whether id was seen in the last 24h (and records it).
// bodyDedupWindow is how long an identical payload counts as a replay.
const bodyDedupWindow = time.Hour

func (h *Handler) duplicate(id string, window time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if t, ok := h.seen[id]; ok && now.Sub(t) < window {
		return true
	}
	if len(h.seen) > 5000 {
		for k, t := range h.seen {
			if now.Sub(t) > time.Hour {
				delete(h.seen, k)
			}
		}
	}
	h.seen[id] = now
	return false
}

// forget drops a delivery ID after a failed post so the sender's retry works.
func (h *Handler) forget(id, path string) {
	if id == "" {
		return
	}
	h.mu.Lock()
	delete(h.seen, path+"|"+id)
	h.mu.Unlock()
}

// ── Verification helpers ─────────────────────────────────────────────────────

// hmacHex checks a hex HMAC-SHA256 of body (with an optional "sha256=" prefix).
func hmacHex(sig string, body []byte, secret string) bool {
	sig = strings.TrimPrefix(strings.TrimSpace(sig), "sha256=")
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) != sha256.Size || secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

func equalToken(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// looksLikeUnexpandedEnv reports whether s appears to be an unexpanded
// shell-style environment variable placeholder such as ${SECRET} or $SECRET.
func looksLikeUnexpandedEnv(s string) bool {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "${") && strings.HasSuffix(s, "}") && len(s) > 3 {
		return true
	}
	if strings.HasPrefix(s, "$") && len(s) > 1 {
		for i := 1; i < len(s); i++ {
			c := s[i]
			if i == 1 && !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
				return false
			}
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
				return false
			}
		}
		return true
	}
	return false
}

// bearerOrBasic accepts "Authorization: Bearer <secret>", basic auth with
// the secret as password, or an X-Hytte-Token header.
func bearerOrBasic(r *http.Request, secret string) bool {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && equalToken(strings.TrimSpace(tok), secret) {
		return true
	}
	if _, pw, ok := r.BasicAuth(); ok && equalToken(pw, secret) {
		return true
	}
	return equalToken(r.Header.Get("X-Hytte-Token"), secret)
}
