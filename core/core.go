// Package core holds the GUI-independent logic of gitdraw's AI studio:
// settings, AI helpers, listing repo files and generating + pushing commits.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/1etu/gitdraw/ai"
	"github.com/1etu/gitdraw/git"
)

const (
	maxCommits   = 20000
	maxRepoFiles = 5000
)

var nowFunc = time.Now

// ---------------------------------------------------------------- settings

// Settings are the AI provider settings remembered between launches.
type Settings struct {
	BaseURL  string `json:"baseUrl"`
	Model    string `json:"model"`
	APIKey   string `json:"apiKey"`
	Remember bool   `json:"remember"` // also keep the API key on this computer
}

func settingsPath() (string, error) {
	dir := os.Getenv("GITDRAW_CONFIG_DIR")
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(d, "gitdraw")
	}
	return filepath.Join(dir, "ai.json"), nil
}

// LoadSettings returns the saved settings (zero value if none).
func LoadSettings() (Settings, error) {
	var s Settings
	p, err := settingsPath()
	if err != nil {
		return s, err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

// SaveSettings stores the provider settings; the API key is written to disk
// only when s.Remember is true.
func SaveSettings(s Settings) error {
	p, err := settingsPath()
	if err != nil {
		return err
	}
	if !s.Remember {
		s.APIKey = ""
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

// ---------------------------------------------------------------------- AI

// SuggestArt asks the AI to draw prompt (optionally refining previous rows).
func SuggestArt(ctx context.Context, cfg ai.Config, prompt, feedback string, previous []string) (ai.Art, error) {
	return ai.GenerateArt(ctx, cfg, ai.ArtRequest{Prompt: prompt, Previous: previous, Feedback: feedback})
}

// SuggestMessages asks the AI for a pool of commit messages.
func SuggestMessages(ctx context.Context, cfg ai.Config, bio, style, artNote string, count int) ([]string, error) {
	return ai.GenerateMessages(ctx, cfg, ai.MessageRequest{Bio: bio, Style: style, ArtDescription: artNote, Count: count})
}

// -------------------------------------------------------------- repo files

// RepoInfo is what the file picker needs.
type RepoInfo struct {
	Branch    string   `json:"branch"`
	Empty     bool     `json:"empty"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated"`
}

func normalizeURL(u string) string {
	u = strings.TrimSpace(u)
	if u != "" && !strings.Contains(u, "://") && !strings.HasPrefix(u, "git@") {
		u = "https://" + u
	}
	return u
}

// RepoFiles clones the repository into a temporary folder and lists its files.
func RepoFiles(remoteURL string) (RepoInfo, error) {
	var info RepoInfo
	remoteURL = normalizeURL(remoteURL)
	if remoteURL == "" {
		return info, errors.New("enter the repository URL first")
	}
	tmp, err := os.MkdirTemp("", "gitdraw-list-*")
	if err != nil {
		return info, err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "repo")
	if err := git.Clone(remoteURL, dir); err != nil {
		return info, err
	}
	branch, err := git.CurrentBranch(dir)
	if err != nil {
		return info, err
	}
	files, err := git.ListFiles(dir)
	if err != nil {
		return info, err
	}
	info.Branch = branch
	info.Empty = !git.HasBranch(dir, branch)
	if len(files) > maxRepoFiles {
		files, info.Truncated = files[:maxRepoFiles], true
	}
	info.Files = files
	return info, nil
}

// -------------------------------------------------------------- generation

// GenerateRequest is everything the UI sends when "Generate commits" is pressed.
type GenerateRequest struct {
	Points    []ai.Cell `json:"points"`
	Year      int       `json:"year"`
	Intensity int       `json:"intensity"`
	FillBg    bool      `json:"fillBg"`
	RemoteURL string    `json:"remoteUrl"`
	Targets   []string  `json:"targets"`

	UseAI    bool      `json:"useAI"`
	AI       ai.Config `json:"ai"`
	Bio      string    `json:"bio"`
	Style    string    `json:"style"`
	ArtNote  string    `json:"artNote"`
	Messages []string  `json:"messages"` // already reviewed by the user (optional)
}

// Result summarises a finished run.
type Result struct {
	Commits int    `json:"commits"`
	Branch  string `json:"branch"`
}

// graphStart is the Sunday at the top-left cell of the graph for year.
func graphStart(year int) time.Time {
	dec31 := time.Date(year, 12, 31, 12, 0, 0, 0, time.UTC)
	lastSunday := dec31.AddDate(0, 0, -int(dec31.Weekday()))
	return lastSunday.AddDate(0, 0, -52*7)
}

// daySlots spreads n commits over 06:00-18:00 UTC of the given day so that
// every commit stays on that calendar day whatever timezone GitHub displays.
func daySlots(day time.Time, n int) []time.Time {
	base := time.Date(day.Year(), day.Month(), day.Day(), 6, 0, 0, 0, time.UTC)
	if n <= 1 {
		return []time.Time{base.Add(6 * time.Hour)}
	}
	step := (12 * 60 * time.Minute / time.Duration(n)) / time.Minute * time.Minute
	if step < time.Minute {
		step = time.Minute
	}
	out := make([]time.Time, n)
	for i := range out {
		out[i] = base.Add(time.Duration(i) * step)
	}
	return out
}

// buildDates returns every commit timestamp for the drawing, oldest first.
func buildDates(req GenerateRequest) []time.Time {
	start := graphStart(req.Year)
	now := nowFunc()
	painted := map[[2]int]bool{}
	var dates []time.Time

	for _, p := range req.Points {
		painted[[2]int{p.Week, p.Day}] = true
		d := start.AddDate(0, 0, p.Week*7+p.Day)
		if d.Year() != req.Year || d.After(now) {
			continue
		}
		level := p.Level
		if level < 1 {
			level = 1
		}
		if level > 4 {
			level = 4
		}
		n := req.Intensity * level / 4
		if n < 1 {
			n = 1
		}
		dates = append(dates, daySlots(d, n)...)
	}

	if req.FillBg {
		for week := 0; week < ai.GridWeeks; week++ {
			for day := 0; day < ai.GridDays; day++ {
				if painted[[2]int{week, day}] {
					continue
				}
				d := start.AddDate(0, 0, week*7+day)
				if d.Year() == req.Year && !d.After(now) {
					dates = append(dates, daySlots(d, 1)...)
				}
			}
		}
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })
	return dates
}

func pickMessages(pool []string, n int) []string {
	out := make([]string, n)
	if len(pool) == 0 {
		for i := range out {
			out[i] = fmt.Sprintf("draw %d/%d", i+1, n)
		}
		return out
	}
	order := ai.Shuffled(pool)
	for i := range out {
		out[i] = order[i%len(order)]
	}
	return out
}

func cleanPool(in []string) []string {
	var out []string
	for _, m := range in {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

// Generate clones the repository (empty or not), appends the drawing as new
// backdated commits on top of the existing history and pushes without force.
func Generate(ctx context.Context, req GenerateRequest) (Result, error) {
	var res Result
	remote := normalizeURL(req.RemoteURL)
	if remote == "" {
		return res, errors.New("enter the repository URL (create an empty repository on GitHub first, or use an existing one)")
	}
	if len(req.Points) == 0 {
		return res, errors.New("draw something on the graph first")
	}
	if req.Intensity < 1 {
		req.Intensity = 1
	}

	dates := buildDates(req)
	if len(dates) == 0 {
		return res, errors.New("none of the drawn cells fall in the past of that year - pick an earlier year or move the drawing")
	}
	if len(dates) > maxCommits {
		return res, fmt.Errorf("that would create %d commits (limit %d) - lower \"commits per cell\"", len(dates), maxCommits)
	}

	pool := cleanPool(req.Messages)
	if len(pool) == 0 && req.UseAI {
		want := len(dates)
		if want > 100 {
			want = 100
		}
		var err error
		pool, err = SuggestMessages(ctx, req.AI, req.Bio, req.Style, req.ArtNote, want)
		if err != nil {
			return res, fmt.Errorf("AI commit messages failed: %w", err)
		}
	}
	msgs := pickMessages(pool, len(dates))

	tmp, err := os.MkdirTemp("", "gitdraw-*")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "repo")
	if err := git.Clone(remote, dir); err != nil {
		return res, fmt.Errorf("could not open the repository (does it exist, and are you signed in to git?): %w", err)
	}
	branch, err := git.CurrentBranch(dir)
	if err != nil {
		return res, err
	}

	name, email := gitIdentity(dir)
	if email == "" {
		return res, errors.New("git user.email is not set - run: git config --global user.email \"you@example.com\" (it must be an email added to your GitHub account)")
	}
	if name == "" {
		name = strings.SplitN(email, "@", 2)[0]
	}

	plan := git.Plan{Dir: dir, Branch: branch, Targets: req.Targets, Name: name, Email: email}
	for i, d := range dates {
		plan.Commits = append(plan.Commits, git.CommitSpec{Date: d, Message: msgs[i]})
	}
	if err := git.Run(plan, nil); err != nil {
		return res, err
	}
	if err := git.Push(dir, branch); err != nil {
		return res, fmt.Errorf("push failed (nothing was overwritten): %w", err)
	}
	return Result{Commits: len(dates), Branch: branch}, nil
}

func gitIdentity(dir string) (name, email string) {
	get := func(key string) string {
		cmd := exec.Command("git", "config", key)
		cmd.Dir = dir
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	return get("user.name"), get("user.email")
}
