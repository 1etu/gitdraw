package git

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultTarget is used when the user does not pick any file or folder.
const DefaultTarget = "gitdraw.txt"

const maxEditableSize = 1 << 20 // 1 MiB

// CommitSpec is one commit to create.
type CommitSpec struct {
	Date    time.Time
	Message string
}

// Plan describes a batch of backdated commits that are appended on top of the
// current tip of Branch. Existing history is never rewritten.
type Plan struct {
	Dir     string   // working copy (a clone, or an empty repo)
	Branch  string   // branch to append to
	Targets []string // files / folders (relative to Dir) the commits touch
	Name    string
	Email   string
	Commits []CommitSpec
}

// ---------------------------------------------------------------- targets

type targetKind int

const (
	kindNewFile targetKind = iota // file does not exist yet: contains a timestamp
	kindTrailer                   // existing text file: original + one marker line
	kindMarker                    // folder: <folder>/.gitdraw holds a timestamp
)

type target struct {
	path           string // slash separated, relative to the repo root
	kind           targetKind
	base           []byte
	prefix, suffix string
}

// Files we know how to touch safely, and the comment style of their marker.
// .txt is deliberately not listed (requirements.txt, robots.txt ... must not
// change); gitdraw.txt is the one exception, see trailerStyle.
var trailerStyles = map[string][2]string{
	".md":       {"<!-- gitdraw: ", " -->"},
	".markdown": {"<!-- gitdraw: ", " -->"},
	".rst":      {".. gitdraw: ", ""},
	".log":      {"gitdraw: ", ""},
}

func trailerStyle(p string) ([2]string, bool) {
	if strings.EqualFold(path.Base(p), DefaultTarget) {
		return [2]string{"gitdraw: ", ""}, true
	}
	st, ok := trailerStyles[strings.ToLower(path.Ext(p))]
	return st, ok
}

func canCreate(p string) bool {
	if strings.EqualFold(path.Base(p), DefaultTarget) {
		return true
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".txt", ".md", ".markdown", ".rst", ".log":
		return true
	}
	return false
}

func cleanTarget(raw string) (p string, isDir bool, err error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if s == "" {
		return "", false, errors.New("empty path")
	}
	if strings.ContainsAny(s, "\"\r\n:") {
		return "", false, fmt.Errorf("%q: use a path relative to the repository, like docs/notes.md", raw)
	}
	isDir = strings.HasSuffix(s, "/")
	s = path.Clean(strings.Trim(s, "/"))
	if s == ".." || strings.HasPrefix(s, "../") {
		return "", false, fmt.Errorf("%q points outside the repository", raw)
	}
	if strings.EqualFold(strings.SplitN(s, "/", 2)[0], ".git") {
		return "", false, fmt.Errorf("%q is inside .git", raw)
	}
	return s, isDir, nil
}

