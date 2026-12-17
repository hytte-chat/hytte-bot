package bridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ── GitHub ───────────────────────────────────────────────────────────────────

type githubAdapter struct{}

func (githubAdapter) verify(r *http.Request, body []byte, secret string) bool {
	return hmacHex(r.Header.Get("X-Hub-Signature-256"), body, secret)
}
func (githubAdapter) event(r *http.Request, _ []byte) string { return r.Header.Get("X-GitHub-Event") }
func (githubAdapter) delivery(r *http.Request) string        { return r.Header.Get("X-GitHub-Delivery") }

type ghUser struct {
	Login    string `json:"login"`
	Username string `json:"username"` // Forgejo/Gitea
	Name     string `json:"name"`     // GitHub's "pusher"
}

func (u ghUser) name() string {
	switch {
	case u.Login != "":
		return u.Login
	case u.Username != "":
		return u.Username
	}
	return u.Name
}

type ghRepo struct {
	FullName string `json:"full_name"`
	HTMLURL  string `json:"html_url"`
}

type ghPayload struct {
	Action       string   `json:"action"`
	Ref          string   `json:"ref"`
	Deleted      bool     `json:"deleted"`
	Compare      string   `json:"compare"`     // GitHub
	CompareURL   string   `json:"compare_url"` // Forgejo/Gitea
	Commits      []commit `json:"commits"`
	TotalCommits int      `json:"total_commits"` // Forgejo/Gitea
	Pusher       ghUser   `json:"pusher"`
	Sender       ghUser   `json:"sender"`
	Repository   ghRepo   `json:"repository"`
	Number       int      `json:"number"`

	PullRequest *struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
		Merged  bool   `json:"merged"`
		Draft   bool   `json:"draft"`
		Base    struct {
			Ref string `json:"ref"`
		} `json:"base"`
	} `json:"pull_request"`
	Issue *struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
	} `json:"issue"`
	Release *struct {
		TagName    string `json:"tag_name"`
		Name       string `json:"name"`
		HTMLURL    string `json:"html_url"`
		Prerelease bool   `json:"prerelease"`
	} `json:"release"`
	WorkflowRun *struct {
		Name       string `json:"name"`
		HeadBranch string `json:"head_branch"`
		Conclusion string `json:"conclusion"`
		HTMLURL    string `json:"html_url"`
		Event      string `json:"event"`
	} `json:"workflow_run"`
}

func (githubAdapter) format(event string, body []byte) (string, error) {
	var p ghPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return "", err
	}
	return formatGitHubLike(event, p), nil
}

