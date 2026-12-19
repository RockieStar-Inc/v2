package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	builds     sync.Once
	releaseKey ed25519.PrivateKey
	oldBin     string // v0.9.0, trusting releaseKey instead of v2.video's key
	newBin     string // v0.9.1
	otherBin   string // what the other platforms' files hold, so fetching the wrong one fails
)

func buildReleases(t *testing.T) {
	t.Helper()
	builds.Do(func() {
		pub, priv, _ := ed25519.GenerateKey(nil)
		releaseKey = priv
		dir, err := os.MkdirTemp("", "v2releases") //nolint:usetesting // the builds outlive this test: every update test shares them
		if err != nil {
			panic(err)
		}
		oldBin, newBin, otherBin = filepath.Join(dir, "old"), filepath.Join(dir, "new"), filepath.Join(dir, "other")
		for path, flags := range map[string]string{
			oldBin:   "-X main.version=v0.9.0 -X main.macOSCodexCLI= -X main.signingKey=" + base64.StdEncoding.EncodeToString(pub),
			newBin:   "-X main.version=v0.9.1 -X main.macOSCodexCLI=",
			otherBin: "-X main.version=other-platform -X main.macOSCodexCLI=",
		} {
			goBuild(path, flags)
		}
	})
}

// releaseFiles are what release.sh uploads besides the checksums: a Mac zip and bare Linux binaries.
var releaseFiles = []string{"v2-macos.zip", "v2-linux-amd64", "v2-linux-arm64"}

// thisPlatform is the file this machine's v2 must download.
func thisPlatform() string {
	if runtime.GOOS == "darwin" {
		return "v2-macos.zip"
	}
	return "v2-linux-" + runtime.GOARCH
}

// zipped is binary zipped as v2, the way release.sh zips it for the Mac.
func zipped(t *testing.T, binary []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: "v2", Method: zip.Deflate}
	h.SetMode(0o755)
	w, err := zw.CreateHeader(h)
	must(t, err)
	_, err = w.Write(binary)
	must(t, errors.Join(err, zw.Close()))
	return b.Bytes()
}

// publish puts a release on the site the way release.sh does: every platform's file, their sha256s in
// one checksums.txt, and checksums.txt signed with key. binary goes in this platform's file; the
// others hold otherBin, which says it's another version.
func publish(t *testing.T, site *fakeSite, version string, binary []byte, key ed25519.PrivateKey) {
	t.Helper()
	other, _ := os.ReadFile(otherBin)
	site.latest = version
	site.release = map[string][]byte{}
	var sums []byte
	for _, name := range releaseFiles {
		b := other
		if name == thisPlatform() {
			b = binary
		}
		if strings.HasSuffix(name, ".zip") {
			b = zipped(t, b)
		}
		site.release[version+"/"+name] = b
		sums = fmt.Appendf(sums, "%x  %s\n", sha256.Sum256(b), name)
	}
	site.release[version+"/checksums.txt"] = sums
	site.release[version+"/checksums.txt.sig"] = ed25519.Sign(key, sums)
}

// installed is v0.9.0 installed the way install.sh leaves it, plus a link to it from another folder.
func installed(t *testing.T) (*fakeSite, []string, string, string) {
	t.Helper()
	buildReleases(t)
	site := startSite(t)
	home := t.TempDir()
	installedBin := filepath.Join(home, ".local/bin/v2")
	link := filepath.Join(home, "bin/v2")
	must(t, os.MkdirAll(filepath.Dir(installedBin), 0o755))
	must(t, os.MkdirAll(filepath.Dir(link), 0o755))
	b, _ := os.ReadFile(oldBin)
	must(t, os.WriteFile(installedBin, b, 0o755))
	must(t, os.Symlink(installedBin, link))
	return site, []string{"HOME=" + home, "V2_SERVER=" + site.url}, installedBin, link
}

