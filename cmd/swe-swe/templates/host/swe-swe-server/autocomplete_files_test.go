package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileCompletionsStayInTheRepo(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	for _, f := range []string{"repo/tasks/readme.md", "repo/cmd/templates/host/key.txt", "repo/.github/ci.yml",
		"repo-two/tasks.md", "outside/tasks.md"} {
		path := filepath.Join(base, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ query, want string }{
		{"task", "tasks tasks/readme.md cmd/templates/host/key.txt"}, // together first, then scattered
		{"TASKS/R", "tasks/readme.md"},
		{"ci.yml", ".github/ci.yml"},
		{"nothing-like-it", ""},
		{"../outside/tasks", ""},
		{repo + "/tasks/r", "tasks/readme.md"},
		{repo + "/.git", ".github .github/ci.yml"},
		{repo + "/tasks/../../outside/t", ""},
		{repo + "/link/t", ""}, // the link itself does not match, its target is not read
		{base + "/outside/t", ""},
		{base + "/repo-two/t", ""},
		{"/etc/pass", ""},
	} {
		var got []string
		for _, item := range fileCompletions(repo, c.query) {
			if !strings.HasPrefix(item.V, repo+"/") {
				t.Errorf("%q lists %s, outside the repo", c.query, item.V)
			}
			got = append(got, strings.TrimPrefix(item.V, repo+"/"))
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%q = %q, want %q", c.query, got, c.want)
		}
	}
	for _, query := range []string{"", "/", filepath.Dir(repo)} {
		if got := fileCompletions(repo, query); len(got) != 9 {
			t.Errorf("%q = %d entries, want the whole repo: %v", query, len(got), got)
		}
	}
}

// "@" follows the menu, starts nothing, and takes only a repo the menu offers.
func TestHomepageFilesFollowThePickedRepo(t *testing.T) {
	workspace, repo := homepageRepos(t)
	homepageSessions(t)
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"}, assistantPair{Repo: repo, Agent: "claude"})
	for _, dir := range []string{workspace, repo} {
		if err := os.WriteFile(filepath.Join(dir, "same-name.md"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(dir, trigger string) (int, string) {
		body, _ := json.Marshal(map[string]string{"repo": dir, "assistant": "claude", "trigger": trigger, "query": "same-name"})
		w := homepageReq("POST", "/api/homepage/assistant/complete", string(body))
		var got autocompleteResponse
		json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, strings.Join(itemVs(got.Results), " ")
	}
	for _, dir := range []string{workspace, repo} {
		if code, got := ask(dir, "@"); code != 200 || got != filepath.Join(dir, "same-name.md") {
			t.Errorf("%s = %d %q", dir, code, got)
		}
	}
	if code, _ := ask(filepath.Dir(repo), "@"); code != 400 {
		t.Errorf("a folder that is not offered = %d", code)
	}
	if code, _ := ask(repo, "!"); code != 400 {
		t.Errorf("unknown trigger = %d", code)
	}
	if len(allSessions()) != 0 {
		t.Error("listing files started a session")
	}
}
