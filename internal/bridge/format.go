package bridge

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/template"
	"unicode/utf8"
)

// funcs are available in route templates.
var funcs = template.FuncMap{
	"event":     func() string { return "" }, // replaced per request
	"md":        md,
	"firstLine": firstLine,
	"trunc":     func(n int, s string) string { return truncate(s, n) },
	"short":     shortSHA,
	"upper":     strings.ToUpper,
	"lower":     strings.ToLower,
	"join": func(sep string, v any) string {
		switch l := v.(type) {
		case []string:
			return strings.Join(l, sep)
		case []any:
			parts := make([]string, len(l))
			for i, x := range l {
				parts[i] = fmt.Sprint(x)
			}
			return strings.Join(parts, sep)
		}
		return fmt.Sprint(v)
	},
	"default": func(def, v any) any {
		if v == nil || v == "" {
			return def
		}
		return v
	},
	"json": func(v any) string {
		b, _ := json.MarshalIndent(v, "", "  ")
		return string(b)
	},
}

// md escapes untrusted text for Markdown and defuses @mentions, so webhook
// content (commit messages, alert labels) can't format the message, inject
// links or ping people. Only characters that can start formatting are
// escaped ("#" only at the start of a line), to keep the source readable.
func md(s string) string { return escape(s, true) }

func escape(s string, lineStart bool) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case strings.ContainsRune("\\`*_[]<>~|", r), r == '#' && lineStart:
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '@':
			b.WriteString("@\u200b")
		case r == '\r':
			continue
		default:
			b.WriteRune(r)
		}
		lineStart = r == '\n' || (lineStart && (r == ' ' || r == '\t'))
	}
	return b.String()
}

// mdInline is md for single-line contexts (newlines become spaces).
func mdInline(s string) string { return escape(strings.Join(strings.Fields(s), " "), false) }

// mdCodeInline sanitizes untrusted text for use inside a Markdown inline code
// span (`...`): strips control characters, collapses whitespace/newlines so
// blank lines cannot close the span, replaces backticks, and defuses @mentions.
func mdCodeInline(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '`':
			b.WriteByte('\'')
		case r == '@':
			b.WriteString("@\u200b")
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteByte(' ')
			}
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// shortSHA is the 7-character abbreviation of a commit ID.
func shortSHA(id string) string { return id[:min(7, len(id))] }

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// truncate shortens s to at most n bytes on a rune boundary, adding "…".
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 3 {
		return s[:n]
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// link renders [text](url) with escaped text; a bad or empty URL gives text.
func link(text, url string) string {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return mdInline(text)
	}
	return "[" + mdInline(text) + "](" + strings.NewReplacer("(", "%28", ")", "%29", " ", "%20").Replace(url) + ")"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// commit is the shared shape of a pushed commit (GitHub, GitLab, Forgejo).
type commit struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	URL     string `json:"url"`
	Author  struct {
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"author"`
}

// pushText formats a branch or tag push.
func pushText(who, repo, repoURL, ref, compareURL string, commits []commit, total int, deleted bool) string {
	name, isTag := strings.CutPrefix(ref, "refs/tags/")
	if !isTag {
		name = strings.TrimPrefix(ref, "refs/heads/")
	}
	where := link(repo, repoURL)
	switch {
	case deleted && isTag:
		return fmt.Sprintf("🗑️ **%s** deleted tag `%s` in %s", mdInline(who), mdInline(name), where)
	case deleted:
		return fmt.Sprintf("🗑️ **%s** deleted branch `%s` in %s", mdInline(who), mdInline(name), where)
	case isTag:
		return fmt.Sprintf("🏷️ **%s** pushed tag `%s` to %s", mdInline(who), mdInline(name), where)
	}
	if total < len(commits) {
		total = len(commits)
	}
	if total == 0 {
		return ""
	}
	var b strings.Builder
	head := plural(total, "commit", "commits")
	if compareURL != "" {
		head = link(head, compareURL)
	}
	fmt.Fprintf(&b, "⬆️ **%s** pushed %s to `%s` in %s", mdInline(who), head, mdInline(name), where)
	shown := commits
	if len(shown) > 5 {
		shown = shown[len(shown)-5:]
	}
	for _, c := range shown {
		author := c.Author.Name
		if author == "" {
			author = c.Author.Username
		}
		fmt.Fprintf(&b, "\n- %s %s", link(shortSHA(c.ID), c.URL), mdInline(truncate(firstLine(c.Message), 120)))
		if author != "" && author != who {
			fmt.Fprintf(&b, " — %s", mdInline(author))
		}
	}
	if total > len(shown) {
		fmt.Fprintf(&b, "\n- … and %d more", total-len(shown))
	}
	return b.String()
}
