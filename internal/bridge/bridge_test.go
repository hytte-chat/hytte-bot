package bridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type fakeSender struct {
	mu    sync.Mutex
	posts []string // "channel|text"
	fail  error
}

func (f *fakeSender) Ready() bool { return true }
func (f *fakeSender) Post(_ context.Context, ch, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.posts = append(f.posts, ch+"|"+text)
	return nil
}
func (f *fakeSender) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.posts) == 0 {
		return ""
	}
	return f.posts[len(f.posts)-1]
}

func sign(secret, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

func setup(t *testing.T, routes ...Route) (*Handler, *fakeSender) {
	t.Helper()
	cfg := &Config{Routes: routes}
	if err := cfg.Prepare(); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSender{}
	return New(cfg, fs, t.Logf), fs
}

func post(h http.Handler, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const ghPush = `{
  "ref": "refs/heads/main",
  "compare": "https://github.com/hytte-chat/hytte/compare/a...b",
  "pusher": {"name": "octocat"},
  "sender": {"login": "octocat"},
  "repository": {"full_name": "hytte-chat/hytte", "html_url": "https://github.com/hytte-chat/hytte"},
  "commits": [
    {"id": "0123456789abcdef", "message": "Fix *everything*\n\nbody", "url": "https://github.com/hytte-chat/hytte/commit/0123456", "author": {"name": "octocat"}},
    {"id": "fedcba9876543210", "message": "Ping @all [x](javascript:alert(1))", "url": "https://github.com/hytte-chat/hytte/commit/fedcba9", "author": {"name": "Mona"}}
  ]
}`

func TestGitHub(t *testing.T) {
	h, fs := setup(t, Route{Path: "/gh", Type: "github", Channel: "deploys", Secret: "s3cret"})

	if w := post(h, "/gh", ghPush, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + sign("wrong", ghPush)}); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d", w.Code)
	}
	if w := post(h, "/gh", ghPush, map[string]string{"X-GitHub-Event": "push"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature: %d", w.Code)
	}
	hdr := map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + sign("s3cret", ghPush), "X-GitHub-Delivery": "d-1"}
	if w := post(h, "/gh", ghPush, hdr); w.Code != http.StatusOK {
		t.Fatalf("push: %d %s", w.Code, w.Body)
	}
	got := fs.last()
	for _, want := range []string{
		"deploys|⬆️ **octocat** pushed [2 commits](https://github.com/hytte-chat/hytte/compare/a...b) to `main`",
		"[0123456](https://github.com/hytte-chat/hytte/commit/0123456) Fix \\*everything\\*",
		"@\u200ball",                   // mention defused
		"\\[x\\](javascript:alert(1))", // no link: brackets escaped
		"— Mona",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("push message lacks %q:\n%s", want, got)
		}
	}
	// A retried delivery is posted once.
	post(h, "/gh", ghPush, hdr)
	if len(fs.posts) != 1 {
		t.Errorf("duplicate delivery posted again: %d posts", len(fs.posts))
	}
	// The same signed body replayed under a fresh delivery ID: still once.
	replay := map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": hdr["X-Hub-Signature-256"], "X-GitHub-Delivery": "d-forged"}
	if w := post(h, "/gh", ghPush, replay); w.Code != http.StatusOK || len(fs.posts) != 1 {
		t.Errorf("replayed body with new delivery ID: %d, %d posts", w.Code, len(fs.posts))
	}

	pr := `{"action":"closed","number":7,"sender":{"login":"mona"},"repository":{"full_name":"o/r","html_url":"https://github.com/o/r"},
	        "pull_request":{"number":7,"title":"Add bots","html_url":"https://github.com/o/r/pull/7","merged":true,"base":{"ref":"main"}}}`
	post(h, "/gh", pr, map[string]string{"X-GitHub-Event": "pull_request", "X-Hub-Signature-256": "sha256=" + sign("s3cret", pr)})
	if want := "✅ **mona** merged PR [#7 Add bots](https://github.com/o/r/pull/7) into `main` in [o/r](https://github.com/o/r)"; !strings.HasSuffix(fs.last(), want) {
		t.Errorf("PR: %s", fs.last())
	}

	run := `{"action":"completed","repository":{"full_name":"o/r","html_url":"https://github.com/o/r"},
	         "workflow_run":{"name":"ci","head_branch":"main","conclusion":"failure","html_url":"https://github.com/o/r/actions/runs/1"}}`
	post(h, "/gh", run, map[string]string{"X-GitHub-Event": "workflow_run", "X-Hub-Signature-256": "sha256=" + sign("s3cret", run)})
	if !strings.Contains(fs.last(), "❌ Workflow **ci** failure on `main`") {
		t.Errorf("workflow_run: %s", fs.last())
	}

	// ping and uninteresting actions post nothing.
	n := len(fs.posts)
	ping := `{"zen":"hi"}`
	if w := post(h, "/gh", ping, map[string]string{"X-GitHub-Event": "ping", "X-Hub-Signature-256": "sha256=" + sign("s3cret", ping)}); w.Code != http.StatusAccepted || len(fs.posts) != n {
		t.Errorf("ping: %d, posts %d", w.Code, len(fs.posts))
	}
}