func TestUpdateReplacesTheBinary(t *testing.T) {
	site, env, installedBin, link := installed(t)
	b, _ := os.ReadFile(newBin)
	publish(t, site, "v0.9.1", b, releaseKey)

	if out, code := runBin(t, link, t.TempDir(), env, "update"); code != 0 || !strings.Contains(out, "v0.9.0 -> v0.9.1") {
		t.Fatalf("update: exit %d: %s", code, out)
	}
	if out, _ := runBin(t, installedBin, t.TempDir(), env, "--version"); out != "v2 version v0.9.1\n" {
		t.Fatalf("after update: %q", out)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("update replaced the link instead of the binary it points to")
	}
	if entries, _ := os.ReadDir(filepath.Dir(installedBin)); len(entries) != 1 {
		t.Fatalf("left files next to v2: %v", entries)
	}
	if out, code := runBin(t, installedBin, t.TempDir(), env, "update"); code != 0 || !strings.Contains(out, "up to date") {
		t.Fatalf("second update: exit %d: %s", code, out)
	}
}

func TestUpdateRefusesABadReleaseAndKeepsTheOldBinary(t *testing.T) {
	buildReleases(t)
	newer, _ := os.ReadFile(newBin)
	_, otherKey, _ := ed25519.GenerateKey(nil)
	for _, c := range []struct {
		name, want string
		publish    func(site *fakeSite)
	}{
		{"tampered zip", "doesn't match its signed checksum", func(site *fakeSite) {
			evil := &fakeSite{}
			publish(t, evil, "v0.9.1", append(newer, "evil"...), releaseKey)
			publish(t, site, "v0.9.1", newer, releaseKey)
			for _, name := range releaseFiles {
				site.release["v0.9.1/"+name] = evil.release["v0.9.1/"+name]
			}
		}},
		{"signed by another key", "isn't signed by v2.video", func(site *fakeSite) {
			publish(t, site, "v0.9.1", newer, otherKey)
		}},
		{"binary of another version", "didn't run as v0.9.2", func(site *fakeSite) {
			publish(t, site, "v0.9.2", newer, releaseKey)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			site, env, installedBin, _ := installed(t)
			c.publish(site)
			before, _ := os.ReadFile(installedBin)
			out, code := runBin(t, installedBin, t.TempDir(), env, "update")
			if code != 1 || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d: %s", code, out)
			}
			if after, _ := os.ReadFile(installedBin); !bytes.Equal(before, after) {
				t.Fatal("the old binary changed")
			}
			if entries, _ := os.ReadDir(filepath.Dir(installedBin)); len(entries) != 1 {
				t.Fatalf("left files next to v2: %v", entries)
			}
		})
	}
}

func TestUpdateNoticeAtMostOnceADay(t *testing.T) {
	site, env, installedBin, _ := installed(t)
	publish(t, site, "v0.9.1", []byte("unused"), releaseKey)
	notice := "v2 v0.9.1 is out (you have v0.9.0): run v2 update\n"
	// comments: log, restore, export and archive add read only this computer's folders and never check.
	if out, _ := runBin(t, installedBin, t.TempDir(), env, "comments"); !strings.Contains(out, notice) {
		t.Fatalf("first command: %q", out)
	}
	if out, _ := runBin(t, installedBin, t.TempDir(), env, "comments"); strings.Contains(out, "is out") {
		t.Fatalf("second command the same day: %q", out)
	}
	if n := strings.Count(strings.Join(site.calls, " "), "cli:latest"); n != 1 {
		t.Fatalf("asked for the latest version %d times, want 1", n)
	}
}

func TestTooOldIsRefusedInTheSitesWords(t *testing.T) {
	site, env := cloneSite(t)
	site.tooOld = true
	out, code := v2(t, t.TempDir(), env, "clone", "alice/demo")
	want := "This v2 (dev) is too old for v2.video. Update with: curl -fsSL https://v2.video/install.sh | sh"
	if code != 1 || !strings.Contains(out, want) {
		t.Fatalf("exit %d: %q", code, out)
	}
}

