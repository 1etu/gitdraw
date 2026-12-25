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
// width is the number of week columns the picture may use (0 = all 53).
func SuggestArt(ctx context.Context, cfg ai.Config, prompt, feedback string, previous []string, width int) (ai.Art, error) {
	return ai.GenerateArt(ctx, cfg, ai.ArtRequest{Prompt: prompt, Previous: previous, Feedback: feedback, Width: width})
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
	Points []ai.Cell `json:"points"`
	Year   int       `json:"year"`
	FillBg bool      `json:"fillBg"`

	// Timeline: only days in MonthFrom..MonthTo (1-12) of Year get commits.
	// Both 0 means the whole year.
	MonthFrom int `json:"monthFrom"`
	MonthTo   int `json:"monthTo"`
	// Optional exact limits (YYYY-MM-DD, inclusive). Empty means no limit.
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`

	// Commits per day: shade level 1 gets MinCommits, level 4 gets MaxCommits
	// and levels 2-3 are spread evenly in between.
	MinCommits int `json:"minCommits"`
	MaxCommits int `json:"maxCommits"`
	// Intensity is the older single-number setting. It is only used when both
	// MinCommits and MaxCommits are 0 (min 1, max Intensity).
	Intensity int `json:"intensity"`

	RemoteURL string   `json:"remoteUrl"`
	Targets   []string `json:"targets"`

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

// MaxCommitsPerDay caps MaxCommits.
const MaxCommitsPerDay = 100

// normalize fills in defaults and rejects impossible settings.
func (r *GenerateRequest) normalize() error {
	if r.MinCommits == 0 && r.MaxCommits == 0 {
		r.MinCommits = 1
		r.MaxCommits = r.Intensity
		if r.MaxCommits < 1 {
			r.MaxCommits = 1
		}
	}
	switch {
	case r.MinCommits < 1:
		return errors.New("the minimum commits per day must be at least 1")
	case r.MaxCommits < r.MinCommits:
		return errors.New("the maximum commits per day cannot be lower than the minimum")
	case r.MaxCommits > MaxCommitsPerDay:
		return fmt.Errorf("the maximum commits per day is limited to %d", MaxCommitsPerDay)
	}
	if r.MonthFrom == 0 && r.MonthTo == 0 {
		r.MonthFrom, r.MonthTo = 1, 12
	}
	for _, v := range []string{r.StartDate, r.EndDate} {
		if _, err := time.Parse("2006-01-02", v); v != "" && err != nil {
			return errors.New("dates must be in YYYY-MM-DD form")
		}
	}
	if r.StartDate != "" && r.EndDate != "" && r.StartDate > r.EndDate {
		return errors.New("the start date must not be after the end date")
	}
	if r.MonthFrom < 1 || r.MonthTo > 12 || r.MonthFrom > r.MonthTo {
		return errors.New("the start month must be between January and December and not after the end month")
	}
	return nil
}

// commitsForLevel maps a shade level (1-4) to a number of commits between min
// (level 1) and max (level 4), rounding to the nearest whole commit.
func commitsForLevel(level, min, max int) int {
	if level < 1 {
		level = 1
	}
	if level > 4 {
		level = 4
	}
	return min + (2*(max-min)*(level-1)+3)/6
}

func (r GenerateRequest) inMonths(d time.Time) bool {
	day := d.Format("2006-01-02")
	if (r.StartDate != "" && day < r.StartDate) || (r.EndDate != "" && day > r.EndDate) {
		return false
	}
	m := int(d.Month())
	return m >= r.MonthFrom && m <= r.MonthTo
}

// buildDates returns every commit timestamp for the drawing, oldest first.
// req must have been normalized.
func buildDates(req GenerateRequest) []time.Time {
	start := graphStart(req.Year)
	now := nowFunc()
	painted := map[[2]int]bool{}
	var dates []time.Time

	for _, p := range req.Points {
		painted[[2]int{p.Week, p.Day}] = true
		d := start.AddDate(0, 0, p.Week*7+p.Day)
		if d.Year() != req.Year || !req.inMonths(d) || d.After(now) {
			continue
		}
		n := commitsForLevel(p.Level, req.MinCommits, req.MaxCommits)
		dates = append(dates, daySlots(d, n)...)
	}

	if req.FillBg {
		for week := 0; week < ai.GridWeeks; week++ {
			for day := 0; day < ai.GridDays; day++ {
				if painted[[2]int{week, day}] {
					continue
				}
				d := start.AddDate(0, 0, week*7+day)
				if d.Year() == req.Year && req.inMonths(d) && !d.After(now) {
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
	if err := req.normalize(); err != nil {
		return res, err
	}

	dates := buildDates(req)
	if len(dates) == 0 {
		return res, errors.New("none of the drawn cells fall inside the selected dates (or they are in the future) - widen the date range, pick an earlier year, or move the drawing")
	}
	if len(dates) > maxCommits {
		return res, fmt.Errorf("that would create %d commits (limit %d) - lower the maximum commits per day or narrow the date range", len(dates), maxCommits)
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