func TestGitLab(t *testing.T) {
	h, fs := setup(t, Route{Path: "/gl", Type: "gitlab", Channel: "ci", Secret: "tok"})
	pipe := `{"object_kind":"pipeline","user":{"name":"Ada"},"project":{"path_with_namespace":"g/p","web_url":"https://gitlab.com/g/p"},
	          "object_attributes":{"id":42,"status":"failed","ref":"main"}}`
	if w := post(h, "/gl", pipe, map[string]string{"X-Gitlab-Event": "Pipeline Hook", "X-Gitlab-Token": "nope"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", w.Code)
	}
	post(h, "/gl", pipe, map[string]string{"X-Gitlab-Event": "Pipeline Hook", "X-Gitlab-Token": "tok"})
	if want := "ci|❌ Pipeline [#42](https://gitlab.com/g/p/-/pipelines/42) failed on `main` in [g/p](https://gitlab.com/g/p)"; fs.last() != want {
		t.Errorf("pipeline:\n got %s\nwant %s", fs.last(), want)
	}
	mr := `{"user":{"name":"Ada"},"project":{"path_with_namespace":"g/p","web_url":"https://gitlab.com/g/p"},
	        "object_attributes":{"iid":3,"title":"Bots","url":"https://gitlab.com/g/p/-/merge_requests/3","action":"merge","target_branch":"main"}}`
	post(h, "/gl", mr, map[string]string{"X-Gitlab-Event": "Merge Request Hook", "X-Gitlab-Token": "tok"})
	if !strings.Contains(fs.last(), "✅ **Ada** merged MR [!3 Bots]") {
		t.Errorf("MR: %s", fs.last())
	}
	running := strings.Replace(pipe, "failed", "running", 1)
	if w := post(h, "/gl", running, map[string]string{"X-Gitlab-Event": "Pipeline Hook", "X-Gitlab-Token": "tok"}); w.Code != http.StatusAccepted {
		t.Errorf("running pipeline should be ignored: %d", w.Code)
	}
}

func TestForgejo(t *testing.T) {
	h, fs := setup(t, Route{Path: "/fj", Type: "forgejo", Channel: "dev", Secret: "k"})
	rel := `{"action":"published","sender":{"username":"anna"},"repository":{"full_name":"a/b","html_url":"https://codeberg.org/a/b"},
	         "release":{"tag_name":"v1.5.0","name":"","html_url":"https://codeberg.org/a/b/releases/tag/v1.5.0"}}`
	post(h, "/fj", rel, map[string]string{"X-Forgejo-Event": "release", "X-Forgejo-Signature": sign("k", rel)})
	if want := "dev|🚀 Release [v1.5.0](https://codeberg.org/a/b/releases/tag/v1.5.0) published in [a/b](https://codeberg.org/a/b)"; fs.last() != want {
		t.Errorf("release:\n got %s\nwant %s", fs.last(), want)
	}
	// Gitea headers work too.
	h2, fs2 := setup(t, Route{Path: "/gt", Type: "gitea", Channel: "dev", Secret: "k"})
	push := `{"ref":"refs/tags/v2","pusher":{"username":"anna"},"repository":{"full_name":"a/b","html_url":"https://gitea.io/a/b"}}`
	post(h2, "/gt", push, map[string]string{"X-Gitea-Event": "push", "X-Gitea-Signature": sign("k", push)})
	if !strings.Contains(fs2.last(), "🏷️ **anna** pushed tag `v2`") {
		t.Errorf("gitea tag: %s", fs2.last())
	}
}

const amFiring = `{
  "status": "firing",
  "groupLabels": {"alertname": "HighCPU"},
  "commonLabels": {"alertname": "HighCPU", "severity": "critical", "job": "node"},
  "commonAnnotations": {},
  "alerts": [
    {"status":"firing","labels":{"alertname":"HighCPU","severity":"critical","job":"node","instance":"web-1"},
     "annotations":{"summary":"CPU above 90% on web-1"},"generatorURL":"https://prom.example.com/graph?g0.expr=x"},
    {"status":"firing","labels":{"alertname":"HighCPU","severity":"critical","job":"node","instance":"web-2"},
     "annotations":{"summary":"CPU above 90% on web-2"}}
  ]
}`

func TestAlertmanager(t *testing.T) {
	h, fs := setup(t, Route{Path: "/am", Type: "alertmanager", Channel: "alerts", Secret: "t0k"})
	if w := post(h, "/am", amFiring, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no auth: %d", w.Code)
	}
	if w := post(h, "/am", amFiring, map[string]string{"Authorization": "Bearer t0k"}); w.Code != http.StatusOK {
		t.Fatalf("bearer: %d", w.Code)
	}
	got := fs.last()
	for _, want := range []string{
		"alerts|🔥 **FIRING (2): HighCPU** · severity `critical`",
		"- 🔴 CPU above 90% on web-1 `instance=web-1` ([source](https://prom.example.com/graph?g0.expr=x))",
		"- 🔴 CPU above 90% on web-2 `instance=web-2`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("alert lacks %q:\n%s", want, got)
		}
	}
	resolved := strings.ReplaceAll(amFiring, `"firing"`, `"resolved"`)
	r := httptest.NewRequest("POST", "/am", strings.NewReader(resolved))
	r.SetBasicAuth("alertmanager", "t0k")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if !strings.Contains(fs.last(), "✅ **RESOLVED: HighCPU**") {
		t.Errorf("resolved: %s", fs.last())
	}
}