func TestUpdateInstallsAndRefreshesSkills(t *testing.T) {
	site, env, _, link := installed(t)
	home := envValue(env, "HOME")
	env = setupEnv(home, "V2_SERVER="+site.url)

	put(t, home, ".cursor/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	put(t, home, ".claude/skills/v2/SKILL.md", "MY OWN SKILL\n")
	must(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".config", "opencode", "skills", "v2"), 0o755))
	put(t, home, "dot/v2.md", "src\n")
	must(t, os.Symlink(filepath.Join(home, "dot", "v2.md"), filepath.Join(home, ".config", "opencode", "skills", "v2", "SKILL.md")))
	put(t, home, ".agents/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")

	b, err := os.ReadFile(newBin)
	must(t, err)
	publish(t, site, "v0.9.1", b, releaseKey)

	out, code := runBin(t, link, t.TempDir(), env, "update")
	if code != 0 || !strings.Contains(out, "v0.9.0 -> v0.9.1") ||
		!strings.Contains(out, "Cursor: updated") ||
		!strings.Contains(out, "Codex: installed") ||
		!strings.Contains(out, "Agents: removed extra copy") {
		t.Fatalf("update auto-setup: exit %d:\n%s", code, out)
	}
	if strings.Contains(out, "Run `v2 setup`") || strings.Contains(out, "Run `v2 login`") {
		t.Fatalf("unexpected setup/login hint during update:\n%s", out)
	}
	if strings.Contains(out, "/plugin install v2") {
		t.Fatalf("did not expect Claude plugin tip when Claude skill was skipped:\n%s", out)
	}
	if got := read(t, filepath.Join(home, ".cursor", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
		t.Fatalf("Cursor skill not refreshed to embedded SKILL.md")
	}
	if got := read(t, filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
		t.Fatalf("Codex skill not installed by update")
	}
	if got := read(t, filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")); got != "MY OWN SKILL\n" {
		t.Fatalf("user-owned Claude skill modified: %q", got)
	}
	if got := read(t, filepath.Join(home, "dot", "v2.md")); got != "src\n" {
		t.Fatalf("symlinked OpenCode skill target modified: %q", got)
	}
	if exists(filepath.Join(home, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected redundant ~/.agents fallback copy to be removed")
	}
}

func TestUpdateAutoSetupCases(t *testing.T) {
	b, err := os.ReadFile(newBin)
	if err != nil {
		buildReleases(t)
		b, err = os.ReadFile(newBin)
	}
	must(t, err)

	// Case A: fresh .claude dir gets skill + plugin tip on update; second update when up to date stays quiet.
	siteA, envA, installedA, linkA := installed(t)
	homeA := envValue(envA, "HOME")
	must(t, os.MkdirAll(filepath.Join(homeA, ".claude"), 0o755))
	publish(t, siteA, "v0.9.1", b, releaseKey)

	outA, codeA := runBin(t, linkA, t.TempDir(), setupEnv(homeA, "V2_SERVER="+siteA.url), "update")
	if codeA != 0 || !strings.Contains(outA, "Claude Code: installed") ||
		!strings.Contains(outA, "/plugin install v2 --marketplace agentnativeinc/v2") {
		t.Fatalf("case A first update: exit %d:\n%s", codeA, outA)
	}
	if got := read(t, filepath.Join(homeA, ".claude", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
		t.Fatalf("case A: Claude skill mismatch")
	}

	outA2, codeA2 := runBin(t, installedA, t.TempDir(), setupEnv(homeA, "V2_SERVER="+siteA.url), "update")
	if codeA2 != 0 || !strings.Contains(outA2, "up to date") {
		t.Fatalf("case A second update: exit %d:\n%s", codeA2, outA2)
	}
	if strings.Contains(outA2, "Claude Code:") || strings.Contains(outA2, "/plugin install v2") {
		t.Fatalf("case A second update should be quiet when already up to date:\n%s", outA2)
	}

	// Case B: already up-to-date binary installs skill when a new concrete agent dir appears.
	must(t, os.MkdirAll(filepath.Join(homeA, ".cursor"), 0o755))
	outB, codeB := runBin(t, installedA, t.TempDir(), setupEnv(homeA, "V2_SERVER="+siteA.url), "update")
	if codeB != 0 || !strings.Contains(outB, "up to date") || !strings.Contains(outB, "Cursor: installed") {
		t.Fatalf("case B up-to-date install: exit %d:\n%s", codeB, outB)
	}
	if got := read(t, filepath.Join(homeA, ".cursor", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
		t.Fatalf("case B: Cursor skill mismatch")
	}

	// Case C: Claude user-scoped plugin active -> removes stale standalone skill, skips install & tip.
	siteC, envC, _, linkC := installed(t)
	homeC := envValue(envC, "HOME")
	put(t, homeC, ".claude/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	seedClaudeActivePlugin(t, homeC)
	publish(t, siteC, "v0.9.1", b, releaseKey)

	outC, codeC := runBin(t, linkC, t.TempDir(), setupEnv(homeC, "V2_SERVER="+siteC.url), "update")
	if codeC != 0 || !strings.Contains(outC, "Claude Code: v2 plugin already installed, removed old skill") {
		t.Fatalf("case C plugin cleanup: exit %d:\n%s", codeC, outC)
	}
	if exists(filepath.Join(homeC, ".claude", "skills", "v2", "SKILL.md")) {
		t.Fatalf("case C: expected stale standalone Claude skill to be removed")
	}
	if strings.Contains(outC, "/plugin install v2") {
		t.Fatalf("case C: unexpected plugin tip:\n%s", outC)
	}

	// Case D: no concrete agent dirs -> update does not create ~/.agents/skills/v2/SKILL.md.
	siteD, envD, _, linkD := installed(t)
	homeD := envValue(envD, "HOME")
	publish(t, siteD, "v0.9.1", b, releaseKey)

	outD, codeD := runBin(t, linkD, t.TempDir(), setupEnv(homeD, "V2_SERVER="+siteD.url), "update")
	if codeD != 0 || !strings.Contains(outD, "v0.9.0 -> v0.9.1") {
		t.Fatalf("case D update: exit %d:\n%s", codeD, outD)
	}
	if exists(filepath.Join(homeD, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("case D: did not expect ~/.agents skill without concrete agents")
	}
}

func TestUpdateClaudePluginLifecycle(t *testing.T) {
	b, err := os.ReadFile(newBin)
	if err != nil {
		buildReleases(t)
		b, err = os.ReadFile(newBin)
	}
	must(t, err)

	fakeBin := filepath.Join(t.TempDir(), "bin")
	logPath := filepath.Join(t.TempDir(), "claude.log")
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	writeFakeClaude(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	// 1. v2 update installs the Claude plugin directly and cleans up old managed SKILL.md.
	site, env, installedBin, link := installed(t)
	home := envValue(env, "HOME")
	put(t, home, ".claude/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	publish(t, site, "v0.9.1", b, releaseKey)

	runEnv := func(mode string) []string {
		return setupEnv(home, "V2_SERVER="+site.url, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE="+mode)
	}
	out, code := runBin(t, link, t.TempDir(), runEnv("install"), "update")
	if code != 0 || !strings.Contains(out, "Claude Code: installed plugin (v2@agentnativeinc), removed old skill") {
		t.Fatalf("update install plugin: exit %d:\n%s", code, out)
	}
	if strings.Contains(out, "/plugin install v2") {
		t.Fatalf("did not expect plugin tip on direct install:\n%s", out)
	}
	if exists(filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected stale standalone Claude skill to be removed")
	}

	// 2. Subsequent v2 update (already on latest) refreshes marketplace and updates plugin when changed.
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	out2, code2 := runBin(t, installedBin, t.TempDir(), runEnv("bump"), "update")
	if code2 != 0 || !strings.Contains(out2, "up to date") || !strings.Contains(out2, "Claude Code: updated plugin (v2@agentnativeinc)") {
		t.Fatalf("update plugin bump: exit %d:\n%s", code2, out2)
	}
	wantCalls := "|plugin marketplace update agentnativeinc\n" +
		"|plugin update v2@agentnativeinc --scope user\n"
	if got := read(t, logPath); got != wantCalls {
		t.Fatalf("unexpected claude update calls:\n%s", got)
	}

	// 3. Up-to-date plugin stays quiet during v2 update.
	out3, code3 := runBin(t, installedBin, t.TempDir(), runEnv("noop"), "update")
	if code3 != 0 || !strings.Contains(out3, "up to date") || strings.Contains(out3, "Claude Code:") {
		t.Fatalf("update noop should stay quiet: exit %d:\n%s", code3, out3)
	}

	// 4. Disabled plugin stays quiet and untouched during v2 update.
	put(t, home, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":false}}`)
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	out4, code4 := runBin(t, installedBin, t.TempDir(), runEnv("install"), "update")
	if code4 != 0 || strings.Contains(out4, "Claude Code:") || read(t, logPath) != "" {
		t.Fatalf("disabled plugin should stay quiet and skip CLI: exit %d:\n%s\nlog:\n%s", code4, out4, read(t, logPath))
	}

	// 5. Offline failure during v2 update falls back to SKILL.md + manual tip.
	siteOff, envOff, _, linkOff := installed(t)
	homeOff := envValue(envOff, "HOME")
	must(t, os.MkdirAll(filepath.Join(homeOff, ".claude"), 0o755))
	publish(t, siteOff, "v0.9.1", b, releaseKey)
	offEnv := setupEnv(homeOff, "V2_SERVER="+siteOff.url, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE=fail")
	outOff, codeOff := runBin(t, linkOff, t.TempDir(), offEnv, "update")
	if codeOff != 0 || !strings.Contains(outOff, "Claude Code: installed") || !strings.Contains(outOff, "/plugin install v2 --marketplace agentnativeinc/v2") {
		t.Fatalf("offline fallback during update failed: exit %d:\n%s", codeOff, outOff)
	}
	if got := read(t, filepath.Join(homeOff, ".claude", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
		t.Fatalf("offline fallback SKILL.md mismatch")
	}
}

func TestUpdateCodexAndAntigravityPluginLifecycle(t *testing.T) {
	b, err := os.ReadFile(newBin)
	if err != nil {
		buildReleases(t)
		b, err = os.ReadFile(newBin)
	}
	must(t, err)

	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	// 1. v2 update installs Codex & Antigravity plugins directly and removes stale managed SKILL.md files.
	site, env, installedBin, link := installed(t)
	home := envValue(env, "HOME")
	codexRoot := filepath.Join(home, ".codex")
	geminiConfigRoot := filepath.Join(home, ".gemini", "config")
	must(t, os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o755))
	put(t, home, ".codex/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	put(t, home, ".gemini/config/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	publish(t, site, "v0.9.1", b, releaseKey)

	runEnv := func(codexMode, agyMode string) []string {
		return setupEnv(
			home,
			"V2_SERVER="+site.url,
			"PATH="+pathWithFake,
			"FAKE_CODEX_LOG="+codexLog,
			"FAKE_CODEX_MODE="+codexMode,
			"FAKE_AGY_LOG="+agyLog,
			"FAKE_AGY_MODE="+agyMode,
		)
	}
	out, code := runBin(t, link, t.TempDir(), runEnv("install", "install"), "update")
	if code != 0 ||
		!strings.Contains(out, "Codex: installed plugin (v2@agentnativeinc), removed old skill") ||
		!strings.Contains(out, "Antigravity: installed plugin (v2), removed old skill") {
		t.Fatalf("update install plugins: exit %d:\n%s", code, out)
	}
	if exists(filepath.Join(codexRoot, "skills", "v2", "SKILL.md")) || exists(filepath.Join(geminiConfigRoot, "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected stale standalone skills to be removed")
	}

	// 2. Subsequent v2 update (already on latest) updates plugins when changed.
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	out2, code2 := runBin(t, installedBin, t.TempDir(), runEnv("bump", "bump"), "update")
	if code2 != 0 || !strings.Contains(out2, "up to date") ||
		!strings.Contains(out2, "Codex: updated plugin (v2@agentnativeinc)") ||
		!strings.Contains(out2, "Antigravity: updated plugin (v2)") {
		t.Fatalf("update plugin bump: exit %d:\n%s", code2, out2)
	}
	wantCodexCalls := "|plugin marketplace upgrade agentnativeinc\n" +
		"|plugin add v2@agentnativeinc\n"
	if got := read(t, codexLog); got != wantCodexCalls {
		t.Fatalf("unexpected codex update calls:\n%s", got)
	}
	if got := read(t, agyLog); got != home+"|plugin install https://github.com/agentnativeinc/v2\n" {
		t.Fatalf("unexpected agy update calls:\n%s", got)
	}

	// 3. Up-to-date plugins stay quiet during v2 update.
	out3, code3 := runBin(t, installedBin, t.TempDir(), runEnv("noop", "noop"), "update")
	if code3 != 0 || !strings.Contains(out3, "up to date") ||
		strings.Contains(out3, "Codex:") || strings.Contains(out3, "Antigravity:") {
		t.Fatalf("update noop should stay quiet: exit %d:\n%s", code3, out3)
	}

	// 4. Disabled plugins stay quiet and untouched during v2 update.
	put(t, home, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n")
	put(t, home, ".gemini/config/config.json", `{"plugins":{"v2":{"enabled":false}}}`)
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	out4, code4 := runBin(t, installedBin, t.TempDir(), runEnv("install", "install"), "update")
	if code4 != 0 || strings.Contains(out4, "Codex:") || strings.Contains(out4, "Antigravity:") ||
		read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("disabled plugins should stay quiet and skip CLIs: exit %d:\n%s\ncodex=%q\nagy=%q", code4, out4, read(t, codexLog), read(t, agyLog))
	}

	// 5. Offline failure during v2 update falls back cleanly to standalone SKILL.md.
	siteOff, envOff, _, linkOff := installed(t)
	homeOff := envValue(envOff, "HOME")
	must(t, os.MkdirAll(filepath.Join(homeOff, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(homeOff, ".gemini", "config"), 0o755))
	publish(t, siteOff, "v0.9.1", b, releaseKey)
	offEnv := setupEnv(
		homeOff,
		"V2_SERVER="+siteOff.url,
		"PATH="+pathWithFake,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_CODEX_MODE=fail",
		"FAKE_AGY_LOG="+agyLog,
		"FAKE_AGY_MODE=fail",
	)
	outOff, codeOff := runBin(t, linkOff, t.TempDir(), offEnv, "update")
	if codeOff != 0 || !strings.Contains(outOff, "Codex: installed") || !strings.Contains(outOff, "Antigravity: installed") {
		t.Fatalf("offline fallback during update failed: exit %d:\n%s", codeOff, outOff)
	}
	want := wantSetupSkill(t)
	if read(t, filepath.Join(homeOff, ".codex", "skills", "v2", "SKILL.md")) != want ||
		read(t, filepath.Join(homeOff, ".gemini", "config", "skills", "v2", "SKILL.md")) != want {
		t.Fatalf("offline fallback SKILL.md mismatch")
	}
}

func TestNewVersionSetsUpAgentsOnItsFirstCommand(t *testing.T) {
	buildReleases(t)
	fakeBin := filepath.Join(t.TempDir(), "bin")
	logPath := filepath.Join(t.TempDir(), "claude.log")
	writeFakeClaude(t, fakeBin)
	site := startSite(t)
	installCall := "|plugin install v2 --marketplace agentnativeinc/v2 --scope user\n"
	newHome := func() string {
		home := t.TempDir()
		must(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
		put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
		return home
	}
	// guide returns stdout and stderr apart, to show setup leaves the command's own output alone.
	guide := func(home, claudeMode string) (string, string) {
		cmd := exec.Command(newBin, "guide")
		cmd.Dir = home
		cmd.Env = append(os.Environ(), setupEnv(home, "V2_SERVER="+site.url, "PATH="+fakeBin+string(os.PathListSeparator)+pathWithoutAgentCLIs(),
			"FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE="+claudeMode)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.Output()
		must(t, err)
		return string(stdout), stderr.String()
	}

	home := newHome()
	if out, _ := runBin(t, newBin, home, setupEnv(home, "PATH="+fakeBin, "FAKE_CLAUDE_LOG="+logPath), "--version"); out != "v2 version v0.9.1\n" || read(t, logPath) != "" {
		t.Fatalf("--version is how v2 update checks a download, so it sets nothing up: %q, calls %q", out, read(t, logPath))
	}
	stdout, stderr := guide(home, "install")
	if !strings.Contains(stderr, "Claude Code: installed plugin (v2@agentnativeinc)") || read(t, logPath) != installCall {
		t.Fatalf("first command: calls %q, stderr:\n%s", read(t, logPath), stderr)
	}
	if again, stderr := guide(home, "install"); again != stdout || stderr != "" || read(t, logPath) != installCall {
		t.Fatalf("second command: calls %q, stderr %q, same stdout %v", read(t, logPath), stderr, again == stdout)
	}

	home = newHome()
	if _, stderr := guide(home, "fail"); !strings.Contains(stderr, "Claude Code: couldn't install the v2 plugin") {
		t.Fatalf("a failed setup says so: %s", stderr)
	}
	if _, stderr := guide(home, "fail"); stderr != "" || read(t, logPath) != installCall {
		t.Fatalf("a failed setup is shown once, not on every command: calls %q, stderr %q", read(t, logPath), stderr)
	}

	home = newHome()
	hang := filepath.Join(t.TempDir(), "bin")
	must(t, os.MkdirAll(hang, 0o755))
	started := filepath.Join(t.TempDir(), "started")
	must(t, os.WriteFile(filepath.Join(hang, "claude"), []byte("#!/bin/sh\ntouch "+started+"\nsleep 30\n"), 0o755))
	cmd := exec.Command(newBin, "guide")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), setupEnv(home, "V2_SERVER="+site.url, "PATH="+hang+string(os.PathListSeparator)+pathWithoutAgentCLIs())...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	must(t, cmd.Start())
	for !exists(started) {
		time.Sleep(10 * time.Millisecond)
	}
	must(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGINT))
	_ = cmd.Wait()
	if _, stderr := guide(home, "install"); !strings.Contains(stderr, "Claude Code: installed plugin") {
		t.Fatalf("a setup cut short by Ctrl-C runs again on the next command: %s", stderr)
	}
}

func TestFirstCommandAfterUpdateDoesNotSetUpAgain(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	logPath := filepath.Join(t.TempDir(), "claude.log")
	writeFakeClaude(t, fakeBin)
	installCall := "|plugin install v2 --marketplace agentnativeinc/v2 --scope user\n"
	releases, env, installedBin, link := installed(t)
	home := envValue(env, "HOME")
	must(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	b, _ := os.ReadFile(newBin)
	publish(t, releases, "v0.9.1", b, releaseKey)
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	env = setupEnv(home, "V2_SERVER="+releases.url, "PATH="+fakeBin+string(os.PathListSeparator)+pathWithoutAgentCLIs(), "FAKE_CLAUDE_LOG="+logPath)
	if out, code := runBin(t, link, t.TempDir(), env, "update"); code != 0 || read(t, logPath) != installCall {
		t.Fatalf("update: exit %d, calls %q:\n%s", code, read(t, logPath), out)
	}
	if out, _ := runBin(t, installedBin, home, env, "guide"); strings.Contains(out, "Claude Code") || read(t, logPath) != installCall {
		t.Fatalf("first command after update set up again: calls %q:\n%s", read(t, logPath), out)
	}
}

func TestUpdateShowsWhySetupFailed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores chmod 0555")
	}
	site, env, installedBin, link := installed(t)
	home := envValue(env, "HOME")
	env = setupEnv(home, "V2_SERVER="+site.url)
	skills := filepath.Join(home, ".claude", "skills")
	must(t, os.MkdirAll(skills, 0o755))
	must(t, os.Chmod(skills, 0o555))
	t.Cleanup(func() { _ = os.Chmod(skills, 0o755) })
	b, _ := os.ReadFile(newBin)
	publish(t, site, "v0.9.1", b, releaseKey)
	out, code := runBin(t, link, t.TempDir(), env, "update")
	if code != 0 || !strings.Contains(out, "v0.9.0 -> v0.9.1") || !strings.Contains(out, "Error: Claude Code:") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if out, _ := runBin(t, installedBin, home, env, "guide"); strings.Contains(out, "Claude Code") {
		t.Fatalf("a failed setup is shown once, not again on the next command:\n%s", out)
	}
	if out, code := runBin(t, installedBin, t.TempDir(), env, "update"); code != 0 || !strings.Contains(out, "up to date") || !strings.Contains(out, "Error: Claude Code:") {
		t.Fatalf("up to date: exit %d:\n%s", code, out)
	}
}

// Agents often run v2 in a sandbox that can't write its settings; setup must not start on every command there.
func TestNoSetupWhereSettingsCantBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores chmod 0555")
	}
	buildReleases(t)
	fakeBin := filepath.Join(t.TempDir(), "bin")
	logPath := filepath.Join(t.TempDir(), "claude.log")
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	writeFakeClaude(t, fakeBin)
	home := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	settings := filepath.Join(home, ".config")
	if runtime.GOOS == "darwin" {
		settings = filepath.Join(home, "Library", "Application Support")
	}
	must(t, os.MkdirAll(settings, 0o755))
	must(t, os.Chmod(settings, 0o555))
	t.Cleanup(func() { _ = os.Chmod(settings, 0o755) })
	env := setupEnv(home, "V2_SERVER="+startSite(t).url, "PATH="+fakeBin+string(os.PathListSeparator)+pathWithoutAgentCLIs(), "FAKE_CLAUDE_LOG="+logPath)
	for range 2 {
		if out, _ := runBin(t, newBin, home, env, "guide"); strings.Contains(out, "Claude Code") || read(t, logPath) != "" {
			t.Fatalf("calls %q:\n%s", read(t, logPath), out)
		}
	}
}
