//go:build gui

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Set at build time: -ldflags "-X main.version=v1.2.0"
var version = "dev"

var latestURL = "https://api.github.com/repos/ankitbhagat2063/gitdraw/releases/latest"

var assetNames = map[string]string{
	"windows/amd64": "GitDraw-Windows-x64.zip",
	"linux/amd64":   "GitDraw-Linux-x64.zip",
	"darwin/arm64":  "GitDraw-macOS-AppleSilicon.zip",
	"darwin/amd64":  "GitDraw-macOS-Intel.zip",
}

type UpdateInfo struct {
	Available bool   `json:"available"`
	Latest    string `json:"latest"`
}

type release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func download(url string) ([]byte, error) {
	client := &http.Client{Timeout: 5 * time.Minute}
	res, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server returned %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 200<<20))
}

func fetchLatest() (*release, error) {
	data, err := download(latestURL)
	if err != nil {
		return nil, err
	}
	var r release
	err = json.Unmarshal(data, &r)
	return &r, err
}

func newer(latest, current string) bool {
	parse := func(v string) (n [3]int) {
		for i, part := range strings.SplitN(strings.TrimLeft(v, "vV"), ".", 3) {
			n[i], _ = strconv.Atoi(part)
		}
		return
	}
	l, c := parse(latest), parse(current)
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func (a *App) CheckUpdate() (UpdateInfo, error) {
	var info UpdateInfo
	if version == "dev" {
		return info, nil
	}
	r, err := fetchLatest()
	if err != nil {
		return info, err
	}
	info.Latest = r.TagName
	// Mac downloads can arrive later than the release, so check ours is there.
	for _, as := range r.Assets {
		if as.Name == assetNames[runtime.GOOS+"/"+runtime.GOARCH] {
			info.Available = newer(r.TagName, version)
		}
	}
	return info, nil
}

// fetchAsset downloads this platform's zip and checks it against GitHub's SHA-256.
func fetchAsset() ([]byte, error) {
	r, err := fetchLatest()
	if err != nil {
		return nil, err
	}
	name := assetNames[runtime.GOOS+"/"+runtime.GOARCH]
	for _, as := range r.Assets {
		if as.Name != name {
			continue
		}
		data, err := download(as.URL)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		if as.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
			return nil, errors.New("download failed verification")
		}
		return data, nil
	}
	return nil, errors.New("the latest release has no download for this system")
}

// swap puts next where target is, keeping the old one as target.old.
func swap(next, target string) error {
	old := target + ".old"
	os.RemoveAll(old)
	if err := os.Rename(target, old); err != nil {
		return err
	}
	if err := os.Rename(next, target); err != nil {
		os.Rename(old, target)
		return err
	}
	return nil
}

// replaceBinary updates a single-file app (Windows and Linux).
func replaceBinary(data []byte, exe string) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if len(zr.File) != 1 {
		return errors.New("unexpected archive contents")
	}
	f, err := zr.File[0].Open()
	if err != nil {
		return err
	}
	defer f.Close()
	bin, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	next := exe + ".new"
	if err := os.WriteFile(next, bin, 0o755); err != nil {
		return err
	}
	return swap(next, exe)
}

// bundlePath returns the .app folder that holds the macOS executable.
func bundlePath(exe string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(exe)))
}

func replaceBundle(data []byte, bundle string) error {
	if !strings.HasSuffix(bundle, ".app") {
		return errors.New("move GitDraw to Applications and try again")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(bundle), ".gitdraw-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	archive, out := filepath.Join(tmp, "app.zip"), filepath.Join(tmp, "out")
	if err := os.WriteFile(archive, data, 0o600); err != nil {
		return err
	}
	if err := exec.Command("ditto", "-x", "-k", archive, out).Run(); err != nil {
		return err
	}
	apps, _ := filepath.Glob(filepath.Join(out, "*.app"))
	if len(apps) != 1 {
		return errors.New("unexpected archive contents")
	}
	return swap(apps[0], bundle)
}

// InstallUpdate replaces the running app with the latest release and restarts it.
func (a *App) InstallUpdate() error {
	data, err := fetchAsset()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var restart *exec.Cmd
	if runtime.GOOS == "darwin" {
		bundle := bundlePath(exe)
		err = replaceBundle(data, bundle)
		restart = exec.Command("open", "-n", bundle)
	} else {
		err = replaceBinary(data, exe)
		restart = exec.Command(exe)
	}
	if err != nil {
		return err
	}
	if err := restart.Start(); err != nil {
		return err
	}
	wruntime.Quit(a.ctx)
	return nil
}

func cleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if runtime.GOOS == "darwin" {
		if b := bundlePath(exe); strings.HasSuffix(b, ".app") {
			os.RemoveAll(b + ".old")
		}
		return
	}
	os.Remove(exe + ".old")
}
