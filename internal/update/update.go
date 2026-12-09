// Package update keeps the app current: it checks the latest release, downloads the new version
// for this computer, and swaps it in once the app has quit. Every release lists its files in
// latest.json, signed with the release key, so only builds from the release workflow install.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Feed is where the latest release's file list is; Feed+".sig" holds its signature.
const Feed = "https://github.com/dan2k3k4/reprise-crm/releases/latest/download/latest.json"

// publicKey checks latest.json. Its private half signs releases (see the release workflow).
var publicKey = ed25519.PublicKey(must(base64.StdEncoding.DecodeString("CkgG5mxctSmqwQIYJo3y1uV4fQ+SIN1o99OTiVSetuM=")))

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// maxDownload caps a download: the app is about 20 MB.
const maxDownload = 200 << 20

// Release is latest.json.
type Release struct {
	Version string           `json:"version"`
	Files   map[string]Asset `json:"files"` // by Platform()
}

// Asset is one downloadable file.
type Asset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

const darwin = "darwin"

// Platform names this computer's build in latest.json.
func Platform() string {
	if runtime.GOOS == darwin {
		return "darwin-universal"
	}
	return runtime.GOOS + "-" + runtime.GOARCH
}

var ready atomic.Value // string: the version waiting to install

// Ready is the version downloaded and waiting for the app to quit, or "".
func Ready() string {
	v, _ := ready.Load().(string)
	return v
}

