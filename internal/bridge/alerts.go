package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// ── Prometheus Alertmanager ──────────────────────────────────────────────────

type alertmanagerAdapter struct{}

func (alertmanagerAdapter) verify(r *http.Request, _ []byte, secret string) bool {
	return bearerOrBasic(r, secret)
}

func (alertmanagerAdapter) event(_ *http.Request, body []byte) string {
	var p struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(body, &p)
	return p.Status // "firing" or "resolved"
}

func (alertmanagerAdapter) delivery(*http.Request) string { return "" }

type alert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	GeneratorURL string            `json:"generatorURL"`
	// Grafana additions
	ValueString  string `json:"valueString"`
	DashboardURL string `json:"dashboardURL"`
	PanelURL     string `json:"panelURL"`
	SilenceURL   string `json:"silenceURL"`
}

type alertGroup struct {
	Status            string            `json:"status"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	Alerts            []alert           `json:"alerts"`
	// Grafana unified alerting
	Title string `json:"title"`
}

func (alertmanagerAdapter) format(_ string, body []byte) (string, error) {
	var g alertGroup
	if err := json.Unmarshal(body, &g); err != nil {
		return "", err
	}
	return formatAlerts(g, ""), nil
}

// formatAlerts renders an alert group: a headline with the state and name,
// then one line per alert (up to 10) with its summary and identifying labels.
func formatAlerts(g alertGroup, title string) string {
	if len(g.Alerts) == 0 {
		return ""
	}
	firing, resolved := 0, 0
	for _, a := range g.Alerts {
		if a.Status == "resolved" {
			resolved++
		} else {
			firing++
		}
	}
	name := g.CommonLabels["alertname"]
	if name == "" {
		name = g.GroupLabels["alertname"]
	}
	if title == "" {
		title = name
	}
	if title == "" {
		title = "Alert"
	}
	var b strings.Builder
	if firing > 0 {
		fmt.Fprintf(&b, "🔥 **FIRING")
		if len(g.Alerts) > 1 {
			fmt.Fprintf(&b, " (%d)", firing)
		}
		fmt.Fprintf(&b, ": %s**", mdInline(title))
	} else {
		fmt.Fprintf(&b, "✅ **RESOLVED: %s**", mdInline(title))
	}
	if sev := g.CommonLabels["severity"]; sev != "" {
		fmt.Fprintf(&b, " · severity `%s`", mdInline(sev))
	}
	if firing > 0 && resolved > 0 {
		fmt.Fprintf(&b, " · %d resolved", resolved)
	}
	if s := g.CommonAnnotations["summary"]; s != "" && len(g.Alerts) > 1 {
		fmt.Fprintf(&b, "\n%s", md(s))
	}
	shown := g.Alerts
	if len(shown) > 10 {
		shown = shown[:10]
	}
	for _, a := range shown {
		icon := "🔴"
		if a.Status == "resolved" {
			icon = "🟢"
		}
		text := a.Annotations["summary"]
		if text == "" {
			text = a.Annotations["description"]
		}
		if text == "" {
			text = a.Annotations["message"]
		}
		if text == "" && len(g.Alerts) == 1 {
			text = g.CommonAnnotations["description"]
		}
		fmt.Fprintf(&b, "\n- %s %s", icon, mdInline(truncate(text, 300)))
		if lbl := labelSummary(a.Labels, g.CommonLabels); lbl != "" {
			fmt.Fprintf(&b, " `%s`", strings.ReplaceAll(lbl, "`", "'"))
		}
		if a.ValueString != "" {
			fmt.Fprintf(&b, " — %s", mdInline(truncate(a.ValueString, 200)))
		}
		var links []string
		for _, l := range []struct{ name, url string }{
			{"source", a.GeneratorURL}, {"dashboard", a.DashboardURL}, {"panel", a.PanelURL}, {"silence", a.SilenceURL},
		} {
			if strings.HasPrefix(l.url, "http") {
				links = append(links, link(l.name, l.url))
			}
		}
		if len(links) > 0 {
			fmt.Fprintf(&b, " (%s)", strings.Join(links, " · "))
		}
	}
	if len(g.Alerts) > len(shown) {
		fmt.Fprintf(&b, "\n- … and %d more", len(g.Alerts)-len(shown))
	}
	return b.String()
}

