package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/agentnativeinc/v2/internal/gitx"
	"github.com/agentnativeinc/v2/internal/store"
	"github.com/agentnativeinc/v2/internal/walk"
)

// checkSaveFlags refuses a save without the user's prompts or with a secret in what goes to the
// site, and returns the parsed --change lines.
func checkSaveFlags(message string, prompts, changeLines []string) ([]change, error) {
	if len(prompts) == 0 {
		return nil, errors.New(`save needs at least one --prompt: the user's message that asked for this version, word for word, e.g. --prompt "make the intro punchier"`)
	}
	if err := refuseSecrets("--prompt", prompts...); err != nil {
		return nil, err
	}
	if err := refuseSecrets("-m", message); err != nil {
		return nil, err
	}
	if err := refuseSecrets("--change", changeLines...); err != nil {
		return nil, err
	}
	return parseChanges(changeLines)
}

// runSave returns the new version, or "" if nothing changed (restore relies on that).
func runSave(dir string, in saveInput) (string, error) {
	dir, err := findProject(dir)
	if err != nil {
		return "", err
	}
	if err := refuseMain(dir, "saved"); err != nil {
		return "", err
	}
	if in.message == "" || len(in.changes) == 0 {
		return "", errors.New(`save needs -m "<one-line title>" and at least one --change "<when> <what changed>", e.g. --change "0:04-0:09 new b-roll"`)
	}
	if err := checkResolves(dir, in.resolves); err != nil {
		return "", err
	}
	if err := refuseStopped(dir); err != nil {
		return "", err
	}
	if _, err := refuseBehind(dir, "saved", "save", true); err != nil {
		return "", err
	}
	return saveVersion(dir, in)
}

// savedResult is `v2 save --json`'s result. Saved is false, and Version empty, when no file changed.
type savedResult struct {
	Saved   bool   `json:"saved"`
	Version string `json:"version"`
	Name    string `json:"name"`
	Branch  string `json:"branch"`
}

func savedJSON(dir, version string) savedResult {
	if found, err := findProject(dir); err == nil {
		dir = found
	}
	r := savedResult{Saved: version != "", Version: version, Branch: currentBranch(dir)}
	if version != "" {
		r.Name = versionName(r.Branch, version)
	}
	return r
}

type saveInput struct {
	message  string
	prompts  []string
	model    string
	changes  []change
	assemble string
	render   string
	resolves []string
	// replay is set when clone rebuilds a version the site already has, dated savedAt. It always gets
	// its tag, because tag numbers must equal the site's; what was uploaded isn't re-judged.
	replay  bool
	savedAt string
	// always makes a version even when no file changed: `v2 archive add` gives every add its own
	// version, so its --meta id always finds one.
	always   bool
	meta     map[string]string
	archived string // the folder `v2 archive add` copied in
}

