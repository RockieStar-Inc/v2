package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	v2assets "github.com/agentnativeinc/v2"
	"github.com/spf13/cobra"
)

const (
	setupMarker           = "<!-- installed by v2 setup -->"
	officialMarketplace   = "agentnativeinc"
	officialPluginKey     = "v2@" + officialMarketplace
	pluginMarketplaceRepo = "agentnativeinc/v2"
	pluginRepoURL         = "https://github.com/" + pluginMarketplaceRepo
	claudePluginCmd       = "/plugin install v2 --marketplace " + pluginMarketplaceRepo
	defaultAgentTimeout   = 25 * time.Second
	defaultSetupBudget    = 45 * time.Second
	cliWaitDelay          = 2 * time.Second
)

// Overridden via -ldflags in e2e tests.
var (
	macOSCodexCLI           = "/Applications/Codex.app/Contents/Resources/codex"
	agentCLITimeoutOverride = ""
)

type pluginState int

const (
	pluginNone pluginState = iota
	pluginActive
	pluginDisabled
	pluginForeign
	pluginInvalidConfig
)

type claudeMarketplaceEntry struct {
	InstallLocation string `json:"installLocation"`
}

type claudeInstalledEntry struct {
	Scope       string `json:"scope"`
	Version     string `json:"version"`
	InstallPath string `json:"installPath"`
}

type claudePluginInfo struct {
	state       pluginState
	key         string
	marketplace string
	version     string
}

type codexPluginEntry struct {
	Enabled *bool `toml:"enabled"`
}

type codexMarketplaceEntry struct {
	SourceType string `toml:"source_type"`
	Source     string `toml:"source"`
}

type codexConfig struct {
	Plugins      map[string]codexPluginEntry      `toml:"plugins"`
	Marketplaces map[string]codexMarketplaceEntry `toml:"marketplaces"`
}

type codexPluginInfo struct {
	state              pluginState
	key                string
	marketplace        string
	cacheDir           string
	hasMarketplace     bool
	marketplaceLocal   bool
	marketplaceForeign bool
}

type syncResult struct {
	pluginTip           string
	needsSharedFallback bool
	sharedPluginTip     string
}

type agentTarget struct {
	name       string
	detectDirs []string
	skillPath  string
	syncTarget func(content string, refresh bool) (syncResult, error)
}

func setupCmd() *cobra.Command {
	var refresh bool

	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Install the v2 skill for your coding agents",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return runSetup(refresh)
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "")
	_ = cmd.Flags().MarkHidden("refresh")

	return cmd
}

func setupSkillContent() string {
	return strings.TrimRight(v2assets.SkillMD, "\n") + "\n\n" + setupMarker + "\n"
}

func claudeRootDir(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}

	return filepath.Join(home, ".claude")
}

func codexRootDir(home string) string {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}

	return filepath.Join(home, ".codex")
}

func opencodeRootDir(home string) string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "opencode")
	}

	return filepath.Join(home, ".config", "opencode")
}

func agentTargets(home string, fallback agentTarget, runner *cliRunner) []agentTarget {
	claudeRoot := claudeRootDir(home)
	codexRoot := codexRootDir(home)
	geminiConfigRoot := filepath.Join(home, ".gemini", "config")
	opencodeRoot := opencodeRootDir(home)

	return []agentTarget{
		{
			name:       "Claude Code",
			detectDirs: []string{claudeRoot},
			skillPath:  filepath.Join(claudeRoot, "skills", "v2", "SKILL.md"),
			syncTarget: func(content string, refresh bool) (syncResult, error) {
				return syncClaudeTarget(runner, claudeRoot, home, filepath.Join(claudeRoot, "skills", "v2", "SKILL.md"), content, fallback, refresh)
			},
		},
		{
			name:       "Codex",
			detectDirs: []string{codexRoot},
			skillPath:  filepath.Join(codexRoot, "skills", "v2", "SKILL.md"),
			syncTarget: func(content string, refresh bool) (syncResult, error) {
				return syncCodexTarget(runner, codexRoot, home, filepath.Join(codexRoot, "skills", "v2", "SKILL.md"), content, fallback, refresh)
			},
		},
		{
			name:       "Cursor",
			detectDirs: []string{filepath.Join(home, ".cursor")},
			skillPath:  filepath.Join(home, ".cursor", "skills", "v2", "SKILL.md"),
		},
		{
			name: "Antigravity",
			detectDirs: []string{
				geminiConfigRoot,
				filepath.Join(home, ".gemini", "antigravity-cli"),
				filepath.Join(home, ".gemini", "antigravity"),
			},
			skillPath: filepath.Join(geminiConfigRoot, "skills", "v2", "SKILL.md"),
			syncTarget: func(content string, refresh bool) (syncResult, error) {
				return syncAntigravityTarget(runner, geminiConfigRoot, home, filepath.Join(geminiConfigRoot, "skills", "v2", "SKILL.md"), content, fallback, refresh)
			},
		},
		{
			name:       "OpenCode",
			detectDirs: []string{opencodeRoot},
			skillPath:  filepath.Join(opencodeRoot, "skills", "v2", "SKILL.md"),
		},
	}
}

func fallbackTarget(home string) agentTarget {
	return agentTarget{
		name:       "Agents",
		detectDirs: []string{filepath.Join(home, ".agents")},
		skillPath:  filepath.Join(home, ".agents", "skills", "v2", "SKILL.md"),
	}
}