func resolveTargets(dir string, raw []string) ([]target, error) {
	if len(raw) == 0 {
		raw = []string{DefaultTarget}
	}
	var out []target
	seen := map[string]bool{}
	for _, r := range raw {
		if strings.TrimSpace(r) == "" {
			continue
		}
		p, isDir, err := cleanTarget(r)
		if err != nil {
			return nil, err
		}
		full := filepath.Join(dir, filepath.FromSlash(p))
		st, statErr := os.Stat(full)

		var t target
		switch {
		case isDir || (statErr == nil && st.IsDir()):
			mp := ".gitdraw"
			if p != "." {
				mp = p + "/.gitdraw"
			}
			t = target{path: mp, kind: kindMarker}
		case statErr == nil:
			if st.Size() > maxEditableSize {
				return nil, fmt.Errorf("%s: file is too large to edit (limit 1 MiB)", p)
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return nil, err
			}
			if bytes.IndexByte(data, 0) >= 0 {
				return nil, fmt.Errorf("%s: binary files cannot be used", p)
			}
			style, ok := trailerStyle(p)
			switch {
			case ok:
				data = stripTrailer(data, style[0], style[1])
				if len(data) > 0 && data[len(data)-1] != '\n' {
					data = append(data, '\n')
				}
				t = target{path: p, kind: kindTrailer, base: data, prefix: style[0], suffix: style[1]}
			case isTimestampOnly(data):
				// a file gitdraw created itself on an earlier run
				t = target{path: p, kind: kindNewFile}
			default:
				return nil, fmt.Errorf("%s: only .md, .markdown, .rst and .log files can be edited safely - select its folder instead and a hidden .gitdraw file will be added there", p)
			}
		case os.IsNotExist(statErr):
			if !canCreate(p) {
				return nil, fmt.Errorf("%s: new files must end in .txt, .md, .rst or .log", p)
			}
			t = target{path: p, kind: kindNewFile}
		default:
			return nil, statErr
		}
		if !seen[t.path] {
			seen[t.path] = true
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no usable target files or folders")
	}
	return out, nil
}

// isTimestampOnly reports whether data is just the unix timestamp line that
// gitdraw writes into files it creates.
func isTimestampOnly(data []byte) bool {
	s := strings.TrimSpace(string(data))
	if s == "" || len(s) > 12 {
		return false
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// stripTrailer removes a marker line left by an earlier gitdraw run so that a
// file never collects more than one marker.
func stripTrailer(data []byte, prefix, suffix string) []byte {
	trimmed := bytes.TrimRight(data, "\n")
	idx := bytes.LastIndexByte(trimmed, '\n')
	last := string(trimmed[idx+1:])
	if strings.HasPrefix(last, prefix) && strings.HasSuffix(last, suffix) {
		return data[:idx+1]
	}
	return data
}

func (t target) content(ts int64) []byte {
	n := strconv.FormatInt(ts, 10)
	switch t.kind {
	case kindTrailer:
		out := make([]byte, 0, len(t.base)+len(t.prefix)+len(n)+len(t.suffix)+1)
		out = append(out, t.base...)
		out = append(out, t.prefix...)
		out = append(out, n...)
		out = append(out, t.suffix...)
		return append(out, '\n')
	default:
		return []byte(n + "\n")
	}
}

// -------------------------------------------------------------- git helpers

func gitCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("git %s failed: %s", args[0], text)
	}
	return text, nil
}

// Clone makes a shallow clone of url into dir (which must not exist yet).
// Empty repositories are fine.
func Clone(url, dir string) error {
	_, err := gitCmd("", "clone", "--depth", "1", url, dir)
	return err
}

// HasBranch reports whether the local branch already has commits.
func HasBranch(dir, branch string) bool {
	_, err := gitCmd(dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// CurrentBranch returns the branch HEAD points at ("main" for an empty clone
// that would otherwise get git's local default).
func CurrentBranch(dir string) (string, error) {
	b, err := gitCmd(dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if !HasBranch(dir, b) {
		if _, err := gitCmd(dir, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
			return "", err
		}
		return "main", nil
	}
	return b, nil
}

// ListFiles lists the tracked files of the checked-out branch.
func ListFiles(dir string) ([]string, error) {
	out, err := gitCmd(dir, "ls-files")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

// Push publishes branch to origin. It never forces: if the remote moved or
// refuses, the error is returned and nothing is overwritten.
func Push(dir, branch string) error {
	_, err := gitCmd(dir, "push", "origin", branch)
	return err
}

func oneLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "<", "", ">", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// Run appends p.Commits on top of p.Branch using git fast-import. When the
// branch already has commits the first new commit is parented on the current
// tip, so the old history stays untouched.
func Run(p Plan, progress func(done, total int)) error {
	if len(p.Commits) == 0 {
		return errors.New("nothing to commit")
	}
	if strings.TrimSpace(p.Email) == "" {
		return errors.New("git user.email is not set")
	}
	branch := p.Branch
	if branch == "" {
		branch = "main"
	}
	if _, err := gitCmd(p.Dir, "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	targets, err := resolveTargets(p.Dir, p.Targets)
	if err != nil {
		return err
	}
	name := oneLine(p.Name)
	if name == "" {
		name = "gitdraw"
	}
	email := oneLine(p.Email)
	hasParent := HasBranch(p.Dir, branch)

	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = p.Dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	w := bufio.NewWriterSize(stdin, 1<<20)
	total := len(p.Commits)
	for i, c := range p.Commits {
		t := targets[i%len(targets)]
		content := t.content(c.Date.Unix() + int64(i))
		msg := oneLine(c.Message)
		if msg == "" {
			msg = "update"
		}
		blobMark, commitMark := 2*i+1, 2*i+2

		fmt.Fprintf(w, "blob\nmark :%d\ndata %d\n", blobMark, len(content))
		w.Write(content)
		fmt.Fprintf(w, "\ncommit refs/heads/%s\nmark :%d\n", branch, commitMark)
		fmt.Fprintf(w, "author %s <%s> %d +0000\n", name, email, c.Date.Unix())
		fmt.Fprintf(w, "committer %s <%s> %d +0000\n", name, email, c.Date.Unix())
		fmt.Fprintf(w, "data %d\n%s\n", len(msg), msg)
		switch {
		case i == 0 && hasParent:
			fmt.Fprintf(w, "from refs/heads/%s^0\n", branch)
		case i > 0:
			fmt.Fprintf(w, "from :%d\n", commitMark-2)
		}
		fmt.Fprintf(w, "M 100644 :%d %s\n\n", blobMark, t.path)
		if progress != nil {
			progress(i+1, total)
		}
	}
	flushErr := w.Flush()
	stdin.Close()
	waitErr := cmd.Wait()
	if waitErr != nil {
		return fmt.Errorf("git fast-import failed: %s", strings.TrimSpace(stderr.String()))
	}
	return flushErr
}