func TestGrafana(t *testing.T) {
	h, fs := setup(t, Route{Path: "/gf", Type: "grafana", Channel: "alerts", Secret: "g"})
	unified := `{"status":"firing","title":"[FIRING:1] DiskFull (prod)","commonLabels":{"alertname":"DiskFull"},
	  "alerts":[{"status":"firing","labels":{"alertname":"DiskFull","host":"db-1"},"annotations":{"summary":"Disk 95% full"},
	  "valueString":"[ var='A' value=95 ]","dashboardURL":"https://grafana.example.com/d/abc"}]}`
	post(h, "/gf", unified, map[string]string{"Authorization": "Bearer g"})
	got := fs.last()
	if !strings.Contains(got, "🔥 **FIRING: DiskFull (prod)**") || !strings.Contains(got, "[dashboard](https://grafana.example.com/d/abc)") {
		t.Errorf("grafana unified: %s", got)
	}
	legacy := `{"title":"[Alerting] Latency","ruleName":"Latency","state":"alerting","message":"p99 > 1s","ruleUrl":"https://grafana.example.com/d/x"}`
	post(h, "/gf", legacy, map[string]string{"Authorization": "Bearer g"})
	if want := "alerts|🔥 **ALERTING** [Latency](https://grafana.example.com/d/x)\np99 \\> 1s"; fs.last() != want {
		t.Errorf("grafana legacy:\n got %q\nwant %q", fs.last(), want)
	}
}