func isV2PluginKey(key string) bool {
	return key == "v2" || strings.HasPrefix(key, "v2@")
}

func isOurPluginURL(raw string) bool {
	normalized := strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
	normalized = strings.TrimSuffix(normalized, ".git")

	return normalized == pluginRepoURL ||
		normalized == "https://v2.video" ||
		normalized == "https://www.v2.video"
}

func isOurPluginManifest(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}

	var manifest struct {
		Repository json.RawMessage `json:"repository"`
		Homepage   json.RawMessage `json:"homepage"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return false
	}

	var repo, homepage string
	_ = json.Unmarshal(manifest.Repository, &repo)
	_ = json.Unmarshal(manifest.Homepage, &homepage)

	return isOurPluginURL(repo) || isOurPluginURL(homepage)
}

func isOurClaudePlugin(key, installPath string) bool {
	if key == officialPluginKey {
		return true
	}
	if !isV2PluginKey(key) || installPath == "" {
		return false
	}

	return isOurPluginManifest(filepath.Join(installPath, ".claude-plugin", "plugin.json"))
}

func readClaudeEnabledPlugins(claudeRoot string) (map[string]bool, bool) {
	data, err := os.ReadFile(filepath.Join(claudeRoot, "settings.json"))
	if err != nil {
		return nil, !errors.Is(err, os.ErrNotExist)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false
	}

	var settings struct {
		EnabledPlugins map[string]json.RawMessage `json:"enabledPlugins"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, true
	}

	enabled := make(map[string]bool, len(settings.EnabledPlugins))
	for key, raw := range settings.EnabledPlugins {
		var flag bool
		if json.Unmarshal(raw, &flag) != nil {
			if isV2PluginKey(key) {
				return nil, true
			}
			continue
		}
		enabled[key] = flag
	}

	return enabled, false
}

func readClaudeKnownMarketplaces(claudeRoot string) (map[string]claudeMarketplaceEntry, bool) {
	data, err := os.ReadFile(filepath.Join(claudeRoot, "plugins", "known_marketplaces.json"))
	if err != nil {
		return nil, !errors.Is(err, os.ErrNotExist)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, true
	}

	known := make(map[string]claudeMarketplaceEntry, len(raw))
	for name, payload := range raw {
		var entry claudeMarketplaceEntry
		if err := json.Unmarshal(payload, &entry); err != nil {
			if name == officialMarketplace {
				return nil, true
			}
			continue
		}
		known[name] = entry
	}

	return known, false
}

func isClaudeInstallLoadable(entry claudeInstalledEntry, marketplace string, known map[string]claudeMarketplaceEntry) bool {
	if entry.InstallPath == "" || !dirExists(entry.InstallPath) {
		return false
	}
	mp, ok := known[marketplace]

	return ok && dirExists(mp.InstallLocation)
}

func readClaudeInstalledPlugins(claudeRoot string) (map[string][]claudeInstalledEntry, bool) {
	data, err := os.ReadFile(filepath.Join(claudeRoot, "plugins", "installed_plugins.json"))
	if err != nil {
		return nil, !errors.Is(err, os.ErrNotExist)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false
	}

	var installed struct {
		Plugins map[string][]claudeInstalledEntry `json:"plugins"`
	}
	if err := json.Unmarshal(data, &installed); err != nil {
		return nil, true
	}

	return installed.Plugins, false
}

func inspectClaudePlugin(claudeRoot string) claudePluginInfo {
	enabledPlugins, settingsInvalid := readClaudeEnabledPlugins(claudeRoot)
	installedPlugins, installedInvalid := readClaudeInstalledPlugins(claudeRoot)
	knownMarketplaces, marketplacesInvalid := readClaudeKnownMarketplaces(claudeRoot)
	if settingsInvalid || installedInvalid || marketplacesInvalid {
		return claudePluginInfo{state: pluginInvalidConfig}
	}

	keys := make([]string, 0, len(installedPlugins))
	for key := range installedPlugins {
		if isV2PluginKey(key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	var disabled claudePluginInfo
	for _, key := range keys {
		for _, entry := range installedPlugins[key] {
			if entry.Scope != "user" || !isOurClaudePlugin(key, entry.InstallPath) {
				continue
			}
			_, marketplace, _ := strings.Cut(key, "@")
			info := claudePluginInfo{
				key:         key,
				marketplace: marketplace,
				version:     entry.Version,
			}
			if enabledPlugins[key] {
				if !isClaudeInstallLoadable(entry, marketplace, knownMarketplaces) {
					continue
				}
				info.state = pluginActive
				return info
			}
			if disabled.state == pluginNone {
				info.state = pluginDisabled
				disabled = info
			}
		}
	}

	if disabled.state != pluginNone {
		return disabled
	}
	if enabled, ok := enabledPlugins[officialPluginKey]; ok && !enabled {
		return claudePluginInfo{
			state:       pluginDisabled,
			key:         officialPluginKey,
			marketplace: officialMarketplace,
		}
	}

	return claudePluginInfo{state: pluginNone}
}

func codexExtraCLI() string {
	if runtime.GOOS == "darwin" {
		return macOSCodexCLI
	}

	return ""
}

func isExecutableFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)

	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

func findAgentCLI(name, home, extraPath string) string {
	if path, err := exec.LookPath(name); err == nil {
		return path
	}

	candidates := []string{
		filepath.Join(home, ".local", "bin", name),
		extraPath,
	}
	for _, candidate := range candidates {
		if isExecutableFile(candidate) {
			return candidate
		}
	}

	return ""
}

type cliRunner struct {
	perCall  time.Duration
	deadline time.Time
	timedOut bool
}

func newCLIRunner() *cliRunner {
	perCall := defaultAgentTimeout
	budget := defaultSetupBudget
	if agentCLITimeoutOverride != "" {
		if d, err := time.ParseDuration(agentCLITimeoutOverride); err == nil && d > 0 {
			perCall = d
			budget = d * 2
		}
	}

	return &cliRunner{
		perCall:  perCall,
		deadline: time.Now().Add(budget),
	}
}

func buildCLIEnv(envOverrides map[string]string) []string {
	overrides := make(map[string]string, len(envOverrides)+1)
	maps.Copy(overrides, envOverrides)
	overrides["GIT_TERMINAL_PROMPT"] = "0"

	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, overridden := overrides[key]; overridden {
				continue
			}
		}
		env = append(env, entry)
	}
	for key, val := range overrides {
		if val != "" {
			env = append(env, key+"="+val)
		}
	}

	return env
}

