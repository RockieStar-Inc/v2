package e2e

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// userConfig is where v2 keeps its login and update notes in home, as os.UserConfigDir finds it.
func userConfig(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "v2")
	}
	return filepath.Join(home, ".config", "v2")
}

// TestOfflineMakesNoNetworkCall runs a released build (it checks for updates) signed in to a site
// that counts every request. Offline, no command makes one: not the update check, not the setup
// refresh, not save's check of the site, not comments, restore's or diff's downloads; and every
// command that only talks to the site fails at once.
func TestOfflineMakesNoNetworkCall(t *testing.T) {
	buildReleases(t)
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","value":null}`))
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	config := userConfig(home)
	put(t, config, "login.json", `{"server":"`+srv.URL+`","site":"https://site.test","token":"tok"}`)
	put(t, config, "setup-version", "v0.9.1") // the control run below checks for updates, and sets up no agents
	env := append([]string{"HOME=" + home, "V2_SERVER=" + srv.URL}, gitIdentity...)
	offlineEnv := append([]string{"V2_OFFLINE=1"}, env...)
	run := func(dir string, env []string, args ...string) (string, int) {
		t.Helper()
		return runBin(t, newBin, dir, env, args...)
	}
	mustOffline := func(dir string, args ...string) string {
		t.Helper()
		out, code := run(dir, offlineEnv, args...)
		if code != 0 {
			t.Fatalf("%v offline: exit %d: %s", args, code, out)
		}
		return out
	}

	proj := t.TempDir()
	mustOffline(proj, "init")
	render := writeRandom(t, filepath.Join(proj, "out/final.mp4"), 1<<20)
	put(t, proj, "src/Video.tsx", "1\n")
	mustOffline(proj, "save", "-m", "one", "--change", "first", "--prompt", "make it")
	git(t, proj, "config", "v2.video", "video1") // a pushed video: save, comments, restore and diff ask the site
	writeRandom(t, filepath.Join(proj, "out/final.mp4"), 1<<20)
	put(t, proj, "src/Video.tsx", "2\n")
	mustOffline(proj, "save", "-m", "two", "--change", "second", "--prompt", "again", "--resolves", "s1")
	must(t, os.Remove(objectPath(proj, sum(render)))) // v1's render would come from the site

	mustOffline(proj, "log")
	mustOffline(proj, "log", "--json")
	if out := mustOffline(proj, "comments"); !strings.Contains(out, "offline") {
		t.Fatalf("comments should say the site's weren't read: %s", out)
	}
	if out := mustOffline(proj, "--offline", "comments", "--json"); !strings.Contains(out, `"site_error"`) {
		t.Fatalf("comments --json: %s", out)
	}
	if out, code := run(proj, offlineEnv, "restore", "v1"); code != 1 || !strings.Contains(out, "offline") {
		t.Fatalf("restore needing the site: exit %d: %s", code, out)
	}
	if out, code := run(proj, offlineEnv, "restore", "v1", "--json"); code != 1 || !strings.Contains(out, `"code":"offline"`) {
		t.Fatalf("restore --json needing the site: exit %d: %s", code, out)
	}
	diffOffline(t, proj, offlineEnv)

	for _, args := range [][]string{
		{"push"},
		{"sync"},
		{"clone", "alice/demo"},
		{"login"},
		{"logout"},
		{"update"},
		{"publish"},
		{"people", "add", "a@b.c"},
		{"folders"},
		{"review"},
		{"propose"},
		{"setup"},
	} {
		start := time.Now()
		out, code := run(proj, offlineEnv, args...)
		if code != 1 || !strings.Contains(out, "needs the network") || !strings.Contains(out, "offline") || time.Since(start) > 10*time.Second {
			t.Fatalf("%v offline: exit %d after %v: %s", args, code, time.Since(start), out)
		}
	}
	// --offline does the same as V2_OFFLINE=1.
	if out, code := run(proj, env, "--offline", "push"); code != 1 || !strings.Contains(out, "needs the network") {
		t.Fatalf("push --offline: exit %d: %s", code, out)
	}
	if out, code := run(proj, env, "--offline", "log", "--json"); code != 0 || !strings.HasPrefix(out, `{"branch":"main"`) {
		t.Fatalf("log --offline: exit %d: %s", code, out)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("offline, v2 made %d request(s) to the site", n)
	}
	if exists(filepath.Join(config, "update.json")) {
		t.Fatal("offline, v2 checked for updates")
	}

	// The control: online, the same build asks the site for a newer version (log, a local command, doesn't).
	run(proj, env, "log")
	if requests.Load() != 0 {
		t.Fatal("online, log checked for updates; it reads only this folder")
	}
	run(proj, env, "comments")
	if requests.Load() == 0 {
		t.Fatal("online, the update check made no request, so the test above proves nothing")
	}
}

// diffOffline starts `v2 diff` offline in proj, waits until it serves, and stops it: on its way up it
// would download the videos this folder lacks.
func diffOffline(t *testing.T, proj string, env []string) {
	t.Helper()
	cmd := exec.Command(newBin, "diff", "--no-open", "--port", "0")
	cmd.Dir = proj
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	served := make(chan bool, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		served <- strings.Contains(line, "versions of")
	}()
	select {
	case ok := <-served:
		if !ok {
			t.Fatal("diff didn't start offline")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("diff didn't start offline within 30s")
	}
}