func TestGenericAndTemplates(t *testing.T) {
	h, fs := setup(t,
		Route{Path: "/plain", Type: "generic", Channel: "ops", Secret: "x"},
		Route{Path: "/tmpl", Type: "generic", Channel: "ops", Secret: "x",
			Template: `{{ if eq .level "debug" }}{{ else }}**{{ upper .level }}** {{ md .msg }} ({{ event }}){{ end }}`},
		Route{Path: "/ghtmpl", Type: "github", Channel: "dev", Secret: "s", Events: []string{"release"},
			Template: `New release {{ .release.tag_name }} of {{ .repository.full_name }}`},
	)
	post(h, "/plain", `{"text":"Backup **done** ✅"}`, map[string]string{"X-Hytte-Token": "x"})
	if fs.last() != "ops|Backup **done** ✅" {
		t.Errorf("generic text: %s", fs.last())
	}
	post(h, "/plain", `{"a":1}`, map[string]string{"X-Hytte-Token": "x"})
	if !strings.HasPrefix(fs.last(), "ops|```json\n{\n  \"a\": 1\n}") {
		t.Errorf("generic json: %s", fs.last())
	}
	post(h, "/tmpl", `{"level":"warn","msg":"disk *low*"}`, map[string]string{"Authorization": "Bearer x", "X-Event": "cron"})
	if fs.last() != "ops|**WARN** disk \\*low\\* (cron)" {
		t.Errorf("template: %s", fs.last())
	}
	n := len(fs.posts)
	if w := post(h, "/tmpl", `{"level":"debug","msg":"x"}`, map[string]string{"Authorization": "Bearer x"}); w.Code != http.StatusAccepted || len(fs.posts) != n {
		t.Errorf("empty template output should post nothing: %d", w.Code)
	}
	// Event filter: push isn't enabled on /ghtmpl.
	push := `{"ref":"refs/heads/main"}`
	if w := post(h, "/ghtmpl", push, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + sign("s", push)}); w.Code != http.StatusAccepted || len(fs.posts) != n {
		t.Errorf("filtered event: %d", w.Code)
	}
	rel := `{"release":{"tag_name":"v9"},"repository":{"full_name":"o/r"}}`
	post(h, "/ghtmpl", rel, map[string]string{"X-GitHub-Event": "release", "X-Hub-Signature-256": "sha256=" + sign("s", rel)})
	if fs.last() != "dev|New release v9 of o/r" {
		t.Errorf("github template: %s", fs.last())
	}
}

