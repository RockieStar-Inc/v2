package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentnativeinc/v2/internal/gitx"
)

// logEntry is one version as `v2 log` shows it, and as `v2 log --json` prints it.
type logEntry struct {
	Version    string            `json:"version"` // its tag on the branch: "v3"
	Name       string            `json:"name"`    // as v2 names it to people: "V3" on main, "new-intro v3" on a branch
	Message    string            `json:"message"`
	SavedAt    string            `json:"saved_at"`
	Prompts    []string          `json:"prompts"`
	Model      string            `json:"model,omitempty"`
	Changes    []change          `json:"changes"`
	Recipe     []string          `json:"recipe"` // text files changed since the version before: "M src/Video.tsx"
	Assets     []string          `json:"assets"` // media added, changed or removed: "+ out/final.mp4"
	Assemble   string            `json:"assemble,omitempty"`
	Render     string            `json:"render,omitempty"`
	MergedFrom string            `json:"merged_from,omitempty"`
	Archived   string            `json:"archived,omitempty"` // the folder `v2 archive add` copied in
	Meta       map[string]string `json:"meta"`
}

// runLog prints every version, newest first: its title, the prompts and model, what changed,
// which recipe files changed and which binaries were added, changed or removed.
func runLog(dir string) error {
	dir, err := findProject(dir)
	if err != nil {
		return err
	}
	versions, err := listVersions(dir)
	if err != nil {
		return err
	}
	refs, branch := versionRefs(dir), currentBranch(dir)
	// A branch's first version is compared with main's version it started from.
	start := ""
	if fork := branchConfig(dir, branch, "fork"); branch != "main" && fork != "" {
		start = "refs/tags/v" + fork
	}
	entries := []logEntry{}
	for i, v := range slices.Backward(versions) {
		prev := start
		if i > 0 {
			prev = refs + versions[i-1]
		}
		e, err := versionEntry(dir, versionName(branch, v), v, refs+v, prev)
		if err != nil {
			return err
		}
		entries = append(entries, e)
	}
	if done, err := emit(map[string]any{"branch": branch, "versions": entries}); done || err != nil {
		return err
	}
	for i, e := range entries {
		if i > 0 {
			fmt.Println()
		}
		printEntry(e)
	}
	if branch != "main" {
		if len(versions) > 0 {
			fmt.Println()
		}
		if len(versions) == 0 {
			fmt.Printf("no versions on %s yet; run `v2 save`\n", branch)
		}
		if start != "" {
			fmt.Printf("%s started from main's %s; `v2 switch main` shows main's versions\n", branch, strings.ToUpper(strings.TrimPrefix(start, "refs/tags/")))
		}
		return nil
	}
	if len(versions) == 0 {
		fmt.Println("no versions yet; run `v2 save`")
	}
	return nil
}

// versionEntry reads the version v at rev, named name, and its media changes since prev ("" for the
// first version: everything is added).
func versionEntry(dir, name, v, rev, prev string) (logEntry, error) {
	info, err := commitAt(dir, rev)
	if err != nil {
		return logEntry{}, err
	}
	recipe, err := recipeChanges(dir, rev, prev)
	if err != nil {
		return logEntry{}, err
	}
	now, err := assetsAt(dir, rev)
	if err != nil {
		return logEntry{}, err
	}
	before := map[string]asset{}
	if prev != "" {
		if before, err = assetsAt(dir, prev); err != nil {
			return logEntry{}, err
		}
	}
	e := logEntry{
		Version: v, Name: name, Message: info.Message, SavedAt: info.SavedAt, Prompts: info.Prompts, Model: info.Model,
		Changes: info.Changes, Recipe: recipe, Assets: assetChanges(before, now), Assemble: info.Assemble, Render: info.Render, Archived: info.Archived, Meta: info.Meta,
	}
	if info.From != nil {
		e.MergedFrom = info.From.name()
	}
	// Lists are [], never null, so a reader of the JSON needs no null check.
	e.Prompts, e.Changes, e.Recipe, e.Assets = nonNil(e.Prompts), nonNil(e.Changes), nonNil(e.Recipe), nonNil(e.Assets)
	if e.Meta == nil {
		e.Meta = map[string]string{}
	}
	return e, nil
}

// printEntry prints a version as `v2 log` shows it.
func printEntry(e logEntry) {
	by := ""
	if e.MergedFrom != "" {
		by = "  (merged from " + e.MergedFrom + ")"
	}
	fmt.Printf("%s  %s  %s%s\n", e.Name, savedTime(e.SavedAt), e.Message, by)
	if len(e.Prompts) > 0 {
		fmt.Printf("    prompts:  \"%s\"\n", strings.Join(e.Prompts, `" ; "`))
	}
	if e.Model != "" {
		fmt.Printf("    model:    %s\n", e.Model)
	}
	fmt.Printf("    changes:  %s\n", describe(e.Changes))
	fmt.Printf("    recipe:   %s\n", orNone(e.Recipe))
	fmt.Printf("    assets:   %s\n", orNone(e.Assets))
	if e.Assemble != "" {
		fmt.Printf("    assemble: %s\n", e.Assemble)
	}
	if e.Render != "" {
		fmt.Printf("    render:   %s\n", e.Render)
	}
	if e.Archived != "" {
		fmt.Printf("    archived: %s\n", e.Archived)
	}
	for _, k := range slices.Sorted(maps.Keys(e.Meta)) {
		fmt.Printf("    meta:     %s=%s\n", k, e.Meta[k])
	}
}

// savedTime is a version's saved_at as log shows it: "2026-12-05 10:04:00 UTC".
func savedTime(savedAt string) string {
	return strings.Replace(strings.TrimSuffix(savedAt, "Z"), "T", " ", 1) + " UTC"
}

// recipeChanges lists text files changed since version prev ("" for the first version) by version v,
// e.g. "M src/Video.tsx", leaving out v2's own files. A version that finished a sync has two parents,
// so it is compared with prev rather than with its parents.
func recipeChanges(dir, v, prev string) ([]string, error) {
	args := []string{"diff-tree", "--root", "--no-commit-id", "-r", "--name-status", v}
	if prev != "" {
		args = []string{"diff-tree", "-r", "--name-status", prev, v}
	}
	out, err := gitx.Run(dir, append(args, "--", ".", ":(exclude).v2")...)
	if err != nil {
		return nil, err
	}
	var lines []string
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line != "" {
			lines = append(lines, strings.Replace(line, "\t", " ", 1))
		}
	}
	return lines, nil
}

// assetChanges lists media added, changed or removed between two assets.json maps, like "+ out/new.mp4".
func assetChanges(before, now map[string]asset) []string {
	var lines []string
	for _, path := range slices.Sorted(maps.Keys(now)) {
		old, existed := before[path]
		if !existed {
			lines = append(lines, "+ "+path)
		} else if old.Sha256 != now[path].Sha256 {
			lines = append(lines, "M "+path)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if _, kept := now[path]; !kept {
			lines = append(lines, "- "+path)
		}
	}
	return lines
}

func orNone(lines []string) string {
	if len(lines) == 0 {
		return "(none)"
	}
	return strings.Join(lines, ", ")
}

// nonNil is s, or an empty list for nil, so JSON shows [] instead of null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