func saveVersion(dir string, in saveInput) (string, error) {
	if err := refreshAgentsFile(dir); err != nil {
		return "", err
	}

	// Flags win for this save only; the config file is the default.
	cfg, err := readConfig(dir)
	if err != nil {
		return "", err
	}
	assemble := cmp.Or(in.assemble, cfg.Assemble)
	render := cmp.Or(in.render, cfg.Render)

	files, err := walk.Scan(dir, func(path string) (string, error) { return store.Put(objectsDir(dir), path) })
	if err != nil {
		return "", err
	}
	notes, err := checkFiles(in, cfg, files)
	if err != nil {
		return "", err
	}
	if len(notes) > 0 {
		fmt.Fprintf(os.Stderr, "warning: saved, but %d place(s) are outside the project layout:\n%s\nMove them when you can (and update any code that points at them)\n", len(notes), strings.Join(notes, "\n"))
	}

	oldAssets, err := readAssets(dir)
	if err != nil {
		return "", err
	}
	assets, err := storeMedia(dir, files)
	if err != nil {
		return "", err
	}
	if err := refuseUnfinished(dir, filepath.ToSlash(render), assets); err != nil {
		return "", err
	}
	if err := writeJSON(filepath.Join(dir, assetsFile), assets); err != nil {
		return "", err
	}
	if err := writeExclude(dir, slices.Collect(maps.Keys(assets))); err != nil {
		return "", err
	}
	if err := untrackMedia(dir, assets); err != nil {
		return "", err
	}

	if _, err := gitx.Run(dir, "add", "-A"); err != nil {
		return "", err
	}
	if err := checkStaged(dir); err != nil {
		return "", err
	}
	status, err := gitx.Run(dir, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if status == "" && !in.replay && !in.always && !unversioned(dir) {
		return "", nothingChanged(dir, in, cfg, assets)
	}

	version, err := nextVersion(dir)
	if err != nil {
		return "", err
	}
	render = checkRender(render, assets, oldAssets, version)
	if assemble == "" && render != "" && !in.replay {
		fmt.Fprintf(os.Stderr, "warning: no assembly command recorded; set \"assemble\" in %s or pass --assemble\n", configFile)
	}
	prompts, err := carriedPrompts(dir)
	if err != nil {
		return "", err
	}
	info := commitInfo{
		Version:  version,
		Message:  in.message,
		Prompts:  append(prompts, in.prompts...),
		Model:    in.model,
		Changes:  in.changes,
		Assemble: assemble,
		Render:   render,
		SavedAt:  cmp.Or(in.savedAt, time.Now().UTC().Format(time.RFC3339)),
		Meta:     in.meta,
		Archived: in.archived,
	}
	if err := writeJSON(filepath.Join(dir, commitFile), info); err != nil {
		return "", err
	}

	if _, err := gitx.Run(dir, "add", commitFile); err != nil {
		return "", err
	}
	if _, err := gitx.Run(dir, saveCommit(dir, version, in)...); err != nil {
		return "", err
	}
	if _, err := gitx.Run(dir, "update-ref", versionRefs(dir)+version, "HEAD", ""); err != nil {
		return "", err
	}
	if err := dropCarry(dir); err != nil {
		return "", err
	}
	if err := settleComments(dir, version, in.resolves); err != nil {
		return "", fmt.Errorf("saved %s, but the comments weren't updated: %w", version, err)
	}
	fmt.Printf("saved %s (%d files, %d binaries)\n", versionName(currentBranch(dir), version), len(files), len(assets))
	tellToPush(dir)
	return version, nil
}

// checkFiles holds what a save found to --change's files and the project layout, and returns notes
// on what is out of place. A replayed version isn't judged again, and an archive folder has no layout.
func checkFiles(in saveInput, cfg config, files []walk.File) ([]string, error) {
	if in.replay {
		return nil, nil
	}
	if err := checkSources(in.changes, files); err != nil {
		return nil, err
	}
	if cfg.Layout == layoutArchive {
		return nil, nil
	}
	return checkLayout(files)
}

// untrackMedia drops from git's index each path that is media now. A file git tracked as text that
// became binary is in the store from now on; .gitignore alone doesn't stop git tracking what it
// already tracks, so git would keep a second copy. The file stays in the folder.
func untrackMedia(dir string, assets map[string]asset) error {
	tracked, err := gitx.Run(dir, "ls-files", "-z")
	if err != nil {
		return err
	}
	var drop []string
	for _, p := range gitx.SplitZ(tracked) {
		if _, ok := assets[p]; ok {
			drop = append(drop, p)
		}
	}
	for batch := range slices.Chunk(drop, 500) {
		if _, err := gitx.Run(dir, append([]string{"--literal-pathspecs", "rm", "-q", "--cached", "--"}, batch...)...); err != nil {
			return err
		}
	}
	return nil
}

// saveCommit is the git command that commits version. A save stopped after its commit and before its
// tag left that commit on HEAD with no number; this one takes its place, so no version is saved on
// top of a commit that isn't one.
func saveCommit(dir, version string, in saveInput) []string {
	commit := append(fallbackIdentity(dir), "commit", "-q", "-m", version+": "+in.message, "-m", describe(in.changes))
	if stoppedSave(dir, version) {
		return append(commit, "--amend")
	}
	return commit
}

// stoppedSave says whether HEAD is the commit of a save of version that was stopped before its tag:
// its record names version, and its one parent is the newest version.
func stoppedSave(dir, version string) bool {
	refs := versionRefs(dir)
	n, err := newestOn(dir, refs)
	if err != nil || n == 0 {
		return false
	}
	line, err := gitx.Run(dir, "rev-list", "--parents", "-n", "1", "HEAD")
	parents := strings.Fields(line)
	info, infoErr := commitAt(dir, "HEAD")
	return err == nil && infoErr == nil && info.Version == version && len(parents) == 2 && sameCommit(dir, refs, n, parents[1])
}

// unversioned says whether HEAD isn't the newest version of the branch the folder is on: a merge a
// sync committed with nothing to render. Push sends only versions, so a save makes it one.
func unversioned(dir string) bool {
	refs := versionRefs(dir)
	n, err := newestOn(dir, refs)
	if err != nil || n == 0 {
		return false
	}
	_, err = gitx.Run(dir, "diff", "--quiet", refs+tagOf(n), "HEAD")
	return err != nil
}

// refuseMain refuses, in a collaborator's folder on main, a command that would add to main or leave
// work there only a save on main could keep: only the video's owner adds to main, by merging branches.
// done finishes its message ("saved").
func refuseMain(dir, done string) error {
	if currentBranch(dir) == "main" && gitx.Config(dir, "v2.role") == "collaborator" {
		return fmt.Errorf("nothing %s: %s; `v2 propose` on it asks the owner to merge it", done, ownersMain)
	}
	return nil
}

// ownersMain is the rule refuseMain keeps, and what a collaborator does instead.
const ownersMain = "on this video only its owner adds to main, by merging branches. Make a branch for your work with `v2 branch <name>` (unsaved changes come along) and save there"

// tellToPush says to push when the project has a link and the folder is on main. An agent in a new session knows of the link
// only from this line, and treated softer wording as something to offer the user.
func tellToPush(dir string) {
	if gitx.Config(dir, "v2.video") != "" && currentBranch(dir) == "main" {
		fmt.Println("this project has a link on v2.video, which the user asked for earlier: run `v2 push` now so it shows this version, don't ask first")
	}
}

// nothingChanged ends a save that found no file to save. It makes no version, so anything the flags
// asked for is recorded against the last version or the save fails: exit 0 must never mean "dropped".
func nothingChanged(dir string, in saveInput, cfg config, assets map[string]asset) error {
	render := filepath.ToSlash(in.render)
	if _, ok := assets[render]; !ok {
		render = ""
	}
	if in.assemble != "" || render != "" || len(in.resolves) > 0 {
		versions, err := listVersions(dir)
		if err != nil {
			return err
		}
		if len(versions) > 0 {
			last := versions[len(versions)-1]
			if err := refuseUnrecorded(dir, last, render, in.assemble, cfg); err != nil {
				return err
			}
			if len(in.resolves) > 0 {
				return resolveInLast(dir, last, in.resolves)
			}
		}
	}
	fmt.Println("nothing changed since the last save")
	return nil
}

// refuseUnrecorded fails a save that made no version when --render or --assemble asked for
// something the last version doesn't hold. A version's commit.json is never rewritten, and a pushed
// one is already on the site. A flag the config already holds can't be fixed by setting it: the
// agent must drop it instead.
func refuseUnrecorded(dir, last, render, assemble string, cfg config) error {
	info, err := commitAt(dir, versionRefs(dir)+last)
	if err != nil {
		return err
	}
	var flags, keys, held []string
	unrecorded := func(flag, key, got, recorded, inConfig string) {
		switch got {
		case "", recorded:
		case inConfig:
			held = append(held, flag)
		default:
			flags, keys = append(flags, flag), append(keys, key)
		}
	}
	unrecorded("--render", `"render"`, render, info.Render, filepath.ToSlash(cfg.Render))
	unrecorded("--assemble", `"assemble"`, assemble, info.Assemble, cfg.Assemble)
	if len(flags) > 0 {
		return fmt.Errorf("nothing saved: no file changed since %s, so %s %s NOT recorded; set %s in %s and save again", last, strings.Join(flags, " and "), wasWere(flags), strings.Join(keys, " and "), configFile)
	}
	if len(held) > 0 {
		return fmt.Errorf("nothing saved: no file changed since %s, so %s %s NOT recorded, and %s already says the same; save again without %s (the next save that changes a file records it)", last, strings.Join(held, " and "), wasWere(held), configFile, strings.Join(held, " and "))
	}
	return nil
}

func wasWere(flags []string) string {
	if len(flags) > 1 {
		return "were"
	}
	return "was"
}

// fallbackIdentity is the identity to commit as when git has none and can't guess one, as on a Linux
// box whose hostname has no domain; nil when git has one.
func fallbackIdentity(dir string) []string {
	if _, err := gitx.Run(dir, "var", "GIT_COMMITTER_IDENT"); err == nil {
		return nil
	}
	return []string{"-c", "user.name=v2", "-c", "user.email=v2@localhost"}
}

func storeMedia(dir string, files []walk.File) (map[string]asset, error) {
	objects := objectsDir(dir)
	assets := map[string]asset{}
	for _, f := range files {
		if !f.Binary {
			continue
		}
		// The hash cache can know a file whose object is gone (a wiped store): store it again.
		if !store.Has(objects, f.Sha256) {
			if _, err := store.Put(objects, filepath.Join(dir, f.Path)); err != nil {
				return nil, err
			}
		}
		source := "derived"
		if strings.HasPrefix(f.Path, "assets/imported/") {
			source = "imported"
		}
		assets[f.Path] = asset{f.Sha256, f.Size, source}
	}
	return assets, nil
}

// checkStaged holds the staged files to the same rule clone, sync and switch read, so nothing is
// saved that a clone couldn't bring back, and refuses a folder git would save as a pointer to another
// repository. What an older v2 tracked inside .v2 is dropped instead of refused: the file stays in
// the folder, and the next save makes a version that comes back.
func checkStaged(dir string) error {
	nested, err := nestedRepos(dir)
	if err != nil {
		return err
	}
	if len(nested) > 0 {
		_, _ = gitx.Run(dir, "reset", "-q")
		return fmt.Errorf("nothing saved: %s has its own git repository (a starter ran git init there), so its files wouldn't be saved; delete %s/.git and save again", nested[0], nested[0])
	}
	dropped, err := untrackV2(dir)
	if err != nil {
		return err
	}
	if len(dropped) > 0 {
		fmt.Fprintf(os.Stderr, "warning: these aren't saved any more, because a folder can't be cloned with anything but v2's own records in .v2:\n  %s\nThey stay in your folder.\n", strings.Join(firstTen(dropped), "\n  "))
	}
	staged, err := gitx.Run(dir, "write-tree")
	if err != nil {
		return err
	}
	why, err := refusedTree(dir, strings.TrimSpace(staged))
	if err != nil {
		return err
	}
	if why != "" {
		_, _ = gitx.Run(dir, "reset", "-q")
		return fmt.Errorf("nothing saved: %s; v2 couldn't bring it back into a folder, so change it and save again", why)
	}
	return nil
}

// nestedRepos lists staged folders that are git repositories of their own:
// git would store a pointer to that repository instead of its files.
func nestedRepos(dir string) ([]string, error) {
	staged, err := gitx.Run(dir, "ls-files", "--stage")
	if err != nil {
		return nil, err
	}
	const gitlinkMode = "160000 "
	var nested []string
	for line := range strings.SplitSeq(staged, "\n") {
		if strings.HasPrefix(line, gitlinkMode) {
			_, path, _ := strings.Cut(line, "\t")
			nested = append(nested, path)
		}
	}
	return nested, nil
}

// checkRender warns when the last version had a render, or out/ has a video under another name:
// early saves have none yet.
func checkRender(render string, assets, oldAssets map[string]asset, version string) string {
	if render == "" {
		return ""
	}
	render = filepath.ToSlash(render)
	if _, ok := assets[render]; ok {
		return render
	}
	paths := slices.Sorted(maps.Keys(assets))
	other := slices.IndexFunc(paths, func(p string) bool { return strings.HasPrefix(p, "out/") })
	switch _, had := oldAssets[render]; {
	case had:
		fmt.Fprintf(os.Stderr, "warning: the render %s was in the last version but is missing now, so %s has no video; render it and save again\n", render, version)
	case other >= 0:
		fmt.Fprintf(os.Stderr, "warning: %s has no video: the render is set to %s, which doesn't exist, but %s does; if that's the render, set \"render\" to it in %s and save again\n", version, render, paths[other], configFile)
	}
	return ""
}

// checkSources refuses a --change that names a file this version doesn't have,
// so the versions page never points at something that isn't there.
func checkSources(changes []change, files []walk.File) error {
	have := map[string]bool{}
	for _, f := range files {
		have[f.Path] = true
	}
	for _, c := range changes {
		if c.Src != "" && !have[filepath.ToSlash(filepath.Clean(c.Src))] {
			return fmt.Errorf("nothing saved: --change names %s, which isn't in the project; use the file's path from the project folder, e.g. src/Titles.tsx or assets/generated/vo.mp3", c.Src)
		}
	}
	return nil
}