func formatGitHubLike(event string, p ghPayload) string {
	repo := link(p.Repository.FullName, p.Repository.HTMLURL)
	who := p.Sender.name()
	switch event {
	case "push":
		pusher := p.Pusher.name()
		if pusher == "" {
			pusher = who
		}
		if pusher == "" {
			pusher = "someone"
		}
		cmp := p.Compare
		if cmp == "" {
			cmp = p.CompareURL
		}
		return pushText(pusher, p.Repository.FullName, p.Repository.HTMLURL, p.Ref, cmp, p.Commits, p.TotalCommits, p.Deleted)

	case "pull_request":
		pr := p.PullRequest
		if pr == nil {
			return ""
		}
		title := link(fmt.Sprintf("#%d %s", pr.Number, pr.Title), pr.HTMLURL)
		switch p.Action {
		case "opened":
			if pr.Draft {
				return fmt.Sprintf("📝 **%s** opened draft PR %s in %s", mdInline(who), title, repo)
			}
			return fmt.Sprintf("🔀 **%s** opened PR %s in %s", mdInline(who), title, repo)
		case "ready_for_review":
			return fmt.Sprintf("🔀 **%s** marked PR %s ready for review in %s", mdInline(who), title, repo)
		case "reopened":
			return fmt.Sprintf("🔁 **%s** reopened PR %s in %s", mdInline(who), title, repo)
		case "closed":
			if pr.Merged {
				return fmt.Sprintf("✅ **%s** merged PR %s into `%s` in %s", mdInline(who), title, mdInline(pr.Base.Ref), repo)
			}
			return fmt.Sprintf("🚫 **%s** closed PR %s in %s", mdInline(who), title, repo)
		}

	case "issues":
		is := p.Issue
		if is == nil {
			return ""
		}
		title := link(fmt.Sprintf("#%d %s", is.Number, is.Title), is.HTMLURL)
		switch p.Action {
		case "opened":
			return fmt.Sprintf("🐛 **%s** opened issue %s in %s", mdInline(who), title, repo)
		case "closed":
			return fmt.Sprintf("☑️ **%s** closed issue %s in %s", mdInline(who), title, repo)
		case "reopened":
			return fmt.Sprintf("🔁 **%s** reopened issue %s in %s", mdInline(who), title, repo)
		}

	case "release":
		rel := p.Release
		if rel == nil || (p.Action != "published" && p.Action != "released") {
			return ""
		}
		name := rel.Name
		if name == "" {
			name = rel.TagName
		}
		kind := "Release"
		if rel.Prerelease {
			kind = "Pre-release"
		}
		return fmt.Sprintf("🚀 %s %s published in %s", kind, link(name, rel.HTMLURL), repo)

	case "workflow_run":
		run := p.WorkflowRun
		if run == nil || p.Action != "completed" {
			return ""
		}
		icon := map[string]string{"success": "✅", "failure": "❌", "cancelled": "⚪", "timed_out": "⏱️"}[run.Conclusion]
		if icon == "" {
			icon = "ℹ️"
		}
		return fmt.Sprintf("%s Workflow **%s** %s on `%s` in %s (%s)", icon, mdInline(run.Name),
			mdInline(strings.ReplaceAll(run.Conclusion, "_", " ")), mdInline(run.HeadBranch), repo, link("run", run.HTMLURL))
	}
	return ""
}

// ── Forgejo / Gitea ──────────────────────────────────────────────────────────

type forgejoAdapter struct{}

func (forgejoAdapter) verify(r *http.Request, body []byte, secret string) bool {
	sig := r.Header.Get("X-Forgejo-Signature")
	if sig == "" {
		sig = r.Header.Get("X-Gitea-Signature")
	}
	return hmacHex(sig, body, secret)
}

func (forgejoAdapter) event(r *http.Request, _ []byte) string {
	if e := r.Header.Get("X-Forgejo-Event"); e != "" {
		return e
	}
	return r.Header.Get("X-Gitea-Event")
}

func (forgejoAdapter) delivery(r *http.Request) string {
	if d := r.Header.Get("X-Forgejo-Delivery"); d != "" {
		return d
	}
	return r.Header.Get("X-Gitea-Delivery")
}

func (forgejoAdapter) format(event string, body []byte) (string, error) {
	var p ghPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return "", err
	}
	return formatGitHubLike(event, p), nil
}

// ── GitLab ───────────────────────────────────────────────────────────────────

type gitlabAdapter struct{}

func (gitlabAdapter) verify(r *http.Request, _ []byte, secret string) bool {
	return equalToken(r.Header.Get("X-Gitlab-Token"), secret)
}
func (gitlabAdapter) event(r *http.Request, _ []byte) string { return r.Header.Get("X-Gitlab-Event") }
func (gitlabAdapter) delivery(r *http.Request) string {
	if id := r.Header.Get("X-Gitlab-Event-UUID"); id != "" {
		return id
	}
	return r.Header.Get("X-Gitlab-Webhook-UUID") + r.Header.Get("Idempotency-Key")
}

