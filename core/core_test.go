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
		Year: year, MinCommits: 2, MaxCommits: 8, RemoteURL: remote,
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
	// min 2 / max 8: level 4 = 8, level 2 = 4, level 1 = 2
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

func TestCommitsForLevelSpreadsMinToMax(t *testing.T) {
	got := []int{}
	for lv := 1; lv <= 4; lv++ {
		got = append(got, commitsForLevel(lv, 2, 12))
	}
	if got[0] != 2 || got[1] != 5 || got[2] != 9 || got[3] != 12 {
		t.Fatalf("levels 1-4 for min 2 / max 12 = %v", got)
	}
	for lv := 1; lv <= 4; lv++ {
		if n := commitsForLevel(lv, 3, 3); n != 3 {
			t.Fatalf("min == max must be constant, level %d gave %d", lv, n)
		}
	}
	if commitsForLevel(0, 2, 12) != 2 || commitsForLevel(9, 2, 12) != 12 {
		t.Fatal("out-of-range levels must clamp to 1..4")
	}
}

func TestNormalizeValidatesSettings(t *testing.T) {
	ok := GenerateRequest{MinCommits: 1, MaxCommits: 5}
	if err := ok.normalize(); err != nil || ok.MonthFrom != 1 || ok.MonthTo != 12 {
		t.Fatalf("defaults wrong: %v %+v", err, ok)
	}
	legacy := GenerateRequest{Intensity: 10}
	if err := legacy.normalize(); err != nil || legacy.MinCommits != 1 || legacy.MaxCommits != 10 {
		t.Fatalf("legacy intensity not mapped: %v %+v", err, legacy)
	}
	bad := []GenerateRequest{
		{MinCommits: 0, MaxCommits: 5},
		{MinCommits: 6, MaxCommits: 5},
		{MinCommits: 1, MaxCommits: MaxCommitsPerDay + 1},
		{MinCommits: 1, MaxCommits: 5, MonthFrom: 5, MonthTo: 3},
		{MinCommits: 1, MaxCommits: 5, MonthFrom: 0, MonthTo: 13},
		{MinCommits: 1, MaxCommits: 5, MonthFrom: 13, MonthTo: 13},
	}
	for i, r := range bad {
		if err := r.normalize(); err == nil {
			t.Errorf("case %d should have been rejected: %+v", i, r)
		}
	}
}

func TestMonthRangeLimitsCommitsAndBackground(t *testing.T) {
	year := time.Now().Year() - 1
	var pts []ai.Cell
	for w := 0; w < ai.GridWeeks; w++ {
		pts = append(pts, ai.Cell{Week: w, Day: 3, Level: 4})
	}
	req := GenerateRequest{Points: pts, Year: year, MinCommits: 1, MaxCommits: 4, MonthFrom: 10, MonthTo: 12, FillBg: true}
	if err := req.normalize(); err != nil {
		t.Fatal(err)
	}
	dates := buildDates(req)
	if len(dates) == 0 {
		t.Fatal("no dates")
	}
	painted, bg := 0, 0
	for _, d := range dates {
		if d.Year() != year || d.Month() < 10 {
			t.Fatalf("commit outside Oct-Dec %d: %v", year, d)
		}
		if d.Weekday() == time.Wednesday {
			painted++
		} else {
			bg++
		}
	}
	// Wednesdays in Oct-Dec get MaxCommits each; every other day gets one.
	wednesdays := 0
	days := 0
	for d := time.Date(year, 10, 1, 0, 0, 0, 0, time.UTC); d.Year() == year; d = d.AddDate(0, 0, 1) {
		days++
		if d.Weekday() == time.Wednesday {
			wednesdays++
		}
	}
	if painted != wednesdays*4 || bg != days-wednesdays {
		t.Fatalf("painted=%d (want %d) background=%d (want %d)", painted, wednesdays*4, bg, days-wednesdays)
	}
}

func TestGenerateRespectsMonthsAndMinMax(t *testing.T) {
	remote, bare := seedRemote(t)
	year := time.Now().Year() - 1
	start := graphStart(year)
	// week 6 is in February, week 40 in October.
	if m := start.AddDate(0, 0, 6*7+3).Month(); m != time.February {
		t.Fatalf("test assumption broken: week 6 is %v", m)
	}
	req := GenerateRequest{
		Points: []ai.Cell{{Week: 6, Day: 3, Level: 4}, {Week: 40, Day: 3, Level: 4}, {Week: 7, Day: 3, Level: 1}},
		Year:   year, MonthFrom: 1, MonthTo: 3, MinCommits: 3, MaxCommits: 9, RemoteURL: remote,
		Targets: []string{"src/"},
	}
	res, err := Generate(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != 9+3 {
		t.Fatalf("expected 9 (level 4) + 3 (level 1) commits, got %d", res.Commits)
	}
	months := run(t, bare, "log", "-12", "--format=%ad", "--date=format:%m", "main")
	for _, m := range strings.Fields(months) {
		if m != "02" {
			t.Fatalf("generated commit outside Jan-Mar: month %s\n%s", m, months)
		}
	}

	// A range that contains none of the drawn cells is a clear error and
	// does not touch the remote.
	before := run(t, bare, "rev-parse", "main")
	req.MonthFrom, req.MonthTo = 11, 12
	if _, err := Generate(context.Background(), req); err == nil || !strings.Contains(err.Error(), "selected dates") {
		t.Fatalf("expected a month-range error, got %v", err)
	}
	if after := run(t, bare, "rev-parse", "main"); after != before {
		t.Fatal("remote changed on a rejected request")
	}
}

func TestDateRangeIsInclusive(t *testing.T) {
	req := GenerateRequest{Year: 2024, MinCommits: 1, MaxCommits: 1, FillBg: true, StartDate: "2024-03-05", EndDate: "2024-03-07"}
	if err := req.normalize(); err != nil {
		t.Fatal(err)
	}
	dates := buildDates(req)
	if len(dates) != 3 || dates[0].Day() != 5 || dates[2].Day() != 7 {
		t.Fatalf("got %v", dates)
	}
	req.StartDate = "2024-03-08"
	if err := req.normalize(); err == nil {
		t.Fatal("expected an error for start after end")
	}
}
