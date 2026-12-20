package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/1etu/gitdraw/ai"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// seedRemote builds a bare "GitHub" repository that already has history.
func seedRemote(t *testing.T) (remoteURL, bare string) {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = Test User\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", home)
	t.Setenv("GITDRAW_CONFIG_DIR", filepath.Join(home, "gd"))

	root := t.TempDir()
	bare = filepath.Join(root, "remote.git")
	run(t, root, "init", "--bare", "-b", "main", bare)
	work := filepath.Join(root, "work")
	run(t, root, "clone", bare, work)
	write(t, work, "README.md", "# Hello\n")
	write(t, work, "docs/my notes.md", "notes\n")
	write(t, work, "requirements.txt", "flask\n")
	write(t, work, "src/main.go", "package main\n")
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "first real commit")
	write(t, work, "src/util.go", "package main\n")
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "second real commit")
	run(t, work, "push", "origin", "main")
	return "file://" + bare, bare
}

func aiMock(t *testing.T) ai.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msgs := []string{"feat: alpha", "fix: beta", "docs: gamma", "chore: delta", "refactor: epsilon", "perf: zeta"}
		b, _ := json.Marshal(msgs)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(b)}}}})
	}))
	t.Cleanup(srv.Close)
	return ai.Config{BaseURL: srv.URL + "/v1", Model: "m", APIKey: "k"}
}

func baseReq(remote string, cfg ai.Config) GenerateRequest {
	year := time.Now().Year() - 1
	return GenerateRequest{
		Points: []ai.Cell{
			{Week: 10, Day: 2, Level: 4},
			{Week: 11, Day: 3, Level: 2},
			{Week: 12, Day: 4, Level: 1},
		},
		Year: year, Intensity: 8, RemoteURL: remote,
		UseAI: true, AI: cfg, Style: "conventional",
		Targets: []string{"docs/my notes.md", "src/", "journal.txt"},
	}
}

func TestGenerateAppendsToExistingHistory(t *testing.T) {
	remote, bare := seedRemote(t)
	oldTip := run(t, bare, "rev-parse", "main")

	res, err := Generate(context.Background(), baseReq(remote, aiMock(t)))
	if err != nil {
		t.Fatal(err)
	}
	// 8*4/4 + 8*2/4 + 8*1/4 = 8 + 4 + 2
	if res.Commits != 14 || res.Branch != "main" {
		t.Fatalf("unexpected result %+v", res)
	}

	// Old history is intact: the old tip is an ancestor, count adds up.
	run(t, bare, "merge-base", "--is-ancestor", oldTip, "main")
	if n := run(t, bare, "rev-list", "--count", "main"); n != "16" {
		t.Fatalf("expected 2 old + 14 new commits, got %s", n)
	}
	subjects := run(t, bare, "log", "--format=%s", "main")
	if !strings.Contains(subjects, "first real commit") || !strings.Contains(subjects, "second real commit") {
		t.Fatal("old commits vanished")
	}
	if !strings.Contains(subjects, "feat: alpha") {
		t.Fatalf("AI messages were not used:\n%s", subjects)
	}

	// Backdated into the requested year (the 14th commit from the tip is the
	// oldest generated one; the two real commits come after it).
	year := time.Now().Year() - 1
	oldest := run(t, bare, "log", "-1", "--skip=13", "--format=%ad", "--date=format:%Y", "main")
	if oldest != strconv.Itoa(year) {
		t.Fatalf("generated commits not backdated to %d: %s", year, oldest)
	}

	// Targets: markdown file keeps content + exactly one trailer, folder gets
	// a marker, new txt file is created, untouched files stay untouched.
	md := run(t, bare, "show", "main:docs/my notes.md")
	if !strings.HasPrefix(md, "notes\n<!-- gitdraw: ") || strings.Count(md, "gitdraw:") != 1 {
		t.Fatalf("bad markdown file:\n%s", md)
	}
	run(t, bare, "cat-file", "-e", "main:src/.gitdraw")
	run(t, bare, "cat-file", "-e", "main:journal.txt")
	if got := run(t, bare, "show", "main:src/main.go"); got != "package main" {
		t.Fatalf("source file was modified: %q", got)
	}
	if got := run(t, bare, "show", "main:requirements.txt"); got != "flask" {
		t.Fatalf("requirements.txt was modified: %q", got)
	}

	// A second run adds more commits and still leaves one trailer.
	if _, err := Generate(context.Background(), baseReq(remote, aiMock(t))); err != nil {
		t.Fatal(err)
	}
	if n := run(t, bare, "rev-list", "--count", "main"); n != "30" {
		t.Fatalf("expected 30 commits after second run, got %s", n)
	}
	md = run(t, bare, "show", "main:docs/my notes.md")
	if strings.Count(md, "gitdraw:") != 1 {
		t.Fatalf("trailer accumulated:\n%s", md)
	}
}