// Newer reports whether version a is later than b ("1.2.3", with or without "v"). Anything that
// isn't a release version, like "dev", is never newer and never updated.
func Newer(a, b string) bool {
	pa, okA := parse(a)
	pb, okB := parse(b)
	if !okA || !okB {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// Check returns the latest release when it is newer than current, or nil.
func Check(ctx context.Context, client *http.Client, feed, current string) (*Release, error) {
	body, err := get(ctx, client, feed, 1<<20)
	if err != nil {
		return nil, err
	}
	sig, err := get(ctx, client, feed+".sig", 1<<10)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(publicKey, body, sig) {
		return nil, errors.New("update: latest.json is not signed by the release key")
	}
	var rel Release
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, fmt.Errorf("update: read latest.json: %w", err)
	}
	if !Newer(rel.Version, current) {
		return nil, nil //nolint:nilnil // nil, nil means up to date
	}
	return &rel, nil
}

// Stage downloads this computer's file from rel, checks it, and unpacks it into dir. It returns
// what Install swaps in: Reprise.app on macOS, the program elsewhere.
func Stage(ctx context.Context, client *http.Client, rel *Release, dir string) (string, error) {
	asset, ok := rel.Files[Platform()]
	if !ok {
		return "", fmt.Errorf("update: %s has no build for %s", rel.Version, Platform())
	}
	data, err := get(ctx, client, asset.URL, maxDownload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(asset.SHA256) {
		return "", errors.New("update: the download doesn't match latest.json")
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("update: %w", err)
	}
	if strings.HasSuffix(asset.URL, ".tar.gz") {
		err = untar(data, dir)
	} else {
		err = unzip(data, dir)
	}
	if err != nil {
		return "", err
	}
	staged := filepath.Join(dir, map[string]string{darwin: "Reprise.app", "windows": "reprise.exe"}[runtime.GOOS])
	if runtime.GOOS == "linux" {
		staged = filepath.Join(dir, "reprise")
	}
	if _, err := os.Stat(staged); err != nil {
		return "", fmt.Errorf("update: %s isn't in the download: %w", filepath.Base(staged), err)
	}
	return staged, nil
}

// Target is what an update replaces: the Reprise.app this program runs from on macOS, the program
// itself elsewhere. It is "" when this copy can't update itself (for example a dev build in bin/).
func Target() string {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil || strings.Contains(exe, "/AppTranslocation/") {
		return "" // macOS runs a quarantined app from a temporary copy: nothing lasting to replace
	}
	if runtime.GOOS == darwin {
		app := filepath.Dir(filepath.Dir(filepath.Dir(exe))) // Reprise.app/Contents/MacOS/reprise
		if filepath.Ext(app) != ".app" {
			return ""
		}
		return app
	}
	return exe
}

// Install swaps staged in for target, and returns where the old copy went so it can be put back.
// Renaming works on a running program, on Windows too.
func Install(staged, target string) (backup string, err error) {
	backup = target + ".old"
	if runtime.GOOS == darwin {
		backup = strings.TrimSuffix(target, ".app") + " (old).app"
	}
	old, _ := filepath.Glob(backup + "*")
	for _, o := range old {
		_ = os.RemoveAll(o) // earlier backups; on Windows one may still be running, as reprise mcp
	}
	if _, err := os.Lstat(backup); err == nil {
		backup += "-" + strconv.FormatInt(time.Now().UnixNano(), 10) // that one is in use: keep it
	}
	if err := os.Rename(target, backup); err != nil {
		return "", fmt.Errorf("update: %w", err)
	}
	if err := move(staged, target); err != nil {
		return "", errors.Join(fmt.Errorf("update: %w", err), os.Rename(backup, target)) // put the old one back
	}
	return backup, nil
}

// move renames, or copies when staged is on another disk than target.
func move(staged, target string) error {
	if err := os.Rename(staged, target); err == nil {
		return nil
	}
	if err := os.CopyFS(target, os.DirFS(staged)); err != nil {
		return fmt.Errorf("copy the update: %w", err)
	}
	return nil
}

func get(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("update: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("update: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read fully below
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update: %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("update: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("update: %s is too large", url)
	}
	return data, nil
}

// inside joins name to dir, refusing names that would land outside it.
func inside(dir, name string) (string, error) {
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("update: unsafe path %q in the download", name)
	}
	return filepath.Join(dir, name), nil
}

func unzip(data []byte, dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	for _, f := range zr.File {
		path, err := inside(dir, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil { //nolint:gosec // G301: app bundles are world-readable
				return fmt.Errorf("update: %w", err)
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("update: unexpected link %q in the download", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			return fmt.Errorf("update: %w", err)
		}
		err = write(path, r, f.Mode().Perm())
		_ = r.Close() // read-only
		if err != nil {
			return err
		}
	}
	return nil
}

func untar(data []byte, dir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("update: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		path, err := inside(dir, h.Name)
		if err != nil {
			return err
		}
		if err := write(path, tr, os.FileMode(h.Mode).Perm()); err != nil { //nolint:gosec // G115: tar modes fit
			return err
		}
	}
}

func write(path string, r io.Reader, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: app bundles are world-readable
		return fmt.Errorf("update: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm|0o600) //nolint:gosec // G304: path checked by inside
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	_, err = io.Copy(f, io.LimitReader(r, maxDownload))
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	return nil
}

// Setting is the settings key that turns automatic updates off when set to "off".
const Setting = "auto_update"

// Keep checks for a newer release now and every 6 hours while enabled() and downloads the first
// one it finds. Call the returned install after the app has quit: it swaps the update in.
func Keep(ctx context.Context, current string, enabled func() bool) (install func() error) {
	return keepFrom(ctx, Feed, Target(), current, enabled)
}

func keepFrom(ctx context.Context, feed, target, current string, enabled func() bool) func() error {
	if target == "" || !Newer(current, "0.0.0") {
		return func() error { return nil } // a dev build, or one we can't replace
	}
	dir := filepath.Join(filepath.Dir(target), ".reprise-update") // same disk, so the swap is a rename
	client := &http.Client{Timeout: 5 * time.Minute}
	var staged atomic.Value
	go watch(ctx, client, feed, dir, current, enabled, &staged)
	return func() error {
		path, _ := staged.Load().(string)
		if path == "" || !enabled() {
			return nil
		}
		defer func() { _ = os.RemoveAll(dir) }() // what's left of the download
		return installAll(path, target)
	}
}

// installAll swaps in the app on macOS, or every program in the download elsewhere (on Windows,
// reprise.exe and reprise-cli.exe). If one fails, the ones already swapped go back, so the
// programs never end up on different versions.
func installAll(staged, target string) error {
	pairs := [][2]string{{staged, target}}
	if filepath.Ext(staged) != ".app" {
		entries, err := os.ReadDir(filepath.Dir(staged))
		if err != nil {
			return fmt.Errorf("update: %w", err)
		}
		pairs = pairs[:0]
		for _, e := range entries {
			dst := filepath.Join(filepath.Dir(target), e.Name())
			if _, err := os.Stat(dst); err != nil && e.Name() != filepath.Base(target) {
				continue // not installed here
			}
			pairs = append(pairs, [2]string{filepath.Join(filepath.Dir(staged), e.Name()), dst})
		}
	}
	var backups [][2]string // {installed, backup}
	for _, p := range pairs {
		backup, err := Install(p[0], p[1])
		if err != nil {
			return errors.Join(err, rollBack(backups))
		}
		backups = append(backups, [2]string{p[1], backup})
	}
	if filepath.Ext(target) == ".app" {
		_ = os.RemoveAll(backups[0][1]) // a second app in /Applications would confuse people
	}
	return nil
}

func rollBack(backups [][2]string) error {
	var errs []error
	for _, b := range slices.Backward(backups) {
		installed, backup := b[0], b[1]
		errs = append(errs, os.RemoveAll(installed), os.Rename(backup, installed))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("update: put back the old version: %w", err)
	}
	return nil
}

// watch checks now and every 6 hours, sooner after a failure (no network yet, say) or while
// updates are off, and stops once an update is downloaded.
func watch(ctx context.Context, client *http.Client, feed, dir, current string, enabled func() bool, staged *atomic.Value) {
	for {
		wait := 15 * time.Minute
		if enabled() {
			path, version, upToDate := fetch(ctx, client, feed, dir, current)
			if path != "" {
				staged.Store(path)
				ready.Store(version)
				return
			}
			if upToDate {
				wait = 6 * time.Hour
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// fetch downloads a newer release if there is one: it returns where it was unpacked, or whether
// the check worked and found nothing new.
func fetch(ctx context.Context, client *http.Client, feed, dir, current string) (path, version string, upToDate bool) {
	rel, err := Check(ctx, client, feed, current)
	if err != nil || rel == nil {
		return "", "", err == nil
	}
	path, err = Stage(ctx, client, rel, dir)
	if err != nil {
		return "", "", false
	}
	return path, rel.Version, false
}