type glPayload struct {
	UserName     string   `json:"user_name"`
	UserUsername string   `json:"user_username"`
	Ref          string   `json:"ref"`
	Before       string   `json:"before"`
	After        string   `json:"after"`
	Commits      []commit `json:"commits"`
	TotalCommits int      `json:"total_commits_count"`
	User         struct {
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"user"`
	Project struct {
		PathWithNamespace string `json:"path_with_namespace"`
		WebURL            string `json:"web_url"`
	} `json:"project"`
	ObjectAttributes struct {
		IID          int    `json:"iid"`
		ID           int    `json:"id"`
		Title        string `json:"title"`
		URL          string `json:"url"`
		Action       string `json:"action"`
		Status       string `json:"status"`
		Ref          string `json:"ref"`
		Tag          bool   `json:"tag"`
		TargetBranch string `json:"target_branch"`
		Draft        bool   `json:"draft"`
	} `json:"object_attributes"`
	// Release Hook
	Action string `json:"action"`
	Name   string `json:"name"`
	Tag    string `json:"tag"`
	URL    string `json:"url"`
}

func (gitlabAdapter) format(event string, body []byte) (string, error) {
	var p glPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return "", err
	}
	repo := link(p.Project.PathWithNamespace, p.Project.WebURL)
	who := p.User.Name
	if who == "" {
		who = p.UserName
	}
	oa := p.ObjectAttributes
	switch event {
	case "Push Hook", "Tag Push Hook":
		deleted := p.After != "" && strings.Trim(p.After, "0") == ""
		cmp := ""
		if p.Project.WebURL != "" && p.Before != "" && strings.Trim(p.Before, "0") != "" && !deleted {
			cmp = fmt.Sprintf("%s/-/compare/%s...%s", p.Project.WebURL, p.Before, p.After)
		}
		return pushText(who, p.Project.PathWithNamespace, p.Project.WebURL, p.Ref, cmp, p.Commits, p.TotalCommits, deleted), nil

	case "Merge Request Hook":
		title := link(fmt.Sprintf("!%d %s", oa.IID, oa.Title), oa.URL)
		switch oa.Action {
		case "open":
			if oa.Draft {
				return fmt.Sprintf("📝 **%s** opened draft MR %s in %s", mdInline(who), title, repo), nil
			}
			return fmt.Sprintf("🔀 **%s** opened MR %s in %s", mdInline(who), title, repo), nil
		case "reopen":
			return fmt.Sprintf("🔁 **%s** reopened MR %s in %s", mdInline(who), title, repo), nil
		case "merge":
			return fmt.Sprintf("✅ **%s** merged MR %s into `%s` in %s", mdInline(who), title, mdInline(oa.TargetBranch), repo), nil
		case "close":
			return fmt.Sprintf("🚫 **%s** closed MR %s in %s", mdInline(who), title, repo), nil
		}

	case "Issue Hook":
		title := link(fmt.Sprintf("#%d %s", oa.IID, oa.Title), oa.URL)
		switch oa.Action {
		case "open":
			return fmt.Sprintf("🐛 **%s** opened issue %s in %s", mdInline(who), title, repo), nil
		case "close":
			return fmt.Sprintf("☑️ **%s** closed issue %s in %s", mdInline(who), title, repo), nil
		case "reopen":
			return fmt.Sprintf("🔁 **%s** reopened issue %s in %s", mdInline(who), title, repo), nil
		}

	case "Pipeline Hook":
		icon := map[string]string{"success": "✅", "failed": "❌", "canceled": "⚪"}[oa.Status]
		if icon == "" {
			return "", nil // running, pending, created, ...
		}
		url := ""
		if p.Project.WebURL != "" && oa.ID > 0 {
			url = fmt.Sprintf("%s/-/pipelines/%d", p.Project.WebURL, oa.ID)
		}
		return fmt.Sprintf("%s Pipeline %s %s on `%s` in %s", icon, link(fmt.Sprintf("#%d", oa.ID), url), mdInline(oa.Status), mdInline(oa.Ref), repo), nil

	case "Release Hook":
		if p.Action != "create" {
			return "", nil
		}
		name := p.Name
		if name == "" {
			name = p.Tag
		}
		return fmt.Sprintf("🚀 Release %s published in %s", link(name, p.URL), repo), nil
	}
	return "", nil
}
