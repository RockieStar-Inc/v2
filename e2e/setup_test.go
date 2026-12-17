package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testSetupMarker = "<!-- installed by v2 setup -->"

func wantSetupSkill(t *testing.T) string {
	t.Helper()

	return strings.TrimRight(read(t, "../plugin/skills/v2/SKILL.md"), "\n") + "\n\n" + testSetupMarker + "\n"
}

func pathWithoutAgentCLIs() string {
	var kept []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		skip := false
		for _, name := range []string{"claude", "codex", "agy"} {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		kept = append(kept, dir)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func writeFakeClaude(t *testing.T, dir string) {
	t.Helper()
	script := `#!/bin/sh
set -eu
echo "${CLAUDE_CONFIG_DIR:-}|$*" >> "$FAKE_CLAUDE_LOG"
cfg="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
case "${FAKE_CLAUDE_MODE:-install}" in
  fail)
    echo "fatal: unable to access 'https://github.com/agentnativeinc/v2/'" >&2
    exit 1
    ;;
  install)
    mkdir -p "$cfg/plugins/cache/agentnativeinc/v2/111111111111/.claude-plugin" "$cfg/plugins/marketplaces/agentnativeinc"
    cat > "$cfg/plugins/cache/agentnativeinc/v2/111111111111/.claude-plugin/plugin.json" <<'JSON'
{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}
JSON
    cat > "$cfg/plugins/known_marketplaces.json" <<JSON
{"agentnativeinc":{"source":{"source":"github","repo":"agentnativeinc/v2"},"installLocation":"$cfg/plugins/marketplaces/agentnativeinc"}}
JSON
    cat > "$cfg/plugins/installed_plugins.json" <<JSON
{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"111111111111","installPath":"$cfg/plugins/cache/agentnativeinc/v2/111111111111"}]}}
JSON
    cat > "$cfg/settings.json" <<'JSON'
{"enabledPlugins":{"v2@agentnativeinc":true}}
JSON
    exit 0
    ;;
  bump)
    if [ "${1:-} ${2:-} ${3:-}" = "plugin marketplace update" ]; then
      : > "$cfg/plugins/.refreshed"
      exit 0
    fi
    if [ "${1:-} ${2:-}" = "plugin update" ] && [ -f "$cfg/plugins/.refreshed" ]; then
      mkdir -p "$cfg/plugins/cache/agentnativeinc/v2/222222222222/.claude-plugin" "$cfg/plugins/marketplaces/agentnativeinc"
      cat > "$cfg/plugins/cache/agentnativeinc/v2/222222222222/.claude-plugin/plugin.json" <<'JSON'
{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}
JSON
      cat > "$cfg/plugins/known_marketplaces.json" <<JSON
{"agentnativeinc":{"source":{"source":"github","repo":"agentnativeinc/v2"},"installLocation":"$cfg/plugins/marketplaces/agentnativeinc"}}
JSON
      cat > "$cfg/plugins/installed_plugins.json" <<JSON
{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"222222222222","installPath":"$cfg/plugins/cache/agentnativeinc/v2/222222222222"}]}}
JSON
      exit 0
    fi
    exit 0
    ;;
  noop)
    exit 0
    ;;
esac
`
	path := filepath.Join(dir, "claude")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(path, []byte(script), 0o755))
}

func seedClaudeActivePlugin(t *testing.T, home string) {
	t.Helper()
	cacheDir := filepath.Join(home, ".claude", "plugins", "cache", "agentnativeinc", "v2", "111111111111")
	mpDir := filepath.Join(home, ".claude", "plugins", "marketplaces", "agentnativeinc")
	must(t, os.MkdirAll(mpDir, 0o755))
	put(t, cacheDir, ".claude-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	put(t, home, ".claude/plugins/known_marketplaces.json", `{"agentnativeinc":{"installLocation":"`+mpDir+`"}}`)
	put(t, home, ".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"111111111111","installPath":"`+cacheDir+`"}]}}`)
	put(t, home, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":true}}`)
}

func writeFakeCodex(t *testing.T, dir string) {
	t.Helper()
	script := `#!/bin/sh
set -eu
echo "${CODEX_HOME:-}|$*" >> "$FAKE_CODEX_LOG"
cfg="${CODEX_HOME:-$HOME/.codex}"
case "${FAKE_CODEX_MODE:-install}" in
  fail)
    echo "fatal: unable to access 'https://github.com/agentnativeinc/v2/'" >&2
    exit 1
    ;;
  install)
    case "$*" in
      "plugin marketplace add agentnativeinc/v2")
        mkdir -p "$cfg/.tmp/marketplaces/agentnativeinc"
        exit 0
        ;;
      "plugin add v2@agentnativeinc")
        mkdir -p "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/skills/v2" "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/.codex-plugin"
        printf 'v1\n' > "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/skills/v2/SKILL.md"
        cat > "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/.codex-plugin/plugin.json" <<'JSON'
{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}
JSON
        if grep -q 'source_type = "local"' "$cfg/config.toml" 2>/dev/null; then
          printf '\n[plugins."v2@agentnativeinc"]\nenabled = true\n' >> "$cfg/config.toml"
        else
          cat > "$cfg/config.toml" <<'TOML'
[marketplaces.agentnativeinc]
source_type = "git"
source = "https://github.com/agentnativeinc/v2.git"

[plugins."v2@agentnativeinc"]
enabled = true
TOML
        fi
        exit 0
        ;;
    esac
    exit 0
    ;;
  bump)
    case "$*" in
      "plugin marketplace upgrade agentnativeinc"|"plugin marketplace add agentnativeinc/v2")
        mkdir -p "$cfg/.tmp/marketplaces/agentnativeinc"
        : > "$cfg/.tmp/marketplaces/agentnativeinc/.upgraded"
        exit 0
        ;;
      "plugin add v2@agentnativeinc")
        if [ -f "$cfg/.tmp/marketplaces/agentnativeinc/.upgraded" ]; then
          mkdir -p "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/skills/v2" "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/.codex-plugin"
          printf 'v2\n' > "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/skills/v2/SKILL.md"
          cat > "$cfg/plugins/cache/agentnativeinc/v2/0.0.2/.codex-plugin/plugin.json" <<'JSON'
{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}
JSON
        fi
        exit 0
        ;;
    esac
    exit 0
    ;;
  noop)
    exit 0
    ;;
esac
`
	path := filepath.Join(dir, "codex")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(path, []byte(script), 0o755))
}

func writeFakeAgy(t *testing.T, dir string) {
	t.Helper()
	script := `#!/bin/sh
set -eu
echo "${HOME:-}|$*" >> "$FAKE_AGY_LOG"
case "${FAKE_AGY_MODE:-install}" in
  fail)
    echo "fatal: unable to access 'https://github.com/agentnativeinc/v2/'" >&2
    exit 1
    ;;
  install)
    if [ "$*" = "plugin install https://github.com/agentnativeinc/v2" ]; then
      mkdir -p "$HOME/.gemini/config/plugins/v2/skills/v2" "$HOME/.gemini/config/plugins/v2/.antigravity-plugin"
      printf 'v1\n' > "$HOME/.gemini/config/plugins/v2/skills/v2/SKILL.md"
      cat > "$HOME/.gemini/config/plugins/v2/.antigravity-plugin/plugin.json" <<'JSON'
{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}
JSON
    fi
    exit 0
    ;;
  bump)
    if [ "$*" = "plugin install https://github.com/agentnativeinc/v2" ]; then
      mkdir -p "$HOME/.gemini/config/plugins/v2/skills/v2" "$HOME/.gemini/config/plugins/v2/.antigravity-plugin"
      printf 'v2\n' > "$HOME/.gemini/config/plugins/v2/skills/v2/SKILL.md"
      cat > "$HOME/.gemini/config/plugins/v2/.antigravity-plugin/plugin.json" <<'JSON'
{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}
JSON
    fi
    exit 0
    ;;
  noop)
    exit 0
    ;;
esac
`
	path := filepath.Join(dir, "agy")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(path, []byte(script), 0o755))
}

func setupEnv(home string, extra ...string) []string {
	env := make([]string, 0, 5+len(extra))
	env = append(env,
		"HOME="+home,
		"PATH="+pathWithoutAgentCLIs(),
		"XDG_CONFIG_HOME=",
		"CLAUDE_CONFIG_DIR=",
		"CODEX_HOME=",
	)

	return append(env, extra...)
}

func TestSetupInstallsAndUpdates(t *testing.T) {
	home := t.TempDir()
	env := setupEnv(home)

	agentDirs := []string{
		".claude",
		".codex",
		".cursor",
		".gemini/config",
		".config/opencode",
	}
	for _, dir := range agentDirs {
		must(t, os.MkdirAll(filepath.Join(home, dir), 0o755))
	}

	want := wantSetupSkill(t)
	skillPaths := []string{
		filepath.Join(home, ".claude", "skills", "v2", "SKILL.md"),
		filepath.Join(home, ".codex", "skills", "v2", "SKILL.md"),
		filepath.Join(home, ".cursor", "skills", "v2", "SKILL.md"),
		filepath.Join(home, ".gemini", "config", "skills", "v2", "SKILL.md"),
		filepath.Join(home, ".config", "opencode", "skills", "v2", "SKILL.md"),
	}

	out := mustRun(t, home, env, "setup")
	for _, path := range skillPaths {
		if got := read(t, path); got != want {
			t.Fatalf("%s content mismatch", path)
		}
	}
	if !strings.Contains(out, "/plugin install v2 --marketplace agentnativeinc/v2") {
		t.Fatalf("expected Claude plugin tip in output, got:\n%s", out)
	}
	if !strings.Contains(out, "v2 login") {
		t.Fatalf("expected login prompt in output, got:\n%s", out)
	}

	out = mustRun(t, home, env, "setup")
	for _, agent := range []string{"Claude Code", "Codex", "Cursor", "Antigravity", "OpenCode"} {
		if !strings.Contains(out, agent+": up to date") {
			t.Fatalf("expected %s up to date in output, got:\n%s", agent, out)
		}
	}

	put(t, home, ".cursor/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	out = mustRun(t, home, env, "setup")
	if !strings.Contains(out, "Cursor: updated") {
		t.Fatalf("expected Cursor updated in output, got:\n%s", out)
	}
	if got := read(t, filepath.Join(home, ".cursor/skills/v2/SKILL.md")); got != want {
		t.Fatalf("Cursor skill not restored to embedded SKILL.md")
	}

	// Antigravity CLI/legacy directories also install into ~/.gemini/config/skills/v2/SKILL.md.
	for _, detectDir := range []string{".gemini/antigravity-cli", ".gemini/antigravity"} {
		agyHome := t.TempDir()
		must(t, os.MkdirAll(filepath.Join(agyHome, detectDir), 0o755))
		agyOut := mustRun(t, agyHome, setupEnv(agyHome), "setup")
		if !strings.Contains(agyOut, "Antigravity: installed") {
			t.Fatalf("%s did not detect Antigravity:\n%s", detectDir, agyOut)
		}
		if got := read(t, filepath.Join(agyHome, ".gemini", "config", "skills", "v2", "SKILL.md")); got != want {
			t.Fatalf("%s installed wrong Antigravity skill content", detectDir)
		}
		if exists(filepath.Join(agyHome, ".gemini", "antigravity", "skills", "v2", "SKILL.md")) {
			t.Fatalf("%s wrote to legacy antigravity/skills path", detectDir)
		}
	}
}

func TestSetupFallbackToAgentsDir(t *testing.T) {
	home := t.TempDir()
	env := setupEnv(home)
	want := wantSetupSkill(t)
	fallback := filepath.Join(home, ".agents", "skills", "v2", "SKILL.md")

	out := mustRun(t, home, env, "setup")
	if !strings.Contains(out, "Agents: installed") {
		t.Fatalf("expected Agents fallback install, got:\n%s", out)
	}
	if got := read(t, fallback); got != want {
		t.Fatalf("fallback skill mismatch")
	}

	out = mustRun(t, home, env, "setup")
	if !strings.Contains(out, "Agents: up to date") {
		t.Fatalf("expected Agents up to date on second run, got:\n%s", out)
	}

	// Adding a concrete agent cleans up the managed ~/.agents fallback copy.
	must(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o755))
	out = mustRun(t, home, env, "setup")
	if !strings.Contains(out, "Codex: installed") || !strings.Contains(out, "Agents: removed extra copy") {
		t.Fatalf("expected Codex install and fallback removal, got:\n%s", out)
	}
	if exists(fallback) {
		t.Fatalf("expected redundant %s to be removed", fallback)
	}
	if got := read(t, filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("Codex skill mismatch")
	}

	// When both ~/.codex and ~/.agents already exist, ~/.agents is not written.
	bothHome := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(bothHome, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(bothHome, ".agents"), 0o755))
	bothOut := mustRun(t, bothHome, setupEnv(bothHome), "setup")
	if !strings.Contains(bothOut, "Codex: installed") || strings.Contains(bothOut, "Agents:") {
		t.Fatalf("expected only Codex when .codex and .agents exist, got:\n%s", bothOut)
	}
	if exists(filepath.Join(bothHome, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("did not expect ~/.agents fallback when Codex exists")
	}
}

func TestSetupSkipsAgentsWithPluginInstalled(t *testing.T) {
	home := t.TempDir()
	env := setupEnv(home)
	want := wantSetupSkill(t)

	claudeSkill := filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")
	put(t, home, ".claude/skills/v2/SKILL.md", want)
	seedClaudeActivePlugin(t, home)

	must(t, os.MkdirAll(filepath.Join(home, ".codex", "plugins", "cache", "agentnativeinc", "v2"), 0o755))
	put(t, home, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\nenabled = true\n")
	must(t, os.MkdirAll(filepath.Join(home, ".agents"), 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".cursor"), 0o755))

	out := mustRun(t, home, env, "setup")
	if !strings.Contains(out, "Claude Code: v2 plugin already installed, removed old skill") {
		t.Fatalf("expected Claude plugin migration notice, got:\n%s", out)
	}
	if !strings.Contains(out, "Codex: v2 plugin already installed") {
		t.Fatalf("expected Codex plugin notice, got:\n%s", out)
	}
	if exists(claudeSkill) {
		t.Fatalf("expected standalone Claude skill to be removed when plugin is installed")
	}
	if exists(filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")) {
		t.Fatalf("did not expect Codex skill file when plugin is installed")
	}
	if exists(filepath.Join(home, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("did not expect ~/.agents skill file when Codex plugin is installed")
	}
	if !exists(filepath.Join(home, ".cursor", "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected Cursor skill file to be installed")
	}
	if strings.Contains(out, "/plugin install v2") {
		t.Fatalf("did not expect Claude plugin tip when plugin already installed, got:\n%s", out)
	}
}

func TestSetupInstallsWhenPluginInactiveOrScoped(t *testing.T) {
	want := wantSetupSkill(t)

	claudeCases := []struct {
		name      string
		installed string
		settings  string
	}{
		{
			name:      "project_scope",
			installed: `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"project"}]}}`,
			settings:  `{}`,
		},
		{
			name:      "local_scope",
			installed: `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"local"}]}}`,
			settings:  `{}`,
		},
		{
			name:      "empty_entries",
			installed: `{"version":2,"plugins":{"v2@agentnativeinc":[]}}`,
			settings:  `{}`,
		},
	}

	for _, tc := range claudeCases {
		home := t.TempDir()
		put(t, home, ".claude/plugins/installed_plugins.json", tc.installed)
		put(t, home, ".claude/settings.json", tc.settings)
		out := mustRun(t, home, setupEnv(home), "setup")
		if !strings.Contains(out, "Claude Code: installed") {
			t.Fatalf("%s: expected standalone Claude skill install, got:\n%s", tc.name, out)
		}
		if got := read(t, filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")); got != want {
			t.Fatalf("%s: installed skill mismatch", tc.name)
		}
	}

	// Disabled user plugin stays disabled and never gets a duplicate standalone skill.
	disabledHome := t.TempDir()
	put(t, disabledHome, ".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user"}]}}`)
	put(t, disabledHome, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":false}}`)
	disabledOut := mustRun(t, disabledHome, setupEnv(disabledHome), "setup")
	if !strings.Contains(disabledOut, "Claude Code: v2 plugin is disabled (run /plugin enable v2@agentnativeinc in Claude Code)") {
		t.Fatalf("disabled_user_plugin: expected disabled notice, got:\n%s", disabledOut)
	}
	if exists(filepath.Join(disabledHome, ".claude", "skills", "v2", "SKILL.md")) {
		t.Fatalf("disabled_user_plugin: did not expect standalone skill install")
	}
	if got := read(t, filepath.Join(disabledHome, ".claude", "settings.json")); got != `{"enabledPlugins":{"v2@agentnativeinc":false}}` {
		t.Fatalf("disabled_user_plugin: settings modified: %q", got)
	}

	codexCachedHome := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(codexCachedHome, ".codex", "plugins", "cache", "agentnativeinc", "v2"), 0o755))
	put(t, codexCachedHome, ".codex/config.toml", "[marketplaces.agentnativeinc]\nsource_type = \"local\"\n")
	codexCachedOut := mustRun(t, codexCachedHome, setupEnv(codexCachedHome), "setup")
	if !strings.Contains(codexCachedOut, "Codex: installed") {
		t.Fatalf("codex cached_only: expected standalone Codex skill install, got:\n%s", codexCachedOut)
	}
	if got := read(t, filepath.Join(codexCachedHome, ".codex", "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("codex cached_only: installed skill mismatch")
	}

	codexDisabledHome := t.TempDir()
	codexDisabledCfg := "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n"
	must(t, os.MkdirAll(filepath.Join(codexDisabledHome, ".codex", "plugins", "cache", "agentnativeinc", "v2"), 0o755))
	put(t, codexDisabledHome, ".codex/config.toml", codexDisabledCfg)
	codexDisabledOut := mustRun(t, codexDisabledHome, setupEnv(codexDisabledHome), "setup")
	if !strings.Contains(codexDisabledOut, "Codex: v2 plugin is disabled") {
		t.Fatalf("codex disabled: expected disabled notice, got:\n%s", codexDisabledOut)
	}
	if exists(filepath.Join(codexDisabledHome, ".codex", "skills", "v2", "SKILL.md")) {
		t.Fatalf("codex disabled: did not expect standalone skill install")
	}
	if got := read(t, filepath.Join(codexDisabledHome, ".codex", "config.toml")); got != codexDisabledCfg {
		t.Fatalf("codex disabled: config.toml modified: %q", got)
	}

	agyDisabledHome := t.TempDir()
	agyDisabledCfg := `{"plugins":{"v2":{"enabled":false}}}`
	put(t, agyDisabledHome, ".gemini/config/plugins/v2/.antigravity-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	put(t, agyDisabledHome, ".gemini/config/config.json", agyDisabledCfg)
	agyDisabledOut := mustRun(t, agyDisabledHome, setupEnv(agyDisabledHome), "setup")
	if !strings.Contains(agyDisabledOut, "Antigravity: v2 plugin is disabled") {
		t.Fatalf("antigravity disabled: expected disabled notice, got:\n%s", agyDisabledOut)
	}
	if exists(filepath.Join(agyDisabledHome, ".gemini", "config", "skills", "v2", "SKILL.md")) {
		t.Fatalf("antigravity disabled: did not expect standalone skill install")
	}
	if got := read(t, filepath.Join(agyDisabledHome, ".gemini", "config", "config.json")); got != agyDisabledCfg {
		t.Fatalf("antigravity disabled: config.json modified: %q", got)
	}
}

func TestSetupPreservesUnownedFilesAndSymlinks(t *testing.T) {
	home := t.TempDir()
	env := setupEnv(home)

	// 1. User-authored regular SKILL.md without marker.
	put(t, home, ".claude/skills/v2/SKILL.md", "MY OWN SKILL\n")

	// 2. Symlinked SKILL.md pointing to dotfiles.
	must(t, os.MkdirAll(filepath.Join(home, ".codex", "skills", "v2"), 0o755))
	put(t, home, "dot/v2.md", "src\n")
	must(t, os.Symlink(filepath.Join(home, "dot", "v2.md"), filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")))

	// 3. Symlinked skills/v2 directory pointing to an external checkout.
	must(t, os.MkdirAll(filepath.Join(home, ".cursor", "skills"), 0o755))
	put(t, home, "ext/v2/SKILL.md", "ext skill\n")
	must(t, os.Symlink(filepath.Join(home, "ext", "v2"), filepath.Join(home, ".cursor", "skills", "v2")))

	// 4. Dangling skills/v2 symlink.
	must(t, os.MkdirAll(filepath.Join(home, ".config", "opencode", "skills"), 0o755))
	must(t, os.Symlink(filepath.Join(home, "nonexistent"), filepath.Join(home, ".config", "opencode", "skills", "v2")))

	out := mustRun(t, home, env, "setup")
	for _, agent := range []string{"Claude Code: skipped", "Codex: skipped", "Cursor: skipped", "OpenCode: skipped"} {
		if !strings.Contains(out, agent) {
			t.Fatalf("setup missing %q in:\n%s", agent, out)
		}
	}

	if got := read(t, filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")); got != "MY OWN SKILL\n" {
		t.Fatalf("user-authored skill modified: %q", got)
	}
	if got := read(t, filepath.Join(home, "dot", "v2.md")); got != "src\n" {
		t.Fatalf("dotfile symlink target modified: %q", got)
	}
	if got := read(t, filepath.Join(home, "ext", "v2", "SKILL.md")); got != "ext skill\n" {
		t.Fatalf("external symlinked directory modified: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(home, ".config", "opencode", "skills", "v2")); err != nil {
		t.Fatalf("dangling symlink unexpectedly removed: %v", err)
	}
}

func TestSetupContinuesAfterUnwritableTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores chmod 0555")
	}

	home := t.TempDir()
	env := setupEnv(home)
	want := wantSetupSkill(t)

	claudeSkills := filepath.Join(home, ".claude", "skills")
	must(t, os.MkdirAll(claudeSkills, 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".cursor"), 0o755))
	must(t, os.Chmod(claudeSkills, 0o555))
	t.Cleanup(func() { _ = os.Chmod(claudeSkills, 0o755) })

	out, code := v2(t, home, env, "setup")
	if code == 0 {
		t.Fatalf("expected non-zero exit when Claude skills dir is unwritable, got:\n%s", out)
	}
	if !strings.Contains(out, "Claude Code:") {
		t.Fatalf("expected Claude error in output, got:\n%s", out)
	}
	if got := read(t, filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("Codex should still have been installed")
	}
	if got := read(t, filepath.Join(home, ".cursor", "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("Cursor should still have been installed")
	}
}

func TestSetupRespectsClaudeConfigDirAndCodexHome(t *testing.T) {
	home := t.TempDir()
	claudeCfg := filepath.Join(home, "custom-claude")
	codexCfg := filepath.Join(home, "custom-codex")
	must(t, os.MkdirAll(claudeCfg, 0o755))
	must(t, os.MkdirAll(codexCfg, 0o755))

	env := setupEnv(home, "CLAUDE_CONFIG_DIR="+claudeCfg, "CODEX_HOME="+codexCfg)
	want := wantSetupSkill(t)

	out := mustRun(t, home, env, "setup")
	if !strings.Contains(out, "Claude Code: installed") || !strings.Contains(out, "Codex: installed") {
		t.Fatalf("expected custom config installs, got:\n%s", out)
	}
	if got := read(t, filepath.Join(claudeCfg, "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("custom CLAUDE_CONFIG_DIR skill mismatch")
	}
	if got := read(t, filepath.Join(codexCfg, "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("custom CODEX_HOME skill mismatch")
	}
	if exists(filepath.Join(home, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("did not expect fallback .agents skill when custom config dirs matched")
	}
}

func TestSetupInstallsAndUpdatesClaudePlugin(t *testing.T) {
	home := t.TempDir()
	fakeBin := filepath.Join(t.TempDir(), "bin")
	logPath := filepath.Join(t.TempDir(), "claude.log")
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	writeFakeClaude(t, fakeBin)

	claudeRoot := filepath.Join(home, ".claude")
	put(t, home, ".claude/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	envFor := func(mode string) []string {
		return setupEnv(home, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE="+mode)
	}

	// 1. Fresh install removes stale managed SKILL.md and omits /plugin install tip.
	out := mustRun(t, home, envFor("install"), "setup")
	if !strings.Contains(out, "Claude Code: installed plugin (v2@agentnativeinc), removed old skill") {
		t.Fatalf("install plugin: got:\n%s", out)
	}
	if strings.Contains(out, "/plugin install v2") {
		t.Fatalf("did not expect manual plugin tip after direct install:\n%s", out)
	}
	if exists(filepath.Join(claudeRoot, "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected stale standalone skill to be removed after plugin install")
	}
	if got := read(t, logPath); got != "|plugin install v2 --marketplace agentnativeinc/v2 --scope user\n" {
		t.Fatalf("unexpected claude calls on install:\n%s", got)
	}

	// 2. Active plugin runs marketplace update before plugin update.
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	out = mustRun(t, home, envFor("bump"), "setup")
	if !strings.Contains(out, "Claude Code: updated plugin (v2@agentnativeinc)") {
		t.Fatalf("update plugin: got:\n%s", out)
	}
	wantUpdateCalls := "|plugin marketplace update agentnativeinc\n" +
		"|plugin update v2@agentnativeinc --scope user\n"
	if got := read(t, logPath); got != wantUpdateCalls {
		t.Fatalf("unexpected claude calls on update:\n%s", got)
	}

	// 3. Up-to-date plugin reports already installed.
	out = mustRun(t, home, envFor("noop"), "setup")
	if !strings.Contains(out, "Claude Code: v2 plugin already installed") {
		t.Fatalf("noop plugin: got:\n%s", out)
	}

	// 4. Disabled plugin is never re-enabled via claude CLI and gets no standalone SKILL.md.
	put(t, home, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":false}}`)
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	out = mustRun(t, home, envFor("install"), "setup")
	if !strings.Contains(out, "Claude Code: v2 plugin is disabled") {
		t.Fatalf("disabled plugin: got:\n%s", out)
	}
	if got := read(t, logPath); got != "" {
		t.Fatalf("disabled plugin should not invoke claude CLI, got:\n%s", got)
	}
	if exists(filepath.Join(claudeRoot, "skills", "v2", "SKILL.md")) {
		t.Fatalf("disabled plugin should not create standalone skill")
	}

	// 5. Fallback ~/.local/bin/claude detection works when claude is not on PATH.
	localHome := t.TempDir()
	localLog := filepath.Join(t.TempDir(), "local-claude.log")
	put(t, filepath.Dir(localLog), filepath.Base(localLog), "")
	writeFakeClaude(t, filepath.Join(localHome, ".local", "bin"))
	must(t, os.MkdirAll(filepath.Join(localHome, ".claude"), 0o755))
	localOut := mustRun(t, localHome, setupEnv(localHome, "FAKE_CLAUDE_LOG="+localLog, "FAKE_CLAUDE_MODE=install"), "setup")
	if !strings.Contains(localOut, "Claude Code: installed plugin (v2@agentnativeinc)") {
		t.Fatalf("~/.local/bin/claude fallback failed:\n%s", localOut)
	}

	// 6. User-owned SKILL.md and symlinks never trigger claude CLI and are preserved.
	ownedHome := t.TempDir()
	put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
	put(t, ownedHome, ".claude/skills/v2/SKILL.md", "MY OWN SKILL\n")
	ownedOut := mustRun(t, ownedHome, setupEnv(ownedHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE=install"), "setup")
	if !strings.Contains(ownedOut, "Claude Code: skipped") || read(t, filepath.Join(ownedHome, ".claude", "skills", "v2", "SKILL.md")) != "MY OWN SKILL\n" {
		t.Fatalf("user-owned SKILL.md not preserved:\n%s", ownedOut)
	}
	if got := read(t, logPath); got != "" {
		t.Fatalf("user-owned SKILL.md should not invoke claude CLI, got:\n%s", got)
	}

	symHome := t.TempDir()
	put(t, symHome, "dot/v2.md", "src\n")
	must(t, os.MkdirAll(filepath.Join(symHome, ".claude", "skills", "v2"), 0o755))
	must(t, os.Symlink(filepath.Join(symHome, "dot", "v2.md"), filepath.Join(symHome, ".claude", "skills", "v2", "SKILL.md")))
	symOut := mustRun(t, symHome, setupEnv(symHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE=install"), "setup")
	if !strings.Contains(symOut, "Claude Code: skipped") || read(t, filepath.Join(symHome, "dot", "v2.md")) != "src\n" {
		t.Fatalf("symlink SKILL.md not preserved:\n%s", symOut)
	}
	if got := read(t, logPath); got != "" {
		t.Fatalf("symlink SKILL.md should not invoke claude CLI, got:\n%s", got)
	}

	// 7. Offline / failing claude falls back cleanly to standalone SKILL.md + manual tip.
	offlineHome := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(offlineHome, ".claude"), 0o755))
	offlineOut := mustRun(t, offlineHome, setupEnv(offlineHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE=fail"), "setup")
	if !strings.Contains(offlineOut, "Claude Code: installed") || !strings.Contains(offlineOut, "/plugin install v2 --marketplace agentnativeinc/v2") {
		t.Fatalf("offline fallback missing expected output:\n%s", offlineOut)
	}
	if got := read(t, filepath.Join(offlineHome, ".claude", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
		t.Fatalf("offline fallback SKILL.md mismatch")
	}
}

func TestSetupInstallsAndUpdatesCodexAndAntigravityPlugins(t *testing.T) {
	home := t.TempDir()
	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)

	codexRoot := filepath.Join(home, ".codex")
	geminiConfigRoot := filepath.Join(home, ".gemini", "config")
	must(t, os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o755))
	put(t, home, ".codex/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	put(t, home, ".gemini/config/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")

	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	envFor := func(codexMode, agyMode string) []string {
		return setupEnv(
			home,
			"PATH="+pathWithFake,
			"FAKE_CODEX_LOG="+codexLog,
			"FAKE_CODEX_MODE="+codexMode,
			"FAKE_AGY_LOG="+agyLog,
			"FAKE_AGY_MODE="+agyMode,
		)
	}

	// 1. Fresh install installs plugins directly and removes stale managed SKILL.md files.
	out := mustRun(t, home, envFor("install", "install"), "setup")
	if !strings.Contains(out, "Codex: installed plugin (v2@agentnativeinc), removed old skill") {
		t.Fatalf("codex install plugin: got:\n%s", out)
	}
	if !strings.Contains(out, "Antigravity: installed plugin (v2), removed old skill") {
		t.Fatalf("antigravity install plugin: got:\n%s", out)
	}
	if exists(filepath.Join(codexRoot, "skills", "v2", "SKILL.md")) || exists(filepath.Join(geminiConfigRoot, "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected stale standalone skills to be removed after plugin installs")
	}
	wantCodexInstall := "|plugin marketplace add agentnativeinc/v2\n" +
		"|plugin add v2@agentnativeinc\n"
	if got := read(t, codexLog); got != wantCodexInstall {
		t.Fatalf("unexpected codex install calls:\n%s", got)
	}
	if got := read(t, agyLog); got != home+"|plugin install https://github.com/agentnativeinc/v2\n" {
		t.Fatalf("unexpected agy install calls:\n%s", got)
	}

	// 2. Active update reports updated plugin when cached plugin files change.
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	out = mustRun(t, home, envFor("bump", "bump"), "setup")
	if !strings.Contains(out, "Codex: updated plugin (v2@agentnativeinc)") ||
		!strings.Contains(out, "Antigravity: updated plugin (v2)") {
		t.Fatalf("expected updated plugins: got:\n%s", out)
	}
	wantCodexUpdate := "|plugin marketplace upgrade agentnativeinc\n" +
		"|plugin add v2@agentnativeinc\n"
	if got := read(t, codexLog); got != wantCodexUpdate {
		t.Fatalf("unexpected codex update calls:\n%s", got)
	}
	if got := read(t, agyLog); got != home+"|plugin install https://github.com/agentnativeinc/v2\n" {
		t.Fatalf("unexpected agy update calls:\n%s", got)
	}

	// 3. Up-to-date plugins report already installed on setup and stay quiet on --refresh.
	out = mustRun(t, home, envFor("noop", "noop"), "setup")
	if !strings.Contains(out, "Codex: v2 plugin already installed") ||
		!strings.Contains(out, "Antigravity: v2 plugin already installed") {
		t.Fatalf("noop plugins: got:\n%s", out)
	}
	refreshOut := mustRun(t, home, envFor("noop", "noop"), "setup", "--refresh")
	if strings.Contains(refreshOut, "Codex:") || strings.Contains(refreshOut, "Antigravity:") {
		t.Fatalf("noop refresh should stay quiet:\n%s", refreshOut)
	}

	// 4. Disabled plugins never invoke codex/agy CLIs and get no standalone SKILL.md.
	put(t, home, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n")
	put(t, home, ".gemini/config/config.json", `{"plugins":{"v2":{"enabled":false}}}`)
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	out = mustRun(t, home, envFor("install", "install"), "setup")
	if !strings.Contains(out, "Codex: v2 plugin is disabled") ||
		!strings.Contains(out, "Antigravity: v2 plugin is disabled") {
		t.Fatalf("disabled plugins: got:\n%s", out)
	}
	if read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("disabled plugins should not invoke CLIs: codex=%q agy=%q", read(t, codexLog), read(t, agyLog))
	}
	if exists(filepath.Join(codexRoot, "skills", "v2", "SKILL.md")) || exists(filepath.Join(geminiConfigRoot, "skills", "v2", "SKILL.md")) {
		t.Fatalf("disabled plugins should not create standalone skills")
	}
}

func TestSetupCodexAndAntigravityEdgeCases(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	// Fallback ~/.local/bin/codex and ~/.local/bin/agy detection works when absent from PATH.
	localHome := t.TempDir()
	localCodexLog := filepath.Join(t.TempDir(), "local-codex.log")
	localAgyLog := filepath.Join(t.TempDir(), "local-agy.log")
	put(t, filepath.Dir(localCodexLog), filepath.Base(localCodexLog), "")
	put(t, filepath.Dir(localAgyLog), filepath.Base(localAgyLog), "")
	writeFakeCodex(t, filepath.Join(localHome, ".local", "bin"))
	writeFakeAgy(t, filepath.Join(localHome, ".local", "bin"))
	must(t, os.MkdirAll(filepath.Join(localHome, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(localHome, ".gemini", "antigravity"), 0o755))
	localOut := mustRun(t, localHome, setupEnv(
		localHome,
		"FAKE_CODEX_LOG="+localCodexLog,
		"FAKE_CODEX_MODE=install",
		"FAKE_AGY_LOG="+localAgyLog,
		"FAKE_AGY_MODE=install",
	), "setup")
	if !strings.Contains(localOut, "Codex: installed plugin (v2@agentnativeinc)") ||
		!strings.Contains(localOut, "Antigravity: installed plugin (v2)") {
		t.Fatalf("~/.local/bin fallback failed:\n%s", localOut)
	}

	// 6. User-owned SKILL.md and symlinks never trigger CLIs and are preserved.
	ownedHome := t.TempDir()
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	put(t, ownedHome, ".codex/skills/v2/SKILL.md", "MY CODEX SKILL\n")
	put(t, ownedHome, ".gemini/config/skills/v2/SKILL.md", "MY AGY SKILL\n")
	ownedOut := mustRun(t, ownedHome, setupEnv(
		ownedHome,
		"PATH="+pathWithFake,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_CODEX_MODE=install",
		"FAKE_AGY_LOG="+agyLog,
		"FAKE_AGY_MODE=install",
	), "setup")
	if !strings.Contains(ownedOut, "Codex: skipped") || !strings.Contains(ownedOut, "Antigravity: skipped") {
		t.Fatalf("user-owned SKILL.md not skipped:\n%s", ownedOut)
	}
	if read(t, filepath.Join(ownedHome, ".codex", "skills", "v2", "SKILL.md")) != "MY CODEX SKILL\n" ||
		read(t, filepath.Join(ownedHome, ".gemini", "config", "skills", "v2", "SKILL.md")) != "MY AGY SKILL\n" {
		t.Fatalf("user-owned SKILL.md modified")
	}
	if read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("user-owned SKILL.md should not invoke CLIs: codex=%q agy=%q", read(t, codexLog), read(t, agyLog))
	}

	symHome := t.TempDir()
	put(t, symHome, "dot/v2.md", "src\n")
	must(t, os.MkdirAll(filepath.Join(symHome, ".codex", "skills", "v2"), 0o755))
	must(t, os.MkdirAll(filepath.Join(symHome, ".gemini", "config", "skills", "v2"), 0o755))
	must(t, os.Symlink(filepath.Join(symHome, "dot", "v2.md"), filepath.Join(symHome, ".codex", "skills", "v2", "SKILL.md")))
	must(t, os.Symlink(filepath.Join(symHome, "dot", "v2.md"), filepath.Join(symHome, ".gemini", "config", "skills", "v2", "SKILL.md")))
	symOut := mustRun(t, symHome, setupEnv(
		symHome,
		"PATH="+pathWithFake,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_CODEX_MODE=install",
		"FAKE_AGY_LOG="+agyLog,
		"FAKE_AGY_MODE=install",
	), "setup")
	if !strings.Contains(symOut, "Codex: skipped") || !strings.Contains(symOut, "Antigravity: skipped") ||
		read(t, filepath.Join(symHome, "dot", "v2.md")) != "src\n" {
		t.Fatalf("symlink SKILL.md not preserved:\n%s", symOut)
	}
	if read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("symlink SKILL.md should not invoke CLIs: codex=%q agy=%q", read(t, codexLog), read(t, agyLog))
	}

	// 7. Offline / failing CLIs fall back cleanly to standalone SKILL.md.
	offlineHome := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(offlineHome, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(offlineHome, ".gemini", "config"), 0o755))
	offlineOut := mustRun(t, offlineHome, setupEnv(
		offlineHome,
		"PATH="+pathWithFake,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_CODEX_MODE=fail",
		"FAKE_AGY_LOG="+agyLog,
		"FAKE_AGY_MODE=fail",
	), "setup")
	if !strings.Contains(offlineOut, "Codex: installed") || !strings.Contains(offlineOut, "Antigravity: installed") {
		t.Fatalf("offline fallback missing expected output:\n%s", offlineOut)
	}
	want := wantSetupSkill(t)
	if read(t, filepath.Join(offlineHome, ".codex", "skills", "v2", "SKILL.md")) != want ||
		read(t, filepath.Join(offlineHome, ".gemini", "config", "skills", "v2", "SKILL.md")) != want {
		t.Fatalf("offline fallback SKILL.md mismatch")
	}

	// Custom CLAUDE_CONFIG_DIR and CODEX_HOME are forwarded to child CLIs when set.
	customHome := t.TempDir()
	customClaude := filepath.Join(customHome, "my-claude")
	customCodex := filepath.Join(customHome, "my-codex")
	must(t, os.MkdirAll(customClaude, 0o755))
	must(t, os.MkdirAll(customCodex, 0o755))
	claudeLog := filepath.Join(t.TempDir(), "custom-claude.log")
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	writeFakeClaude(t, fakeBin)
	customOut := mustRun(t, customHome, setupEnv(
		customHome,
		"PATH="+pathWithFake,
		"CLAUDE_CONFIG_DIR="+customClaude,
		"CODEX_HOME="+customCodex,
		"FAKE_CLAUDE_LOG="+claudeLog,
		"FAKE_CLAUDE_MODE=install",
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_CODEX_MODE=install",
	), "setup")
	if !strings.Contains(customOut, "Claude Code: installed plugin") || !strings.Contains(customOut, "Codex: installed plugin") {
		t.Fatalf("custom env plugin install failed:\n%s", customOut)
	}
	if !strings.HasPrefix(read(t, claudeLog), customClaude+"|") || !strings.HasPrefix(read(t, codexLog), customCodex+"|") {
		t.Fatalf("expected custom config dirs forwarded: claude=%q codex=%q", read(t, claudeLog), read(t, codexLog))
	}
}

func TestSetupRespectsClaudeDisabledStates(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	logPath := filepath.Join(t.TempDir(), "claude.log")
	writeFakeClaude(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	cases := []struct {
		name      string
		installed string
		settings  string
		withSkill bool
	}{
		{
			name:      "omitted_enabled_entry",
			installed: `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"1111"}]}}`,
			settings:  `{}`,
			withSkill: true,
		},
		{
			name:      "non_bool_sibling_entry",
			installed: `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"1111"}]}}`,
			settings:  `{"enabledPlugins":{"other@foo":["bad"],"v2@agentnativeinc":false}}`,
		},
		{
			name:     "dotfiles_disabled_without_install",
			settings: `{"enabledPlugins":{"v2@agentnativeinc":false}}`,
		},
	}

	for _, tc := range cases {
		home := t.TempDir()
		put(t, filepath.Dir(logPath), filepath.Base(logPath), "")
		if tc.installed != "" {
			put(t, home, ".claude/plugins/installed_plugins.json", tc.installed)
		}
		put(t, home, ".claude/settings.json", tc.settings)
		if tc.withSkill {
			put(t, home, ".claude/skills/v2/SKILL.md", "keep\n"+testSetupMarker+"\n")
		}

		out := mustRun(t, home, setupEnv(home, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+logPath, "FAKE_CLAUDE_MODE=install"), "setup")
		if !strings.Contains(out, "Claude Code: v2 plugin is disabled") {
			t.Fatalf("%s: expected disabled notice, got:\n%s", tc.name, out)
		}
		if read(t, logPath) != "" {
			t.Fatalf("%s: disabled plugin must not invoke claude CLI, got:\n%s", tc.name, read(t, logPath))
		}
		if read(t, filepath.Join(home, ".claude", "settings.json")) != tc.settings {
			t.Fatalf("%s: settings.json modified", tc.name)
		}
		if tc.withSkill && !exists(filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")) {
			t.Fatalf("%s: existing SKILL.md should not be removed when disabled", tc.name)
		}
		if !tc.withSkill && exists(filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")) {
			t.Fatalf("%s: disabled plugin must not create standalone skill", tc.name)
		}
	}
}

func TestSetupRespectsCodexDisabledTomlAndBracketPaths(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	writeFakeCodex(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	disabledCases := []struct {
		name      string
		subHome   string
		config    string
		withCache bool
	}{
		{
			name:      "dotted_under_plugins",
			config:    "[plugins]\n\"v2@agentnativeinc\".enabled = false\n",
			withCache: true,
		},
		{
			name:      "toplevel_dotted",
			config:    "plugins.\"v2@agentnativeinc\".enabled = false\n",
			withCache: true,
		},
		{
			name:      "inline_table",
			config:    "[plugins]\n\"v2@agentnativeinc\" = { enabled = false }\n",
			withCache: true,
		},
		{
			name:      "bracket_path_home",
			subHome:   "work-[1]",
			config:    "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n",
			withCache: true,
		},
		{
			name:   "dotfiles_disabled_without_cache",
			config: "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n",
		},
	}

	for _, tc := range disabledCases {
		base := t.TempDir()
		home := base
		if tc.subHome != "" {
			home = filepath.Join(base, tc.subHome)
		}
		codexRoot := filepath.Join(home, ".codex")
		must(t, os.MkdirAll(codexRoot, 0o755))
		if tc.withCache {
			must(t, os.MkdirAll(filepath.Join(codexRoot, "plugins", "cache", "agentnativeinc", "v2", "0.0.2"), 0o755))
		}
		put(t, codexRoot, "config.toml", tc.config)
		put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")

		out := mustRun(t, home, setupEnv(home, "PATH="+pathWithFake, "CODEX_HOME="+codexRoot, "FAKE_CODEX_LOG="+codexLog, "FAKE_CODEX_MODE=install"), "setup")
		if !strings.Contains(out, "Codex: v2 plugin is disabled") {
			t.Fatalf("%s: expected disabled notice, got:\n%s", tc.name, out)
		}
		if read(t, codexLog) != "" {
			t.Fatalf("%s: disabled plugin must not call codex CLI, got:\n%s", tc.name, read(t, codexLog))
		}
		if exists(filepath.Join(codexRoot, "skills", "v2", "SKILL.md")) || read(t, filepath.Join(codexRoot, "config.toml")) != tc.config {
			t.Fatalf("%s: config/skills unexpectedly changed", tc.name)
		}
	}

	// Omitted enabled line in TOML defaults to active in real Codex -> no duplicate SKILL.md.
	activeHome := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(activeHome, ".codex", "plugins", "cache", "agentnativeinc", "v2", "0.0.2"), 0o755))
	put(t, activeHome, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\n")
	activeOut := mustRun(t, activeHome, setupEnv(activeHome), "setup")
	if !strings.Contains(activeOut, "Codex: v2 plugin already installed") ||
		exists(filepath.Join(activeHome, ".codex", "skills", "v2", "SKILL.md")) {
		t.Fatalf("omitted enabled line should treat cached plugin as active:\n%s", activeOut)
	}
}

func TestSetupIgnoresForeignPluginsAndPreservesLocalAndSymlinks(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	claudeLog := filepath.Join(t.TempDir(), "claude.log")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	writeFakeClaude(t, fakeBin)
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	// 1. Third-party v2@acme + foreign Antigravity plugins/v2 are untouched and never confuse ownership.
	home := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")

	put(t, home, ".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{"v2@acme":[{"scope":"user","version":"1.0.0"}]}}`)
	put(t, home, ".claude/settings.json", `{"enabledPlugins":{"v2@acme":true}}`)
	put(t, home, ".codex/plugins/cache/acme/v2/1.0.0/.codex-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/acme/v2"}`)
	put(t, home, ".codex/config.toml", "[marketplaces.acme]\nsource_type = \"git\"\n[plugins.\"v2@acme\"]\nenabled = true\n")
	put(t, home, ".gemini/config/plugins/v2/.antigravity-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/acme/v2"}`)
	put(t, home, ".gemini/config/plugins/v2/skills/v2/SKILL.md", "ACME PLUGIN\n")

	out := mustRun(t, home, setupEnv(
		home,
		"PATH="+pathWithFake,
		"FAKE_CLAUDE_LOG="+claudeLog,
		"FAKE_CLAUDE_MODE=install",
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_CODEX_MODE=install",
		"FAKE_AGY_LOG="+agyLog,
		"FAKE_AGY_MODE=install",
	), "setup")
	if !strings.Contains(out, "Claude Code: installed plugin (v2@agentnativeinc)") ||
		!strings.Contains(out, "Codex: installed plugin (v2@agentnativeinc)") ||
		!strings.Contains(out, "Antigravity: skipped") {
		t.Fatalf("unexpected foreign plugin handling:\n%s", out)
	}
	if strings.Contains(read(t, claudeLog), "acme") || strings.Contains(read(t, codexLog), "acme") || read(t, agyLog) != "" {
		t.Fatalf("foreign marketplaces/plugins must not be touched: claude=%q codex=%q agy=%q", read(t, claudeLog), read(t, codexLog), read(t, agyLog))
	}
	if read(t, filepath.Join(home, ".gemini", "config", "plugins", "v2", "skills", "v2", "SKILL.md")) != "ACME PLUGIN\n" {
		t.Fatalf("foreign Antigravity plugin was overwritten")
	}

	// 2. Local Codex marketplace preserves source_type = "local" without running marketplace add/upgrade.
	localMpHome := t.TempDir()
	localCheckout := filepath.Join(localMpHome, "local-v2")
	put(t, localCheckout, ".agents/plugins/marketplace.json", `{"name":"agentnativeinc","plugins":[{"name":"v2","source":{"source":"local","path":"./plugin"}}]}`)
	put(t, localCheckout, "plugin/.codex-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	localCfg := "[marketplaces.agentnativeinc]\nsource_type = \"local\"\nsource = \"" + localCheckout + "\"\n"
	put(t, localMpHome, ".codex/config.toml", localCfg)
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	localMpOut := mustRun(t, localMpHome, setupEnv(localMpHome, "PATH="+pathWithFake, "FAKE_CODEX_LOG="+codexLog, "FAKE_CODEX_MODE=install"), "setup")
	if !strings.Contains(localMpOut, "Codex: installed plugin (v2@agentnativeinc)") {
		t.Fatalf("local marketplace plugin install failed:\n%s", localMpOut)
	}
	if got := read(t, codexLog); got != "|plugin add v2@agentnativeinc\n" {
		t.Fatalf("local marketplace should skip marketplace add, got:\n%s", got)
	}
	if !strings.Contains(read(t, filepath.Join(localMpHome, ".codex", "config.toml")), `source_type = "local"`) {
		t.Fatalf("local marketplace source_type was overwritten")
	}

	// 3. Cached Codex plugin whose marketplace was removed re-adds agentnativeinc and updates.
	removedMpHome := t.TempDir()
	put(t, removedMpHome, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\nenabled = true\n")
	put(t, removedMpHome, ".codex/plugins/cache/agentnativeinc/v2/0.0.2/.codex-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	put(t, removedMpHome, ".codex/plugins/cache/agentnativeinc/v2/0.0.2/skills/v2/SKILL.md", "STALE\n")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	removedOut := mustRun(t, removedMpHome, setupEnv(removedMpHome, "PATH="+pathWithFake, "FAKE_CODEX_LOG="+codexLog, "FAKE_CODEX_MODE=bump"), "setup")
	if !strings.Contains(removedOut, "Codex: updated plugin (v2@agentnativeinc)") {
		t.Fatalf("expected removed marketplace recovery update, got:\n%s", removedOut)
	}
	wantRecovery := "|plugin marketplace add agentnativeinc/v2\n|plugin add v2@agentnativeinc\n"
	if got := read(t, codexLog); got != wantRecovery {
		t.Fatalf("unexpected calls on removed marketplace recovery:\n%s", got)
	}

	// 4. Shared symlinked ~/.cursor/skills -> ~/.claude/skills does not write a duplicate Claude SKILL.md.
	sharedHome := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(sharedHome, ".claude", "skills"), 0o755))
	must(t, os.MkdirAll(filepath.Join(sharedHome, ".cursor"), 0o755))
	must(t, os.Symlink(filepath.Join(sharedHome, ".claude", "skills"), filepath.Join(sharedHome, ".cursor", "skills")))
	sharedOut := mustRun(t, sharedHome, setupEnv(sharedHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog, "FAKE_CLAUDE_MODE=install"), "setup")
	if !strings.Contains(sharedOut, "Claude Code: installed plugin") || !strings.Contains(sharedOut, "Cursor: skipped") {
		t.Fatalf("shared symlinked skills dir handling failed:\n%s", sharedOut)
	}
	if exists(filepath.Join(sharedHome, ".claude", "skills", "v2", "SKILL.md")) {
		t.Fatalf("duplicate SKILL.md created through ~/.cursor/skills symlink")
	}

	// 5. Antigravity dotfiles-only disabled state stays disabled without installing SKILL.md.
	agyDisHome := t.TempDir()
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	put(t, agyDisHome, ".gemini/config/config.json", `{"plugins":{"v2":{"enabled":false}}}`)
	agyDisOut := mustRun(t, agyDisHome, setupEnv(agyDisHome, "PATH="+pathWithFake, "FAKE_AGY_LOG="+agyLog, "FAKE_AGY_MODE=install"), "setup")
	if !strings.Contains(agyDisOut, "Antigravity: v2 plugin is disabled") || read(t, agyLog) != "" ||
		exists(filepath.Join(agyDisHome, ".gemini", "config", "skills", "v2", "SKILL.md")) {
		t.Fatalf("antigravity dotfiles disabled check failed:\n%s", agyDisOut)
	}
}

func TestSetupKillsHungAgentCLIAndSkipsAfterTimeout(t *testing.T) {
	timeoutBin := filepath.Join(t.TempDir(), "v2-timeout")
	goBuild(timeoutBin, "-X main.macOSCodexCLI= -X main.agentCLITimeoutOverride=1s")

	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")

	must(t, os.MkdirAll(fakeBin, 0o755))
	claudeHang := "#!/bin/sh\n(sleep 30) &\nsleep 30\n"
	codexHang := "#!/bin/sh\necho called >> \"$FAKE_CODEX_LOG\"\nsleep 30\n"
	agyHang := "#!/bin/sh\necho called >> \"$FAKE_AGY_LOG\"\nsleep 30\n"
	must(t, os.WriteFile(filepath.Join(fakeBin, "claude"), []byte(claudeHang), 0o755))
	must(t, os.WriteFile(filepath.Join(fakeBin, "codex"), []byte(codexHang), 0o755))
	must(t, os.WriteFile(filepath.Join(fakeBin, "agy"), []byte(agyHang), 0o755))

	home := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0o755))

	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	start := time.Now()
	out, code := runBin(t, timeoutBin, home, setupEnv(
		home,
		"PATH="+pathWithFake,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_AGY_LOG="+agyLog,
	), "setup")
	elapsed := time.Since(start)
	if code != 0 {
		t.Fatalf("expected clean fallback exit 0, got %d:\n%s", code, out)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("setup took too long (%s) with 1s CLI timeout + grandchild leak", elapsed)
	}
	if read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("expected subsequent CLIs to skip after timeout: codex=%q agy=%q", read(t, codexLog), read(t, agyLog))
	}
	want := wantSetupSkill(t)
	if read(t, filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")) != want ||
		read(t, filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")) != want ||
		read(t, filepath.Join(home, ".gemini", "config", "skills", "v2", "SKILL.md")) != want {
		t.Fatalf("expected standalone SKILL.md fallback for all three agents:\n%s", out)
	}
}

func TestSetupRecognizesCuratedCodexPlugin(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	writeFakeCodex(t, fakeBin)

	home := t.TempDir()
	put(t, home, ".codex/plugins/cache/openai-curated/v2/0.0.2/.codex-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	put(t, home, ".codex/config.toml", "[marketplaces.openai-curated]\nsource_type = \"git\"\n[plugins.\"v2@openai-curated\"]\nenabled = true\n")

	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	out := mustRun(t, home, setupEnv(home, "PATH="+pathWithFake, "FAKE_CODEX_LOG="+codexLog, "FAKE_CODEX_MODE=install"), "setup")
	if !strings.Contains(out, "Codex: v2 plugin already installed") {
		t.Fatalf("expected curated official plugin to be recognized, got:\n%s", out)
	}
	if read(t, codexLog) != "" || exists(filepath.Join(home, ".codex", "skills", "v2", "SKILL.md")) {
		t.Fatalf("did not expect duplicate install or marketplace upgrade for openai-curated, log=%q", read(t, codexLog))
	}
}

func TestSetupSymlinkedSkillsAllowsPluginsAndKeepsSharedFallback(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	claudeLog := filepath.Join(t.TempDir(), "claude.log")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	writeFakeClaude(t, fakeBin)
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	// Case A: Empty symlinked skills/ dir still lets CLI plugins install cleanly.
	homeA := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	must(t, os.MkdirAll(filepath.Join(homeA, "dotfiles", "skills", "other"), 0o755))
	for _, agentRel := range []string{".claude", ".codex", ".gemini/config"} {
		must(t, os.MkdirAll(filepath.Join(homeA, agentRel), 0o755))
		must(t, os.Symlink(filepath.Join(homeA, "dotfiles", "skills"), filepath.Join(homeA, agentRel, "skills")))
	}
	envA := setupEnv(
		homeA,
		"PATH="+pathWithFake,
		"FAKE_CLAUDE_LOG="+claudeLog,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_AGY_LOG="+agyLog,
	)
	outA := mustRun(t, homeA, envA, "setup", "--refresh")
	if !strings.Contains(outA, "Claude Code: installed plugin") ||
		!strings.Contains(outA, "Codex: installed plugin") ||
		!strings.Contains(outA, "Antigravity: installed plugin") {
		t.Fatalf("symlinked skills/ should not block plugin installs:\n%s", outA)
	}

	// User-owned v2/SKILL.md inside a symlinked skills/ dir still blocks CLI overwrite.
	homeOwned := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, homeOwned, "dotfiles/skills/v2/SKILL.md", "MY DOTFILES SKILL\n")
	must(t, os.MkdirAll(filepath.Join(homeOwned, ".claude"), 0o755))
	must(t, os.Symlink(filepath.Join(homeOwned, "dotfiles", "skills"), filepath.Join(homeOwned, ".claude", "skills")))
	outOwned := mustRun(t, homeOwned, setupEnv(homeOwned, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog), "setup")
	if !strings.Contains(outOwned, "Claude Code: skipped") || read(t, claudeLog) != "" {
		t.Fatalf("user-owned SKILL.md inside symlinked skills/ should skip without CLI calls:\n%s", outOwned)
	}

	// Case B: Shared ~/.agents/skills symlinked into concrete agents installs Claude plugin and preserves ~/.agents/skills/v2/SKILL.md.
	homeB := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	mustRun(t, homeB, setupEnv(homeB), "setup")
	must(t, os.MkdirAll(filepath.Join(homeB, ".claude"), 0o755))
	must(t, os.MkdirAll(filepath.Join(homeB, ".cursor"), 0o755))
	must(t, os.Symlink(filepath.Join(homeB, ".agents", "skills"), filepath.Join(homeB, ".claude", "skills")))
	must(t, os.Symlink(filepath.Join(homeB, ".agents", "skills"), filepath.Join(homeB, ".cursor", "skills")))

	outB := mustRun(t, homeB, setupEnv(homeB, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog), "setup", "--refresh")
	if !strings.Contains(outB, "Claude Code: installed plugin") || strings.Contains(outB, "removed extra copy") {
		t.Fatalf("expected Claude plugin install without deleting shared .agents skill:\n%s", outB)
	}
	if !exists(filepath.Join(homeB, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("shared ~/.agents/skills/v2/SKILL.md was deleted")
	}
}

func TestSetupFailsClosedOnUnparsableConfigsAndBadCodexSibling(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	claudeLog := filepath.Join(t.TempDir(), "claude.log")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	writeFakeClaude(t, fakeBin)
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()

	// 1. Codex per-entry TOML decode preserves v2 disabled flag despite non-table sibling entry.
	sibHome := t.TempDir()
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, sibHome, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n\n[plugins]\n\"other@foo\" = [\"bad\"]\n")
	sibOut := mustRun(t, sibHome, setupEnv(sibHome, "PATH="+pathWithFake, "FAKE_CODEX_LOG="+codexLog), "setup")
	if !strings.Contains(sibOut, "Codex: v2 plugin is disabled") || read(t, codexLog) != "" ||
		exists(filepath.Join(sibHome, ".codex", "skills", "v2", "SKILL.md")) {
		t.Fatalf("codex sibling non-table entry bypassed disabled flag:\n%s\nlog=%q", sibOut, read(t, codexLog))
	}

	// 2. Malformed configs for Claude, Codex, and Antigravity fail closed without invoking CLIs or touching SKILL.md.
	badHome := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	put(t, badHome, ".claude/settings.json", "{\n// comment\n\"enabledPlugins\":{\"v2@agentnativeinc\":false},\n}\n")
	put(t, badHome, ".codex/config.toml", "[plugins.\"v2@agentnativeinc\"]\nenabled = false\n[broken\n")
	put(t, badHome, ".gemini/config/config.json", "{\n\"plugins\":{\"v2\":{\"enabled\":false}},\n}\n")
	put(t, badHome, ".gemini/config/plugins/v2/.antigravity-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	managedSkill := "keep\n" + testSetupMarker + "\n"
	put(t, badHome, ".gemini/config/skills/v2/SKILL.md", managedSkill)

	envBad := setupEnv(
		badHome,
		"PATH="+pathWithFake,
		"FAKE_CLAUDE_LOG="+claudeLog,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_AGY_LOG="+agyLog,
	)
	if quietOut := mustRun(t, badHome, envBad, "setup", "--refresh"); quietOut != "" {
		t.Fatalf("expected quiet fail-closed --refresh on invalid configs, got:\n%s", quietOut)
	}
	outBad := mustRun(t, badHome, envBad, "setup")
	if !strings.Contains(outBad, "Claude Code: skipped") ||
		!strings.Contains(outBad, "Codex: skipped") ||
		!strings.Contains(outBad, "Antigravity: skipped") {
		t.Fatalf("expected all three agents to fail closed:\n%s", outBad)
	}
	if read(t, claudeLog) != "" || read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("invalid configs must not invoke CLIs: claude=%q codex=%q agy=%q", read(t, claudeLog), read(t, codexLog), read(t, agyLog))
	}
	if exists(filepath.Join(badHome, ".claude", "skills", "v2", "SKILL.md")) ||
		exists(filepath.Join(badHome, ".codex", "skills", "v2", "SKILL.md")) ||
		read(t, filepath.Join(badHome, ".gemini", "config", "skills", "v2", "SKILL.md")) != managedSkill {
		t.Fatalf("invalid configs modified SKILL.md files")
	}
}

func TestSetupClaudeUnloadablePluginAndNonBoolSettings(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	claudeLog := filepath.Join(t.TempDir(), "claude.log")
	writeFakeClaude(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	want := wantSetupSkill(t)

	// 1. Migrated/unloadable Claude install (missing installPath & known_marketplaces.json) preserves/updates SKILL.md offline.
	offHome := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, offHome, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":true}}`)
	put(t, offHome, ".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"45b541","installPath":"/nonexistent/v2"}]}}`)
	put(t, offHome, ".claude/skills/v2/SKILL.md", "stale\n"+testSetupMarker+"\n")
	offOut := mustRun(t, offHome, setupEnv(offHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog, "FAKE_CLAUDE_MODE=fail"), "setup")
	if !strings.Contains(offOut, "Claude Code: updated") {
		t.Fatalf("unloadable offline Claude install should refresh SKILL.md, got:\n%s", offOut)
	}
	if got := read(t, filepath.Join(offHome, ".claude", "skills", "v2", "SKILL.md")); got != want {
		t.Fatalf("unloadable offline Claude SKILL.md mismatch")
	}

	// Existing installPath without known_marketplaces.json is also unloadable offline.
	noMpHome := t.TempDir()
	noMpCache := filepath.Join(noMpHome, ".claude", "plugins", "cache", "agentnativeinc", "v2", "1111")
	put(t, noMpCache, ".claude-plugin/plugin.json", `{"name":"v2","repository":"https://github.com/agentnativeinc/v2"}`)
	put(t, noMpHome, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":true}}`)
	put(t, noMpHome, ".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"1111","installPath":"`+noMpCache+`"}]}}`)
	put(t, noMpHome, ".claude/skills/v2/SKILL.md", want)
	noMpOut := mustRun(t, noMpHome, setupEnv(noMpHome), "setup")
	if !strings.Contains(noMpOut, "Claude Code: up to date") || !exists(filepath.Join(noMpHome, ".claude", "skills", "v2", "SKILL.md")) {
		t.Fatalf("missing known_marketplaces.json should keep SKILL.md intact:\n%s", noMpOut)
	}

	// 2. When online, unloadable Claude install repairs via claude plugin install before removing SKILL.md.
	repHome := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, repHome, ".claude/settings.json", `{"enabledPlugins":{"v2@agentnativeinc":true}}`)
	put(t, repHome, ".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{"v2@agentnativeinc":[{"scope":"user","version":"45b541","installPath":"/nonexistent/v2"}]}}`)
	put(t, repHome, ".claude/skills/v2/SKILL.md", want)
	repOut := mustRun(t, repHome, setupEnv(repHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog, "FAKE_CLAUDE_MODE=install"), "setup")
	if !strings.Contains(repOut, "Claude Code: installed plugin (v2@agentnativeinc), removed old skill") {
		t.Fatalf("expected Claude install repair, got:\n%s", repOut)
	}
	if got := read(t, claudeLog); got != "|plugin install v2 --marketplace agentnativeinc/v2 --scope user\n" {
		t.Fatalf("expected plugin install repair call, got:\n%s", got)
	}
	if exists(filepath.Join(repHome, ".claude", "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected repaired plugin setup to remove old SKILL.md")
	}

	// 3. Non-boolean v2 entry in enabledPlugins fails closed without calling claude CLI or modifying settings.
	for _, rawVal := range []string{`{"enabled":false}`, `"false"`} {
		badHome := t.TempDir()
		cfg := `{"enabledPlugins":{"v2@agentnativeinc":` + rawVal + `}}`
		put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
		put(t, badHome, ".claude/settings.json", cfg)
		put(t, badHome, ".claude/skills/v2/SKILL.md", "keep\n"+testSetupMarker+"\n")
		badOut := mustRun(t, badHome, setupEnv(badHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog, "FAKE_CLAUDE_MODE=install"), "setup")
		if !strings.Contains(badOut, "Claude Code: skipped") || read(t, claudeLog) != "" ||
			read(t, filepath.Join(badHome, ".claude", "settings.json")) != cfg ||
			!exists(filepath.Join(badHome, ".claude", "skills", "v2", "SKILL.md")) {
			t.Fatalf("non-bool enabledPlugins %s did not fail closed:\n%s\nlog=%q", rawVal, badOut, read(t, claudeLog))
		}
	}
}

func TestSetupSharedAgentsSkillsAndNestedSymlinks(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	claudeLog := filepath.Join(t.TempDir(), "claude.log")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	agyLog := filepath.Join(t.TempDir(), "agy.log")
	writeFakeClaude(t, fakeBin)
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	want := wantSetupSkill(t)

	// 1. Fresh install with ~/.claude/skills, ~/.cursor/skills, ~/.config/opencode/skills -> ~/.agents/skills.
	homeA := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	must(t, os.MkdirAll(filepath.Join(homeA, ".agents", "skills"), 0o755))
	for _, rel := range []string{".claude", ".cursor", ".config/opencode"} {
		must(t, os.MkdirAll(filepath.Join(homeA, rel), 0o755))
		must(t, os.Symlink(filepath.Join(homeA, ".agents", "skills"), filepath.Join(homeA, rel, "skills")))
	}
	outA := mustRun(t, homeA, setupEnv(homeA, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog), "setup", "--refresh")
	if !strings.Contains(outA, "Claude Code: installed plugin (v2@agentnativeinc)") ||
		!strings.Contains(outA, "Agents: installed") ||
		strings.Contains(outA, "Cursor: skipped") ||
		strings.Contains(outA, "OpenCode: skipped") {
		t.Fatalf("shared ~/.agents/skills fresh --refresh failed:\n%s", outA)
	}
	for _, p := range []string{
		filepath.Join(homeA, ".agents", "skills", "v2", "SKILL.md"),
		filepath.Join(homeA, ".cursor", "skills", "v2", "SKILL.md"),
		filepath.Join(homeA, ".config", "opencode", "skills", "v2", "SKILL.md"),
	} {
		if read(t, p) != want {
			t.Fatalf("%s mismatch after shared ~/.agents install", p)
		}
	}

	// 2. Plugin-only agents linking ~/.agents/skills clean up pre-existing ~/.agents/skills/v2/SKILL.md.
	homeB := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	mustRun(t, homeB, setupEnv(homeB), "setup")
	for _, rel := range []string{".claude", ".codex", ".gemini/config"} {
		must(t, os.MkdirAll(filepath.Join(homeB, rel), 0o755))
		must(t, os.Symlink(filepath.Join(homeB, ".agents", "skills"), filepath.Join(homeB, rel, "skills")))
	}
	outB := mustRun(t, homeB, setupEnv(
		homeB,
		"PATH="+pathWithFake,
		"FAKE_CLAUDE_LOG="+claudeLog,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_AGY_LOG="+agyLog,
	), "setup")
	if !strings.Contains(outB, "Claude Code: installed plugin") ||
		!strings.Contains(outB, "Codex: installed plugin") ||
		!strings.Contains(outB, "Antigravity: installed plugin") ||
		!strings.Contains(outB, "Agents: removed extra copy") {
		t.Fatalf("expected all 3 plugins + .agents cleanup, got:\n%s", outB)
	}
	if exists(filepath.Join(homeB, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("expected duplicate ~/.agents/skills/v2/SKILL.md to be removed")
	}

	// 3. Offline Claude linking ~/.claude/skills -> ~/.agents/skills falls back to .agents, then cleans up when online.
	homeC := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(homeC, ".agents", "skills"), 0o755))
	must(t, os.MkdirAll(filepath.Join(homeC, ".claude"), 0o755))
	must(t, os.Symlink(filepath.Join(homeC, ".agents", "skills"), filepath.Join(homeC, ".claude", "skills")))
	outC := mustRun(t, homeC, setupEnv(homeC), "setup")
	if !strings.Contains(outC, "Agents: installed") || !strings.Contains(outC, "/plugin install v2 --marketplace agentnativeinc/v2") {
		t.Fatalf("offline shared .claude fallback missing install/tip:\n%s", outC)
	}
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	outC2 := mustRun(t, homeC, setupEnv(homeC, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog), "setup")
	if !strings.Contains(outC2, "Claude Code: installed plugin") || !strings.Contains(outC2, "Agents: removed extra copy") ||
		exists(filepath.Join(homeC, ".agents", "skills", "v2", "SKILL.md")) {
		t.Fatalf("online shared .claude transition failed:\n%s", outC2)
	}

	// 4. Dangling skills/v2 symlink & live skills/v2/SKILL.md symlink inside symlinked skills/ both block CLI installs.
	danglingHome := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")
	put(t, filepath.Dir(agyLog), filepath.Base(agyLog), "")
	must(t, os.MkdirAll(filepath.Join(danglingHome, "dotfiles", "skills"), 0o755))
	must(t, os.Symlink(filepath.Join(danglingHome, "missing-vol", "v2"), filepath.Join(danglingHome, "dotfiles", "skills", "v2")))
	for _, rel := range []string{".claude", ".codex", ".gemini/config"} {
		must(t, os.MkdirAll(filepath.Join(danglingHome, rel), 0o755))
		must(t, os.Symlink(filepath.Join(danglingHome, "dotfiles", "skills"), filepath.Join(danglingHome, rel, "skills")))
	}
	outD := mustRun(t, danglingHome, setupEnv(
		danglingHome,
		"PATH="+pathWithFake,
		"FAKE_CLAUDE_LOG="+claudeLog,
		"FAKE_CODEX_LOG="+codexLog,
		"FAKE_AGY_LOG="+agyLog,
	), "setup")
	if !strings.Contains(outD, "Claude Code: skipped") ||
		!strings.Contains(outD, "Codex: skipped") ||
		!strings.Contains(outD, "Antigravity: skipped") ||
		read(t, claudeLog) != "" || read(t, codexLog) != "" || read(t, agyLog) != "" {
		t.Fatalf("dangling nested symlink inside skills/ did not block CLIs:\n%s", outD)
	}

	liveHome := t.TempDir()
	put(t, filepath.Dir(claudeLog), filepath.Base(claudeLog), "")
	put(t, liveHome, "ext/v2.md", "external\n"+testSetupMarker+"\n")
	must(t, os.MkdirAll(filepath.Join(liveHome, "dotfiles", "skills", "v2"), 0o755))
	must(t, os.Symlink(filepath.Join(liveHome, "ext", "v2.md"), filepath.Join(liveHome, "dotfiles", "skills", "v2", "SKILL.md")))
	must(t, os.MkdirAll(filepath.Join(liveHome, ".claude"), 0o755))
	must(t, os.Symlink(filepath.Join(liveHome, "dotfiles", "skills"), filepath.Join(liveHome, ".claude", "skills")))
	outL := mustRun(t, liveHome, setupEnv(liveHome, "PATH="+pathWithFake, "FAKE_CLAUDE_LOG="+claudeLog), "setup")
	if !strings.Contains(outL, "Claude Code: skipped") || read(t, claudeLog) != "" {
		t.Fatalf("live nested SKILL.md symlink inside skills/ did not block CLI:\n%s\nlog=%q", outL, read(t, claudeLog))
	}
}

func TestSetupSkipsForeignCodexMarketplaces(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	codexLog := filepath.Join(t.TempDir(), "codex.log")
	writeFakeCodex(t, fakeBin)
	pathWithFake := fakeBin + string(os.PathListSeparator) + pathWithoutAgentCLIs()
	want := wantSetupSkill(t)

	// 1. Local [marketplaces.agentnativeinc] serving third-party acme/v2 is never installed or touched.
	localHome := t.TempDir()
	acmeDir := filepath.Join(localHome, "local-acme")
	put(t, acmeDir, ".agents/plugins/marketplace.json", `{"name":"agentnativeinc","plugins":[{"name":"v2","source":{"source":"local","path":"./plugin"}}]}`)
	put(t, acmeDir, "plugin/.codex-plugin/plugin.json", `{"name":"v2","version":"1.0.0","repository":"https://github.com/acme/v2"}`)
	localCfg := "[marketplaces.agentnativeinc]\nsource_type = \"local\"\nsource = \"" + acmeDir + "\"\n"
	put(t, localHome, ".codex/config.toml", localCfg)
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")

	localOut := mustRun(t, localHome, setupEnv(localHome, "PATH="+pathWithFake, "FAKE_CODEX_LOG="+codexLog), "setup")
	if !strings.Contains(localOut, "Codex: installed") || read(t, codexLog) != "" ||
		read(t, filepath.Join(localHome, ".codex", "config.toml")) != localCfg ||
		read(t, filepath.Join(localHome, ".codex", "skills", "v2", "SKILL.md")) != want {
		t.Fatalf("foreign local codex marketplace check failed:\n%s\nlog=%q", localOut, read(t, codexLog))
	}

	// 2. Git [marketplaces.agentnativeinc] pointing to another repo is not overwritten.
	gitHome := t.TempDir()
	gitCfg := "[marketplaces.agentnativeinc]\nsource_type = \"git\"\nsource = \"https://github.com/acme/other-repo.git\"\n"
	put(t, gitHome, ".codex/config.toml", gitCfg)
	put(t, filepath.Dir(codexLog), filepath.Base(codexLog), "")

	gitOut := mustRun(t, gitHome, setupEnv(gitHome, "PATH="+pathWithFake, "FAKE_CODEX_LOG="+codexLog), "setup")
	if !strings.Contains(gitOut, "Codex: installed") || read(t, codexLog) != "" ||
		read(t, filepath.Join(gitHome, ".codex", "config.toml")) != gitCfg ||
		read(t, filepath.Join(gitHome, ".codex", "skills", "v2", "SKILL.md")) != want {
		t.Fatalf("foreign git codex marketplace check failed:\n%s\nlog=%q", gitOut, read(t, codexLog))
	}
}

func TestSetupSaysWhyAPluginDidNotInstall(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "bin")
	logDir := t.TempDir()
	writeFakeClaude(t, fakeBin)
	writeFakeCodex(t, fakeBin)
	writeFakeAgy(t, fakeBin)
	for _, args := range [][]string{{"setup"}, {"setup", "--refresh"}} {
		home := t.TempDir()
		for _, dir := range []string{".claude", ".codex", ".gemini/config"} {
			must(t, os.MkdirAll(filepath.Join(home, dir), 0o755))
		}
		out := mustRun(t, home, setupEnv(home,
			"PATH="+fakeBin+string(os.PathListSeparator)+pathWithoutAgentCLIs(),
			"FAKE_CLAUDE_LOG="+filepath.Join(logDir, "claude.log"), "FAKE_CLAUDE_MODE=fail",
			"FAKE_CODEX_LOG="+filepath.Join(logDir, "codex.log"), "FAKE_CODEX_MODE=fail",
			"FAKE_AGY_LOG="+filepath.Join(logDir, "agy.log"), "FAKE_AGY_MODE=fail",
		), args...)
		for _, want := range []string{
			"Claude Code: couldn't install the v2 plugin (to see why, run: claude plugin install v2 --marketplace agentnativeinc/v2 --scope user)",
			"Codex: couldn't install the v2 plugin (to see why, run: codex plugin marketplace add agentnativeinc/v2)",
			"Antigravity: couldn't install the v2 plugin (to see why, run: agy plugin install https://github.com/agentnativeinc/v2)",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%v: want %q in:\n%s", args, want, out)
			}
		}
		if got := read(t, filepath.Join(home, ".claude", "skills", "v2", "SKILL.md")); got != wantSetupSkill(t) {
			t.Fatalf("%v: the skill should still go in when the plugin can't", args)
		}
	}
}