func TestGenerateIntoEmptyRepoDefaultsToGitdrawTxt(t *testing.T) {
	_, _ = seedRemote(t) // sets up git config env
	root := t.TempDir()
	empty := filepath.Join(root, "empty.git")
	run(t, root, "init", "--bare", "-b", "main", empty)

	req := baseReq("file://"+empty, ai.Config{})
	req.UseAI = false
	req.Targets = nil
	res, err := Generate(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "main" || res.Commits != 14 {
		t.Fatalf("unexpected result %+v", res)
	}
	run(t, empty, "cat-file", "-e", "main:gitdraw.txt")
	if s := run(t, empty, "log", "-1", "--format=%s", "main"); !strings.HasPrefix(s, "draw ") {
		t.Fatalf("expected default message, got %q", s)
	}
}

func TestUnsafeTargetsAreRejected(t *testing.T) {
	remote, bare := seedRemote(t)
	before := run(t, bare, "rev-parse", "main")
	for _, bad := range []string{"src/main.go", "requirements.txt", "../evil.md", ".git/config", "bin/new.exe"} {
		req := baseReq(remote, ai.Config{})
		req.UseAI = false
		req.Targets = []string{bad}
		if _, err := Generate(context.Background(), req); err == nil {
			t.Errorf("target %q should have been rejected", bad)
		}
	}
	if after := run(t, bare, "rev-parse", "main"); after != before {
		t.Fatal("remote changed even though every request was rejected")
	}
}

func TestAIFailureStopsBeforePushing(t *testing.T) {
	remote, bare := seedRemote(t)
	before := run(t, bare, "rev-parse", "main")
	bad := ai.Config{BaseURL: "http://127.0.0.1:1/v1", Model: "m", APIKey: "k"}
	if _, err := Generate(context.Background(), baseReq(remote, bad)); err == nil {
		t.Fatal("expected an AI error")
	}
	if after := run(t, bare, "rev-parse", "main"); after != before {
		t.Fatal("remote changed after AI failure")
	}
}

func TestRepoFilesAndSettings(t *testing.T) {
	remote, _ := seedRemote(t)
	info, err := RepoFiles(remote)
	if err != nil {
		t.Fatal(err)
	}
	if info.Branch != "main" || info.Empty || len(info.Files) != 5 {
		t.Fatalf("unexpected info %+v", info)
	}

	// The API key is only written to disk when "remember" is ticked.
	if err := SaveSettings(Settings{BaseURL: "u", Model: "m", APIKey: "topsecret"}); err != nil {
		t.Fatal(err)
	}
	s, _ := LoadSettings()
	if s.APIKey != "" || s.Model != "m" {
		t.Fatalf("key persisted without consent: %+v", s)
	}
	SaveSettings(Settings{BaseURL: "u", Model: "m", APIKey: "topsecret", Remember: true})
	if s, _ = LoadSettings(); s.APIKey != "topsecret" {
		t.Fatalf("key not remembered: %+v", s)
	}
}

func TestDaySlotsStayInsideTheDay(t *testing.T) {
	day := time.Date(2025, 3, 3, 12, 0, 0, 0, time.UTC)
	for _, n := range []int{1, 2, 10, 40} {
		for _, d := range daySlots(day, n) {
			if d.Day() != 3 || d.Hour() < 6 || d.Hour() > 18 {
				t.Fatalf("n=%d slot %v outside 06:00-18:00 on the day", n, d)
			}
		}
	}
}