func (r *cliRunner) run(bin string, envOverrides map[string]string, args ...string) error {
	if r.timedOut {
		return errAgentTimedOut
	}
	remaining := time.Until(r.deadline)
	if remaining <= 0 {
		r.timedOut = true
		return errAgentTimedOut
	}

	timeout := min(r.perCall, remaining)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = buildCLIEnv(envOverrides)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}

		return err
	}
	cmd.WaitDelay = cliWaitDelay
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		r.timedOut = true
		return errAgentTimedOut
	}
	if err != nil {
		if _, onPath := exec.LookPath(filepath.Base(bin)); onPath == nil {
			bin = filepath.Base(bin)
		}
		return fmt.Errorf("to see why, run: %s %s", bin, strings.Join(args, " "))
	}

	return nil
}

var errAgentTimedOut = errors.New("timed out")

func printPluginFailure(agentName string, err error) {
	fmt.Printf("%s: couldn't install the v2 plugin (%v)\n", agentName, err)
}

func claudeCLIEnv(home string) map[string]string {
	return map[string]string{
		"HOME":              home,
		"CLAUDE_CONFIG_DIR": os.Getenv("CLAUDE_CONFIG_DIR"),
	}
}

func codexCLIEnv(home string) map[string]string {
	return map[string]string{
		"HOME":       home,
		"CODEX_HOME": os.Getenv("CODEX_HOME"),
	}
}

func dirFingerprint(root string) string {
	if root == "" {
		return ""
	}

	r, err := os.OpenRoot(root)
	if err != nil {
		return ""
	}
	defer func() { _ = r.Close() }()

	h := sha256.New()
	err = fs.WalkDir(r.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := r.ReadFile(rel)
		if err != nil {
			return err
		}
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
		return nil
	})
	if err != nil {
		return ""
	}

	return hex.EncodeToString(h.Sum(nil))
}

func pluginBlockReason(skillPath string) (string, error) {
	symPath, exists, err := inspectSkillPath(skillPath)
	if err != nil {
		return "", err
	}
	skillsDir := filepath.Dir(filepath.Dir(skillPath))
	if symPath != "" {
		if symPath != skillsDir || !dirExists(skillsDir) {
			return fmt.Sprintf("skipped (%s is a symlink)", symPath), nil
		}
		leafSym, leafExists, err := inspectSkillLeaf(skillPath)
		if err != nil {
			return "", err
		}
		if leafSym != "" {
			return fmt.Sprintf("skipped (%s is a symlink)", leafSym), nil
		}
		exists = leafExists
	}
	if !exists {
		return "", nil
	}

	got, err := os.ReadFile(skillPath)
	if err != nil {
		return "", fmt.Errorf("read skill file: %w", err)
	}
	if !strings.Contains(string(got), setupMarker) {
		return fmt.Sprintf("skipped (%s was not installed by v2 setup)", skillPath), nil
	}

	return "", nil
}

func printActivePluginStatus(agentName, key, skillPath string, updated, removed, refresh bool) {
	switch {
	case updated && removed:
		fmt.Printf("%s: updated plugin (%s), removed old skill (%s)\n", agentName, key, skillPath)
	case updated:
		fmt.Printf("%s: updated plugin (%s)\n", agentName, key)
	case removed:
		fmt.Printf("%s: v2 plugin already installed, removed old skill (%s)\n", agentName, skillPath)
	case !refresh:
		fmt.Printf("%s: v2 plugin already installed\n", agentName)
	}
}

func printInstalledPluginStatus(agentName, key, skillPath string, removed bool) {
	if removed {
		fmt.Printf("%s: installed plugin (%s), removed old skill (%s)\n", agentName, key, skillPath)
		return
	}
	fmt.Printf("%s: installed plugin (%s)\n", agentName, key)
}