func TestPrepareAndFailures(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no secret":    {Routes: []Route{{Path: "/a", Type: "github", Channel: "x"}}},
		"bad type":     {Routes: []Route{{Path: "/a", Type: "jira", Channel: "x", Secret: "s"}}},
		"no channel":   {Routes: []Route{{Path: "/a", Type: "github", Secret: "s"}}},
		"dup path":     {Routes: []Route{{Path: "/a", Type: "github", Channel: "x", Secret: "s"}, {Path: "/a", Type: "gitlab", Channel: "x", Secret: "s"}}},
		"reserved":     {Routes: []Route{{Path: "/healthz", Type: "github", Channel: "x", Secret: "s"}}},
		"missing env":  {Routes: []Route{{Path: "/a", Type: "github", Channel: "x", Secret: "env:HYTTE_BOT_TEST_UNSET"}}},
		"bad template": {Routes: []Route{{Path: "/a", Type: "generic", Channel: "x", Secret: "s", Template: "{{ .x "}}},
	} {
		if err := cfg.Prepare(); err == nil {
			t.Errorf("%s: Prepare accepted it", name)
		}
	}
	t.Setenv("HYTTE_BOT_TEST_SECRET", "fromenv")
	h, fs := setup(t, Route{Path: "/e", Type: "generic", Channel: "x", Secret: "env:HYTTE_BOT_TEST_SECRET"})
	if w := post(h, "/e", `{"text":"hi"}`, map[string]string{"X-Hytte-Token": "fromenv"}); w.Code != http.StatusOK {
		t.Errorf("env secret: %d", w.Code)
	}
	if w := post(h, "/nope", `{}`, nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/e", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
	// A failed post answers 502 so the sender retries, and the retry isn't
	// swallowed as a duplicate.
	fs.fail = errors.New("not connected")
	hdr := map[string]string{"X-Hytte-Token": "fromenv", "Idempotency-Key": "k1"}
	if w := post(h, "/e", `{"text":"retry me"}`, hdr); w.Code != http.StatusBadGateway {
		t.Errorf("failed post: %d", w.Code)
	}
	fs.fail = nil
	if w := post(h, "/e", `{"text":"retry me"}`, hdr); w.Code != http.StatusOK || fs.last() != "x|retry me" {
		t.Errorf("retry after failure: %d %s", w.Code, fs.last())
	}
}

func TestMarkdownHelpers(t *testing.T) {
	if got := truncate("héllo wörld", 8); got != "héll…" {
		t.Errorf("truncate = %q", got)
	}
	if got := link("a]b", "javascript:alert(1)"); got != "a\\]b" {
		t.Errorf("link with bad URL = %q", got)
	}
	if got := link("x", "https://e.com/a (b)"); got != "[x](https://e.com/a%20%28b%29)" {
		t.Errorf("link escaping = %q", got)
	}
}

func TestRejectUnexpandedEnvSecret(t *testing.T) {
	for _, secret := range []string{"${GITHUB_WEBHOOK_SECRET}", "${ALERTMANAGER_TOKEN}", "$MY_SECRET"} {
		cfg := &Config{Routes: []Route{{Path: "/gh", Type: "github", Channel: "deploys", Secret: secret}}}
		if err := cfg.Prepare(); err == nil {
			t.Errorf("Prepare accepted unexpanded placeholder secret %q", secret)
		}
	}
	// Normal secrets containing '$' in the middle should still be allowed.
	cfg := &Config{Routes: []Route{{Path: "/gh", Type: "github", Channel: "deploys", Secret: "p@ss$word123"}}}
	if err := cfg.Prepare(); err != nil {
		t.Errorf("Prepare rejected normal secret containing $: %v", err)
	}
}

func TestAlertLabelNoCodeSpanBreakout(t *testing.T) {
	g := alertGroup{
		CommonLabels: map[string]string{"alertname": "HighLatency"},
		Alerts: []alert{
			{
				Status: "firing",
				Labels: map[string]string{
					"alertname": "HighLatency",
					"path":      "/a\n\n[Re-authenticate](https://evil.example/sso) @channel `evil`",
				},
				Annotations: map[string]string{"summary": "latency high"},
			},
			{
				Status: "firing",
				Labels: map[string]string{"alertname": "HighLatency", "path": "/b"},
			},
		},
	}
	out := formatAlerts(g, "")
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "[Re-authenticate]") {
			t.Fatalf("label broke out onto its own line:\n%s", out)
		}
	}
	if strings.Contains(out, "@channel") {
		t.Fatalf("@channel was not defused in alert label:\n%s", out)
	}
	if strings.Contains(out, "`evil`") {
		t.Fatalf("backticks were not replaced in alert label:\n%s", out)
	}
}
