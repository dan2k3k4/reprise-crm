package update_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/update"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.4.0", "0.3.9", true},
		{"v1.0.0", "0.9.9", true},
		{"0.10.0", "0.9.0", true},
		{"0.3.0", "0.3.0", false},
		{"0.2.0", "0.3.0", false},
		{"0.4.0", "dev", false},
		{"latest", "0.1.0", false},
		{"1.2", "1.0.0", false},
	} {
		if got := update.Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// program is what the release archive holds for this OS.
func program() string {
	return map[string]string{"darwin": "Reprise.app/Contents/MacOS/reprise", "windows": "reprise.exe", "linux": "reprise"}[runtime.GOOS]
}

// feed serves a signed latest.json for version 0.4.0, with a zip holding files.
func feed(t *testing.T, files map[string]string, tamper bool) string {
	t.Helper()
	const version = "0.4.0"
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(update.UseKey(pub))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	latest, err := json.Marshal(update.Release{Version: version, Files: map[string]update.Asset{
		update.Platform(): {URL: srv.URL + "/app.zip", SHA256: hex.EncodeToString(sum[:])},
	}})
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, latest)
	if tamper {
		latest = bytes.Replace(latest, []byte(version), []byte("9.9.9"), 1)
	}
	mux.HandleFunc("/latest.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(latest) })
	mux.HandleFunc("/latest.json.sig", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(sig) })
	mux.HandleFunc("/app.zip", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) })
	return srv.URL + "/latest.json"
}

func TestCheckStageInstall(t *testing.T) {
	url := feed(t, map[string]string{program(): "new"}, false)
	ctx := t.Context()
	if rel, err := update.Check(ctx, http.DefaultClient, url, "0.4.0"); err != nil || rel != nil {
		t.Fatalf("same version: %v %v", rel, err)
	}
	rel, err := update.Check(ctx, http.DefaultClient, url, "0.3.0")
	if err != nil || rel == nil || rel.Version != "0.4.0" {
		t.Fatalf("check: %v %v", rel, err)
	}
	dir := t.TempDir()
	staged, err := update.Stage(ctx, http.DefaultClient, rel, filepath.Join(dir, "staging"))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	target := filepath.Join(dir, filepath.Base(staged))
	var err2 error
	if runtime.GOOS == "darwin" {
		err2 = os.MkdirAll(filepath.Join(target, "Contents"), 0o700) // the app being replaced
	} else {
		err2 = os.WriteFile(target, []byte("old"), 0o600)
	}
	if err2 != nil {
		t.Fatal(err2)
	}
	if _, err := update.Install(staged, target); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, program()))
	if err != nil || string(got) != "new" {
		t.Errorf("installed: %q %v", got, err)
	}
}

func TestRefusesUnsignedAndUnsafeDownloads(t *testing.T) {
	ctx := t.Context()
	url := feed(t, map[string]string{program(): "new"}, true)
	if _, err := update.Check(ctx, http.DefaultClient, url, "0.3.0"); err == nil {
		t.Error("accepted a latest.json changed after signing")
	}
	url = feed(t, map[string]string{"../evil": "x"}, false)
	rel, err := update.Check(ctx, http.DefaultClient, url, "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := update.Stage(ctx, http.DefaultClient, rel, t.TempDir()); err == nil {
		t.Error("unpacked a file outside the staging folder")
	}
	asset := rel.Files[update.Platform()]
	asset.SHA256 = "00"
	rel.Files[update.Platform()] = asset
	if _, err := update.Stage(ctx, http.DefaultClient, rel, t.TempDir()); err == nil {
		t.Error("accepted a download that doesn't match its checksum")
	}
}