func syncSkillFallback(agentName, skillPath, content, pluginCmd string, fallback agentTarget, refresh bool) (syncResult, error) {
	if targetLinksFallback(skillPath, fallback.skillPath) {
		return syncResult{
			needsSharedFallback: true,
			sharedPluginTip:     pluginCmd,
		}, nil
	}

	status, err := installSkillFile(skillPath, content)
	if err != nil {
		return syncResult{}, err
	}
	printSkillFallbackStatus(agentName, skillPath, status, refresh)

	if refresh {
		if status == "installed" {
			return syncResult{pluginTip: pluginCmd}, nil
		}
		return syncResult{}, nil
	}
	if strings.HasPrefix(status, "skipped") {
		return syncResult{}, nil
	}

	return syncResult{pluginTip: pluginCmd}, nil
}

func printSkillFallbackStatus(agentName, skillPath, status string, refresh bool) {
	if refresh {
		if status == "installed" || status == "updated" {
			fmt.Printf("%s: %s (%s)\n", agentName, status, skillPath)
		}
		return
	}
	if strings.HasPrefix(status, "skipped") {
		fmt.Printf("%s: %s\n", agentName, status)
		return
	}
	fmt.Printf("%s: %s (%s)\n", agentName, status, skillPath)
}

func syncActiveClaudePlugin(runner *cliRunner, claudeRoot, home, skillPath string, info claudePluginInfo, refresh bool) error {
	removed, removeErr := removeManagedSkillFile(skillPath)

	updated := false
	if claudeBin := findAgentCLI("claude", home, ""); claudeBin != "" && info.marketplace == officialMarketplace {
		env := claudeCLIEnv(home)
		if runner.run(claudeBin, env, "plugin", "marketplace", "update", info.marketplace) == nil {
			if runner.run(claudeBin, env, "plugin", "update", info.key, "--scope", "user") == nil {
				after := inspectClaudePlugin(claudeRoot)
				updated = after.state == pluginActive && after.version != "" && after.version != info.version
			}
		}
	}

	printActivePluginStatus("Claude Code", info.key, skillPath, updated, removed, refresh)

	return removeErr
}

func syncClaudeTarget(runner *cliRunner, claudeRoot, home, skillPath, content string, fallback agentTarget, refresh bool) (syncResult, error) {
	info := inspectClaudePlugin(claudeRoot)
	switch info.state {
	case pluginActive:
		return syncResult{}, syncActiveClaudePlugin(runner, claudeRoot, home, skillPath, info, refresh)
	case pluginDisabled:
		if !refresh {
			fmt.Printf("Claude Code: v2 plugin is disabled (run /plugin enable %s in Claude Code)\n", info.key)
		}
		return syncResult{}, nil
	case pluginInvalidConfig:
		if !refresh {
			fmt.Printf("Claude Code: skipped (could not parse Claude config under %s)\n", claudeRoot)
		}
		return syncResult{}, nil
	case pluginNone, pluginForeign:
	}

	blockReason, err := pluginBlockReason(skillPath)
	if err != nil {
		return syncResult{}, err
	}
	if blockReason != "" {
		if !refresh {
			fmt.Printf("Claude Code: %s\n", blockReason)
		}
		return syncResult{}, nil
	}

	if claudeBin := findAgentCLI("claude", home, ""); claudeBin != "" {
		env := claudeCLIEnv(home)
		if err := runner.run(claudeBin, env, "plugin", "install", "v2", "--marketplace", pluginMarketplaceRepo, "--scope", "user"); err != nil {
			printPluginFailure("Claude Code", err)
		} else if after := inspectClaudePlugin(claudeRoot); after.state == pluginActive {
			removed, removeErr := removeManagedSkillFile(skillPath)
			printInstalledPluginStatus("Claude Code", after.key, skillPath, removed)
			return syncResult{}, removeErr
		}
	}

	return syncSkillFallback("Claude Code", skillPath, content, claudePluginCmd, fallback, refresh)
}

func readCodexConfig(configPath string) (codexConfig, bool) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return codexConfig{}, !errors.Is(err, os.ErrNotExist)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return codexConfig{}, false
	}

	var raw struct {
		Plugins      map[string]toml.Primitive `toml:"plugins"`
		Marketplaces map[string]toml.Primitive `toml:"marketplaces"`
	}
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return codexConfig{}, true
	}

	cfg := codexConfig{
		Plugins:      make(map[string]codexPluginEntry, len(raw.Plugins)),
		Marketplaces: make(map[string]codexMarketplaceEntry, len(raw.Marketplaces)),
	}
	for key, prim := range raw.Plugins {
		var entry codexPluginEntry
		if err := md.PrimitiveDecode(prim, &entry); err != nil {
			if isV2PluginKey(key) {
				return codexConfig{}, true
			}
			continue
		}
		cfg.Plugins[key] = entry
	}
	for key, prim := range raw.Marketplaces {
		var entry codexMarketplaceEntry
		if err := md.PrimitiveDecode(prim, &entry); err != nil {
			if key == officialMarketplace {
				return codexConfig{}, true
			}
			continue
		}
		cfg.Marketplaces[key] = entry
	}

	return cfg, false
}