// labelSummary lists the labels that tell alerts of a group apart.
func labelSummary(labels, common map[string]string) string {
	var keys []string
	for k, v := range labels {
		if k == "alertname" || k == "__alert_rule_uid__" || common[k] == v {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 4 {
		keys = keys[:4]
	}
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + labels[k]
	}
	return truncate(strings.Join(parts, " "), 160)
}

// ── Grafana ──────────────────────────────────────────────────────────────────

type grafanaAdapter struct{}

func (grafanaAdapter) verify(r *http.Request, _ []byte, secret string) bool {
	return bearerOrBasic(r, secret)
}

func (grafanaAdapter) event(_ *http.Request, body []byte) string {
	var p struct {
		Status string `json:"status"`
		State  string `json:"state"`
	}
	_ = json.Unmarshal(body, &p)
	if p.Status != "" {
		return p.Status
	}
	return p.State
}

func (grafanaAdapter) delivery(*http.Request) string { return "" }

func (grafanaAdapter) format(_ string, body []byte) (string, error) {
	var g alertGroup
	if err := json.Unmarshal(body, &g); err != nil {
		return "", err
	}
	if len(g.Alerts) > 0 {
		// Unified alerting (Grafana 8+): Alertmanager-compatible.
		title := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(g.Title, "[FIRING:"), "[RESOLVED]"))
		if i := strings.Index(title, "] "); i >= 0 && strings.HasPrefix(g.Title, "[FIRING:") {
			title = title[i+2:]
		}
		return formatAlerts(g, title), nil
	}
	// Legacy dashboard alerting.
	var l struct {
		Title    string `json:"title"`
		RuleName string `json:"ruleName"`
		State    string `json:"state"`
		Message  string `json:"message"`
		RuleURL  string `json:"ruleUrl"`
	}
	if err := json.Unmarshal(body, &l); err != nil {
		return "", err
	}
	icon := map[string]string{"alerting": "🔥", "ok": "✅", "no_data": "❔"}[l.State]
	if icon == "" {
		icon = "ℹ️"
	}
	name := l.RuleName
	if name == "" {
		name = l.Title
	}
	out := fmt.Sprintf("%s **%s** %s", icon, strings.ToUpper(mdInline(l.State)), link(name, l.RuleURL))
	if l.Message != "" {
		out += "\n" + md(truncate(l.Message, 1000))
	}
	return out, nil
}

// ── Generic JSON ─────────────────────────────────────────────────────────────

type genericAdapter struct{}

func (genericAdapter) verify(r *http.Request, _ []byte, secret string) bool {
	return bearerOrBasic(r, secret)
}

func (genericAdapter) event(r *http.Request, _ []byte) string {
	return r.Header.Get("X-Event")
}

func (genericAdapter) delivery(r *http.Request) string {
	return r.Header.Get("Idempotency-Key")
}

// format without a template posts a top-level "text", "message" or
// "content" field as Markdown (trusted: the sender holds the secret), or the
// payload as a JSON code block.
func (genericAdapter) format(_ string, body []byte) (string, error) {
	data, err := decodeAny(body)
	if err != nil {
		// Plain text bodies are posted as they are.
		return string(bytes.TrimSpace(body)), nil
	}
	if m, ok := data.(map[string]any); ok {
		for _, k := range []string{"text", "message", "content"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return s, nil
			}
		}
	}
	pretty, _ := json.MarshalIndent(data, "", "  ")
	return "```json\n" + truncate(string(pretty), MaxText-20) + "\n```", nil
}