func TestKeepInstallsOnQuit(t *testing.T) {
	url := feed(t, map[string]string{program(): "new"}, false)
	dir := t.TempDir()
	target := filepath.Join(dir, strings.Split(program(), "/")[0])            // Reprise.app on macOS
	if err := os.MkdirAll(filepath.Join(dir, program()), 0o700); err != nil { // the old app or program
		t.Fatal(err)
	}
	if err := update.KeepFrom(t.Context(), url, target, "dev", func() bool { return true })(); err != nil {
		t.Errorf("a dev build must not update: %v", err)
	}
	install := update.KeepFrom(t.Context(), url, target, "0.3.0", func() bool { return true })
	// install does nothing until the download is ready
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := install(); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, program())); err == nil && string(got) == "new" {
			return
		}
	}
	t.Error("the update was not installed")
}

func TestStageUnpacksLinuxArchive(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "reprise", Mode: 0o755, Size: 3, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, err := tw.Write([]byte("new"))
	if err := errors.Join(err, tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(buf.Bytes()) }))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(buf.Bytes())
	rel := &update.Release{Version: "0.4.0", Files: map[string]update.Asset{
		update.Platform(): {URL: srv.URL + "/reprise.tar.gz", SHA256: hex.EncodeToString(sum[:])},
	}}
	dir := t.TempDir()
	_, err = update.Stage(t.Context(), http.DefaultClient, rel, dir)
	if runtime.GOOS == "linux" && err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "reprise")); err != nil || string(got) != "new" {
		t.Errorf("unpacked: %q %v", got, err)
	}
}

func TestDevBuildsNeverUpdate(t *testing.T) {
	asked := false
	install := update.Keep(t.Context(), "dev", func() bool { asked = true; return true })
	if err := install(); err != nil || asked {
		t.Errorf("a dev build looked for updates: %v", err)
	}
	if runtime.GOOS == "darwin" && update.Target() != "" {
		t.Error("a program outside an .app can't replace itself")
	}
}

func TestInstallAllReplacesEveryInstalledProgram(t *testing.T) {
	staging, installed := t.TempDir(), t.TempDir()
	for name, dir := range map[string]string{"reprise.exe": staging, "reprise-cli.exe": staging, "extra.exe": staging} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"reprise.exe", "reprise-cli.exe"} {
		if err := os.WriteFile(filepath.Join(installed, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := update.InstallAll(filepath.Join(staging, "reprise.exe"), filepath.Join(installed, "reprise.exe")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reprise.exe", "reprise-cli.exe"} {
		if got, _ := os.ReadFile(filepath.Join(installed, name)); string(got) != "new" {
			t.Errorf("%s = %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(installed, "extra.exe")); err == nil {
		t.Error("installed a program that wasn't there before")
	}
}

func TestRollBackRestoresEveryProgram(t *testing.T) {
	dir := t.TempDir()
	backups := make([][2]string, 0, 2)
	for _, name := range []string{"reprise.exe", "reprise-cli.exe"} {
		installed, backup := filepath.Join(dir, name), filepath.Join(dir, name+".old")
		for path, body := range map[string]string{installed: "new", backup: "old"} {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		backups = append(backups, [2]string{installed, backup})
	}
	if err := update.RollBack(backups); err != nil {
		t.Fatal(err)
	}
	for _, b := range backups {
		if got, _ := os.ReadFile(b[0]); string(got) != "old" {
			t.Errorf("%s = %q", b[0], got)
		}
	}
	if err := update.RollBack([][2]string{{filepath.Join(dir, "x"), filepath.Join(dir, "missing")}}); err == nil {
		t.Error("a missing backup should be reported")
	}
}

func TestInstallKeepsABackupThatIsInUse(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Windows and Linux backups")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "reprise")
	for path, body := range map[string]string{target: "v1", filepath.Join(dir, "new1"): "v2", filepath.Join(dir, "new2"): "v3"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first, err := update.Install(filepath.Join(dir, "new1"), target)
	if err != nil {
		t.Fatal(err)
	}
	second, err := update.Install(filepath.Join(dir, "new2"), target)
	if err != nil || first != second {
		t.Fatalf("second update: %v (backups %s, %s)", err, first, second) // the free .old is reused
	}
	if got, _ := os.ReadFile(target); string(got) != "v3" {
		t.Errorf("installed %q", got)
	}
}