func isOurCodexPlugin(marketplace, v2Dir string) bool {
	versions, err := os.ReadDir(v2Dir)
	if err != nil {
		return false
	}

	sawManifest := false
	for _, ver := range versions {
		if !ver.IsDir() {
			continue
		}
		verDir := filepath.Join(v2Dir, ver.Name())
		for _, rel := range []string{
			filepath.Join(".codex-plugin", "plugin.json"),
			filepath.Join(".claude-plugin", "plugin.json"),
		} {
			p := filepath.Join(verDir, rel)
			if _, err := os.Stat(p); err != nil {
				continue
			}
			sawManifest = true
			if isOurPluginManifest(p) {
				return true
			}
		}
	}

	return !sawManifest && marketplace == officialMarketplace
}

func findOurCodexCaches(codexRoot string) map[string]string {
	cacheRoot := filepath.Join(codexRoot, "plugins", "cache")
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return nil
	}

	found := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		mp := entry.Name()
		v2Dir := filepath.Join(cacheRoot, mp, "v2")
		if !dirExists(v2Dir) || !isOurCodexPlugin(mp, v2Dir) {
			continue
		}
		found[mp] = v2Dir
	}

	return found
}

func matchOurCodexPlugin(key string, ourCaches map[string]string) (string, string, bool) {
	if key == "v2" {
		dir, ok := ourCaches[officialMarketplace]
		return dir, officialMarketplace, ok
	}
	name, mp, ok := strings.Cut(key, "@")
	if !ok || name != "v2" {
		return "", "", false
	}
	dir, found := ourCaches[mp]

	return dir, mp, found
}

func isOurCodexGitSource(raw string) bool {
	if isOurPluginURL(raw) {
		return true
	}
	normalized := strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
	normalized = strings.TrimSuffix(normalized, ".git")

	return normalized == pluginMarketplaceRepo ||
		normalized == "git@github.com:"+pluginMarketplaceRepo ||
		normalized == "ssh://git@github.com/"+pluginMarketplaceRepo
}

func isOurLocalCodexMarketplace(sourceDir string) bool {
	if sourceDir == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(sourceDir, ".agents", "plugins", "marketplace.json"))
	if err != nil {
		return false
	}

	var mp struct {
		Plugins []struct {
			Name   string `json:"name"`
			Source struct {
				Path string `json:"path"`
			} `json:"source"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &mp); err != nil {
		return false
	}

	for _, plugin := range mp.Plugins {
		if plugin.Name != "v2" {
			continue
		}
		pluginDir := sourceDir
		if plugin.Source.Path != "" {
			if filepath.IsAbs(plugin.Source.Path) {
				pluginDir = plugin.Source.Path
			} else {
				pluginDir = filepath.Join(sourceDir, plugin.Source.Path)
			}
		}
		if isOurPluginManifest(filepath.Join(pluginDir, ".codex-plugin", "plugin.json")) ||
			isOurPluginManifest(filepath.Join(pluginDir, ".claude-plugin", "plugin.json")) {
			return true
		}
	}

	return false
}

func isForeignCodexMarketplace(mp codexMarketplaceEntry) bool {
	if strings.EqualFold(mp.SourceType, "local") {
		return !isOurLocalCodexMarketplace(mp.Source)
	}
	if mp.Source != "" {
		return !isOurCodexGitSource(mp.Source)
	}

	return false
}

func inspectCodexPlugin(codexRoot string) codexPluginInfo {
	cfg, invalid := readCodexConfig(filepath.Join(codexRoot, "config.toml"))
	if invalid {
		return codexPluginInfo{state: pluginInvalidConfig}
	}
	ourCaches := findOurCodexCaches(codexRoot)
	officialMP, hasOfficialMP := cfg.Marketplaces[officialMarketplace]
	officialLocal := hasOfficialMP && strings.EqualFold(officialMP.SourceType, "local")
	officialForeign := hasOfficialMP && isForeignCodexMarketplace(officialMP)

	keys := make([]string, 0, len(cfg.Plugins))
	for key := range cfg.Plugins {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	var disabled codexPluginInfo
	for _, key := range keys {
		cacheDir, mp, ok := matchOurCodexPlugin(key, ourCaches)
		if !ok {
			continue
		}
		entry := cfg.Plugins[key]
		mpEntry, hasMP := cfg.Marketplaces[mp]
		info := codexPluginInfo{
			key:                key,
			marketplace:        mp,
			cacheDir:           cacheDir,
			hasMarketplace:     hasMP,
			marketplaceLocal:   hasMP && strings.EqualFold(mpEntry.SourceType, "local"),
			marketplaceForeign: hasMP && isForeignCodexMarketplace(mpEntry),
		}
		if entry.Enabled == nil || *entry.Enabled {
			info.state = pluginActive
			return info
		}
		if disabled.state == pluginNone {
			info.state = pluginDisabled
			disabled = info
		}
	}

	if disabled.state != pluginNone {
		return disabled
	}
	if entry, ok := cfg.Plugins[officialPluginKey]; ok && entry.Enabled != nil && !*entry.Enabled {
		return codexPluginInfo{
			state:              pluginDisabled,
			key:                officialPluginKey,
			marketplace:        officialMarketplace,
			hasMarketplace:     hasOfficialMP,
			marketplaceLocal:   officialLocal,
			marketplaceForeign: officialForeign,
		}
	}

	return codexPluginInfo{
		state:              pluginNone,
		hasMarketplace:     hasOfficialMP,
		marketplaceLocal:   officialLocal,
		marketplaceForeign: officialForeign,
	}
}

func updateOfficialCodexPlugin(runner *cliRunner, codexBin, codexRoot, home string, info codexPluginInfo) bool {
	if info.marketplace != officialMarketplace || info.marketplaceLocal || info.marketplaceForeign {
		return false
	}

	env := codexCLIEnv(home)
	if !info.hasMarketplace {
		if runner.run(codexBin, env, "plugin", "marketplace", "add", pluginMarketplaceRepo) != nil {
			return false
		}
	} else if runner.run(codexBin, env, "plugin", "marketplace", "upgrade", info.marketplace) != nil {
		return false
	}

	addKey := info.key
	if !strings.Contains(addKey, "@") {
		addKey = officialPluginKey
	}
	if runner.run(codexBin, env, "plugin", "add", addKey) != nil {
		return false
	}

	after := inspectCodexPlugin(codexRoot)
	return after.state == pluginActive
}

func installOfficialCodexPlugin(runner *cliRunner, codexBin, home string, info codexPluginInfo) error {
	env := codexCLIEnv(home)
	if !info.marketplaceLocal {
		if err := runner.run(codexBin, env, "plugin", "marketplace", "add", pluginMarketplaceRepo); err != nil {
			return err
		}
	}

	return runner.run(codexBin, env, "plugin", "add", officialPluginKey)
}

func syncActiveCodexPlugin(runner *cliRunner, codexRoot, home, skillPath string, info codexPluginInfo, refresh bool) error {
	removed, removeErr := removeManagedSkillFile(skillPath)

	updated := false
	if codexBin := findAgentCLI("codex", home, codexExtraCLI()); codexBin != "" {
		before := dirFingerprint(info.cacheDir)
		if updateOfficialCodexPlugin(runner, codexBin, codexRoot, home, info) {
			after := inspectCodexPlugin(codexRoot)
			afterFP := dirFingerprint(after.cacheDir)
			updated = after.state == pluginActive && before != "" && afterFP != "" && afterFP != before
		}
	}

	printActivePluginStatus("Codex", info.key, skillPath, updated, removed, refresh)

	return removeErr
}

func syncCodexTarget(runner *cliRunner, codexRoot, home, skillPath, content string, fallback agentTarget, refresh bool) (syncResult, error) {
	info := inspectCodexPlugin(codexRoot)
	switch info.state {
	case pluginActive:
		return syncResult{}, syncActiveCodexPlugin(runner, codexRoot, home, skillPath, info, refresh)
	case pluginDisabled:
		if !refresh {
			fmt.Printf("Codex: v2 plugin is disabled (enable %s in %s)\n", info.key, filepath.Join(codexRoot, "config.toml"))
		}
		return syncResult{}, nil
	case pluginInvalidConfig:
		if !refresh {
			fmt.Printf("Codex: skipped (could not parse %s)\n", filepath.Join(codexRoot, "config.toml"))
		}
		return syncResult{}, nil
	case pluginNone, pluginForeign:
	}

	blockReason, err := pluginBlockReason(skillPath)
	if err != nil {
		return syncResult{}, err
	}
	if blockReason != "" {
		if !refresh {
			fmt.Printf("Codex: %s\n", blockReason)
		}
		return syncResult{}, nil
	}

	if codexBin := findAgentCLI("codex", home, codexExtraCLI()); codexBin != "" && !info.marketplaceForeign {
		if err := installOfficialCodexPlugin(runner, codexBin, home, info); err != nil {
			printPluginFailure("Codex", err)
		} else if after := inspectCodexPlugin(codexRoot); after.state == pluginActive {
			removed, removeErr := removeManagedSkillFile(skillPath)
			printInstalledPluginStatus("Codex", after.key, skillPath, removed)
			return syncResult{}, removeErr
		}
	}

	return syncSkillFallback("Codex", skillPath, content, "", fallback, refresh)
}

func isOurAntigravityPlugin(pluginDir string) bool {
	return isOurPluginManifest(filepath.Join(pluginDir, ".antigravity-plugin", "plugin.json")) ||
		isOurPluginManifest(filepath.Join(pluginDir, ".claude-plugin", "plugin.json"))
}

func readAntigravityV2Disabled(geminiConfigRoot string) (bool, bool) {
	data, err := os.ReadFile(filepath.Join(geminiConfigRoot, "config.json"))
	if err != nil {
		return false, !errors.Is(err, os.ErrNotExist)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return false, false
	}

	var cfg struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false, true
	}

	raw, ok := cfg.Plugins["v2"]
	if !ok {
		return false, false
	}
	var entry struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return false, true
	}

	return entry.Enabled != nil && !*entry.Enabled, false
}

func inspectAntigravityPlugin(geminiConfigRoot string) pluginState {
	pluginDir := filepath.Join(geminiConfigRoot, "plugins", "v2")
	disabled, invalid := readAntigravityV2Disabled(geminiConfigRoot)
	if invalid {
		return pluginInvalidConfig
	}
	if dirExists(pluginDir) {
		if !isOurAntigravityPlugin(pluginDir) {
			return pluginForeign
		}
		if disabled {
			return pluginDisabled
		}
		return pluginActive
	}
	if disabled {
		return pluginDisabled
	}

	return pluginNone
}

func syncActiveAntigravityPlugin(runner *cliRunner, geminiConfigRoot, home, skillPath string, refresh bool) error {
	removed, removeErr := removeManagedSkillFile(skillPath)

	updated := false
	pluginDir := filepath.Join(geminiConfigRoot, "plugins", "v2")
	if agyBin := findAgentCLI("agy", home, ""); agyBin != "" {
		before := dirFingerprint(pluginDir)
		env := map[string]string{"HOME": home}
		if runner.run(agyBin, env, "plugin", "install", pluginRepoURL) == nil {
			if inspectAntigravityPlugin(geminiConfigRoot) == pluginActive {
				after := dirFingerprint(pluginDir)
				updated = before != "" && after != "" && after != before
			}
		}
	}

	printActivePluginStatus("Antigravity", "v2", skillPath, updated, removed, refresh)

	return removeErr
}

func syncAntigravityTarget(runner *cliRunner, geminiConfigRoot, home, skillPath, content string, fallback agentTarget, refresh bool) (syncResult, error) {
	switch inspectAntigravityPlugin(geminiConfigRoot) {
	case pluginActive:
		return syncResult{}, syncActiveAntigravityPlugin(runner, geminiConfigRoot, home, skillPath, refresh)
	case pluginDisabled:
		if !refresh {
			fmt.Println("Antigravity: v2 plugin is disabled (run `agy plugin enable v2`)")
		}
		return syncResult{}, nil
	case pluginForeign:
		if !refresh {
			fmt.Printf("Antigravity: skipped (%s is not the v2.video plugin)\n", filepath.Join(geminiConfigRoot, "plugins", "v2"))
		}
		return syncResult{}, nil
	case pluginInvalidConfig:
		if !refresh {
			fmt.Printf("Antigravity: skipped (could not parse %s)\n", filepath.Join(geminiConfigRoot, "config.json"))
		}
		return syncResult{}, nil
	case pluginNone:
	}

	blockReason, err := pluginBlockReason(skillPath)
	if err != nil {
		return syncResult{}, err
	}
	if blockReason != "" {
		if !refresh {
			fmt.Printf("Antigravity: %s\n", blockReason)
		}
		return syncResult{}, nil
	}

	if agyBin := findAgentCLI("agy", home, ""); agyBin != "" {
		env := map[string]string{"HOME": home}
		if err := runner.run(agyBin, env, "plugin", "install", pluginRepoURL); err != nil {
			printPluginFailure("Antigravity", err)
		} else if inspectAntigravityPlugin(geminiConfigRoot) == pluginActive {
			removed, removeErr := removeManagedSkillFile(skillPath)
			printInstalledPluginStatus("Antigravity", "v2", skillPath, removed)
			return syncResult{}, removeErr
		}
	}

	return syncSkillFallback("Antigravity", skillPath, content, "", fallback, refresh)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

func anyDirExists(dirs []string) bool {
	return slices.ContainsFunc(dirs, dirExists)
}

func inspectSkillLeaf(skillPath string) (string, bool, error) {
	skillDir := filepath.Dir(skillPath)
	dirInfo, err := os.Lstat(skillDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("stat %s: %w", skillDir, err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return skillDir, false, nil
	}
	if !dirInfo.IsDir() {
		return "", false, fmt.Errorf("%s exists and is not a directory", skillDir)
	}

	fileInfo, err := os.Lstat(skillPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("stat %s: %w", skillPath, err)
	}
	if fileInfo.Mode()&os.ModeSymlink != 0 {
		return skillPath, false, nil
	}
	if !fileInfo.Mode().IsRegular() {
		return "", false, fmt.Errorf("%s exists and is not a regular file", skillPath)
	}

	return "", true, nil
}

func inspectSkillPath(skillPath string) (string, bool, error) {
	skillsDir := filepath.Dir(filepath.Dir(skillPath))
	skillsInfo, err := os.Lstat(skillsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("stat %s: %w", skillsDir, err)
	}
	if skillsInfo.Mode()&os.ModeSymlink != 0 {
		return skillsDir, false, nil
	}
	if !skillsInfo.IsDir() {
		return "", false, fmt.Errorf("%s exists and is not a directory", skillsDir)
	}

	return inspectSkillLeaf(skillPath)
}

func installSkillFile(path, content string) (string, error) {
	symPath, exists, err := inspectSkillPath(path)
	if err != nil {
		return "", err
	}
	if symPath != "" {
		return fmt.Sprintf("skipped (%s is a symlink)", symPath), nil
	}

	verb := "installed"
	if exists {
		got, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read skill file: %w", err)
		}
		if string(got) == content {
			return "up to date", nil
		}
		if !strings.Contains(string(got), setupMarker) {
			return fmt.Sprintf("skipped (%s was not installed by v2 setup)", path), nil
		}
		verb = "updated"
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create skill directory: %w", err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write skill file: %w", err)
	}

	return verb, nil
}

func removeManagedSkillFile(path string) (bool, error) {
	symPath, exists, err := inspectSkillPath(path)
	if err != nil {
		return false, err
	}
	if symPath != "" || !exists {
		return false, nil
	}

	got, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read skill file: %w", err)
	}
	if !strings.Contains(string(got), setupMarker) {
		return false, nil
	}

	if err := os.Remove(path); err != nil {
		return false, fmt.Errorf("remove %s: %w", path, err)
	}
	_ = os.Remove(filepath.Dir(path))

	return true, nil
}

func runSetup(refresh bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("home directory: %w", err)
	}

	fallback := fallbackTarget(home)
	targets := agentTargets(home, fallback, newCLIRunner())
	if refresh {
		err = refreshSetup(targets, fallback)
	} else {
		err = installSetup(targets, fallback)
	}
	_ = markSetUp(version) // a setup that failed has said why, and v2 setup tries again

	return err
}

func refreshManagedSkillFile(path, content string) (bool, error) {
	symPath, exists, err := inspectSkillPath(path)
	if err != nil {
		return false, err
	}
	if symPath != "" || !exists {
		return false, nil
	}

	got, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read skill file: %w", err)
	}
	if !strings.Contains(string(got), setupMarker) {
		return false, nil
	}
	if string(got) == content {
		return false, nil
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return false, fmt.Errorf("write skill file: %w", err)
	}

	return true, nil
}

func targetLinksFallback(skillPath, fallbackSkillPath string) bool {
	if skillPath == fallbackSkillPath {
		return false
	}
	fallbackSkillsDir := filepath.Dir(filepath.Dir(fallbackSkillPath))
	fallbackResolved, err := filepath.EvalSymlinks(fallbackSkillsDir)
	if err != nil {
		return false
	}

	targetSkillsDir := filepath.Dir(filepath.Dir(skillPath))
	info, err := os.Lstat(targetSkillsDir)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(targetSkillsDir)

	return err == nil && resolved == fallbackResolved
}

func syncFallbackAfterConcrete(fallback agentTarget, content string, needsSharedFallback, refresh bool) (string, error) {
	if needsSharedFallback {
		status, err := installSkillFile(fallback.skillPath, content)
		if err != nil {
			return "", err
		}
		printSkillFallbackStatus(fallback.name, fallback.skillPath, status, refresh)
		return status, nil
	}

	removed, err := removeManagedSkillFile(fallback.skillPath)
	if err != nil {
		return "", err
	}
	if removed {
		fmt.Printf("%s: removed extra copy (%s)\n", fallback.name, fallback.skillPath)
	}

	return "", nil
}

func syncTarget(target agentTarget, content string, fallback agentTarget, refresh bool) (syncResult, error) {
	if target.syncTarget != nil {
		return target.syncTarget(content, refresh)
	}

	return syncSkillFallback(target.name, target.skillPath, content, "", fallback, refresh)
}

func refreshSetup(targets []agentTarget, fallback agentTarget) error {
	content := setupSkillContent()
	concreteMatched := 0
	needsSharedFallback := false
	pluginTip := ""
	sharedPluginTip := ""
	var errs []error

	for _, target := range targets {
		if !anyDirExists(target.detectDirs) {
			continue
		}
		concreteMatched++
		res, err := syncTarget(target, content, fallback, true)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", target.name, err))
			continue
		}
		if res.needsSharedFallback {
			needsSharedFallback = true
		}
		if sharedPluginTip == "" && res.sharedPluginTip != "" {
			sharedPluginTip = res.sharedPluginTip
		}
		if pluginTip == "" && res.pluginTip != "" {
			pluginTip = res.pluginTip
		}
	}

	if concreteMatched > 0 {
		status, err := syncFallbackAfterConcrete(fallback, content, needsSharedFallback, true)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", fallback.name, err))
		} else if pluginTip == "" && sharedPluginTip != "" && status == "installed" {
			pluginTip = sharedPluginTip
		}
	} else {
		updated, err := refreshManagedSkillFile(fallback.skillPath, content)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", fallback.name, err))
		} else if updated {
			fmt.Printf("%s: updated (%s)\n", fallback.name, fallback.skillPath)
		}
	}

	if pluginTip != "" {
		fmt.Printf("In Claude Code, run %s for the sign-in notice and /v2:login.\n", pluginTip)
	}

	return errors.Join(errs...)
}

func installSetup(targets []agentTarget, fallback agentTarget) error {
	content := setupSkillContent()
	matched := 0
	needsSharedFallback := false
	pluginTip := ""
	sharedPluginTip := ""
	var errs []error

	for _, target := range targets {
		if !anyDirExists(target.detectDirs) {
			continue
		}
		matched++
		res, err := syncTarget(target, content, fallback, false)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", target.name, err))
			continue
		}
		if res.needsSharedFallback {
			needsSharedFallback = true
		}
		if sharedPluginTip == "" && res.sharedPluginTip != "" {
			sharedPluginTip = res.sharedPluginTip
		}
		if pluginTip == "" && res.pluginTip != "" {
			pluginTip = res.pluginTip
		}
	}

	if matched == 0 {
		res, err := syncTarget(fallback, content, fallback, false)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", fallback.name, err))
		} else if pluginTip == "" && res.pluginTip != "" {
			pluginTip = res.pluginTip
		}
	} else {
		status, err := syncFallbackAfterConcrete(fallback, content, needsSharedFallback, false)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", fallback.name, err))
		} else if pluginTip == "" && sharedPluginTip != "" && status != "" && !strings.HasPrefix(status, "skipped") {
			pluginTip = sharedPluginTip
		}
	}

	if pluginTip != "" {
		fmt.Printf("In Claude Code, run %s for the sign-in notice and /v2:login.\n", pluginTip)
	}
	if _, err := readLogin(); err != nil {
		fmt.Println("Run `v2 login` to sign in.")
	}

	return errors.Join(errs...)
}
