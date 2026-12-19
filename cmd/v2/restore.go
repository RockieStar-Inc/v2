package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/agentnativeinc/v2/internal/gitx"
	"github.com/agentnativeinc/v2/internal/store"
	"github.com/agentnativeinc/v2/internal/walk"
)

// restoreResult is `v2 restore --json`'s result. Version is the new version that holds the restored
// files, or empty when the folder already was in that state.
type restoreResult struct {
	Restored string `json:"restored"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	NewName  string `json:"new_name"`
	Branch   string `json:"branch"`
}

// runRestore brings the folder back to version v exactly, then saves that as a new version.
// It refuses to run while there are unsaved changes.
// History only moves forward: every version stays restorable.
func runRestore(dir, v string) error {
	dir, err := findProject(dir)
	if err != nil {
		return err
	}
	versions, err := listVersions(dir)
	if err != nil {
		return err
	}
	rev := versionRefs(dir) + v
	if !slices.Contains(versions, v) {
		return codedError{code: "not_found", err: fmt.Errorf("no version %s; run `v2 log` to see versions", v)}
	}
	if err := refuseMain(dir, "restored"); err != nil {
		return err
	}
	again := "restore " + v
	// Run again after it was stopped, it finishes: the files it half moved aren't the user's changes.
	if stoppedMove(dir) == again {
		if err := refuseUnmoved(dir, "finish `v2 "+again+"`", again); err != nil {
			return err
		}
	} else {
		if err := refuseSync(dir, "restored"); err != nil {
			return err
		}
		// A change that makes a file what it is at v is one the restore makes too: a restore stopped
		// before its save left the files that way, and running it again finishes it.
		dirty, err := unmoved(dir, []string{rev})
		if err != nil {
			return err
		}
		if err := refuseDirty(dir, dirty, again, again); err != nil {
			return err
		}
	}
	if _, err := refuseBehind(dir, "restored", again, false); err != nil {
		return err
	}

	// v's render and assemble may have come from flags, which its config doesn't hold.
	was, err := commitAt(dir, rev)
	if err != nil {
		return err
	}
	if err := moveTo(dir, rev, again, again); err != nil {
		return err
	}
	// The files are v's now: saving them is what restore does next, whoever runs the save.
	if err := endMove(dir); err != nil {
		return err
	}

	newVersion, err := saveVersion(dir, saveInput{message: "restore " + v, changes: []change{{Text: "restored " + v + " exactly"}}, assemble: was.Assemble, render: was.Render})
	if err != nil {
		return err
	}
	branch := currentBranch(dir)
	result := restoreResult{Restored: v, Name: versionName(branch, v), Version: newVersion, Branch: branch}
	if newVersion != "" {
		result.NewName = versionName(branch, newVersion)
	}
	if done, err := emit(result); done || err != nil {
		return err
	}
	if newVersion == "" {
		fmt.Printf("already at %s's state; nothing to restore\n", versionName(branch, v))
	} else {
		fmt.Printf("restored %s (saved as %s)\n", versionName(branch, v), versionName(branch, newVersion))
	}
	return nil
}

// A command that moves the folder's files (switch, a branch from an older version, a local merge,
// restore, sync) notes itself in .git/v2-move as the files start to change, with the commit they go
// to, and forgets it once the files, HEAD and the versions are all where it puts them. Stopped in
// between, the half-moved files would pass for the user's own changes, and saving them would make a
// version of a mix nobody made. So running the same command again finishes the move, and every other
// command that would take those files for the user's refuses until then (refuseSync). The rerun still
// refuses a change made since that leaves a file as neither HEAD nor a commit it was going to has it
// (refuseUnmoved): that is the user's. Stopped before any file changed (offline, a failed download,
// corrupt media), it leaves no note, and nothing is partly moved.

// movePath is the file that names the move under way: `v2 again` on its first line, then each commit
// the files were moving to, one per line.
func movePath(dir string) (string, error) { return gitPath(dir, "v2-move") }

// startMove notes that `v2 again` is moving the folder's files to rev. A note of the same command,
// left by a run of it that was stopped, keeps the commits it named: the files may still be theirs.
func startMove(dir, again, rev string) error {
	path, err := movePath(dir)
	if err != nil {
		return err
	}
	commit, err := gitx.Run(dir, "rev-parse", rev+"^{commit}")
	if err != nil {
		return err
	}
	lines := []string{again}
	if stoppedMove(dir) == again {
		lines = append(lines, moveTargets(dir)...)
	}
	if commit = strings.TrimSpace(commit); !slices.Contains(lines[1:], commit) {
		lines = append(lines, commit)
	}
	return walk.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"))
}

// moveTargets is the commits a stopped move was moving the files to.
func moveTargets(dir string) []string {
	path, err := movePath(dir)
	if err != nil {
		return nil
	}
	b, _ := os.ReadFile(path)
	_, rest, _ := strings.Cut(string(b), "\n")
	return strings.Fields(rest)
}

// refuseUnmoved refuses to do what, like "finish `v2 switch main`", over a stopped move whose files
// were changed since in a way the move didn't change them. again is the command to run afterwards.
func refuseUnmoved(dir, what, again string) error {
	dirty, err := unmoved(dir, moveTargets(dir))
	if err != nil || len(dirty) == 0 {
		return err
	}
	return fmt.Errorf("can't %s: %d change(s) made since it stopped would be lost:\n  %s\nCopy them out of the folder and undo them here, then run `v2 %s` again", what, len(dirty), strings.Join(firstTen(dirty), "\n  "), again)
}

// unmoved is the folder's changes from HEAD that leave a file as none of revs has it either, like
// "M src/Video.tsx": the changes a move to revs didn't make. .v2/commit.json is never one, since every
// save writes it anew, nor is the folder's own .v2ignore, which a move keeps.
func unmoved(dir string, revs []string) ([]string, error) {
	revs = append([]string{"HEAD"}, revs...)
	texts := make([]map[string]string, len(revs))
	media := make([]map[string]asset, len(revs))
	for i, rev := range revs {
		entries, err := lsTree(dir, rev)
		if err != nil {
			return nil, err
		}
		texts[i] = map[string]string{}
		for _, e := range entries {
			texts[i][e.path] = e.object
		}
		if media[i], err = assetsAt(dir, rev); err != nil {
			return nil, err
		}
	}
	onDisk, err := diskMedia(dir)
	if err != nil {
		return nil, err
	}
	isMedia := maps.Clone(onDisk)
	for _, m := range media {
		maps.Copy(isMedia, m)
	}
	var dirty []string
	for _, p := range slices.Sorted(maps.Keys(isMedia)) {
		dirty = appendUnmoved(dirty, p, onDisk[p].Sha256, media, func(m map[string]asset) string { return m[p].Sha256 })
	}
	paths, err := changedText(dir)
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		if _, ok := isMedia[p]; ok {
			continue
		}
		now, err := diskObject(dir, p)
		if err != nil {
			return nil, err
		}
		dirty = appendUnmoved(dirty, p, now, texts, func(t map[string]string) string { return t[p] })
	}
	return dirty, nil
}

// appendUnmoved adds p to dirty, as "M p", "+ p" or "- p", when its state now ("" for none) is none of
// the states of p that at gives for each of revs.
func appendUnmoved[T any](dirty []string, p, now string, revs []T, at func(T) string) []string {
	someHave := false
	for _, rev := range revs {
		if at(rev) == now {
			return dirty
		}
		someHave = someHave || at(rev) != ""
	}
	switch {
	case now == "":
		return append(dirty, "- "+p)
	case !someHave:
		return append(dirty, "+ "+p)
	}
	return append(dirty, "M "+p)
}

// changedText is every path git lists as changed from HEAD, besides .v2/commit.json, the Mac's ._
// files and the folder's own .v2ignore.
func changedText(dir string) ([]string, error) {
	out, err := gitx.Run(dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	// A rename or copy (R or C) is followed by one more entry: the old path.
	var paths []string
	entries := gitx.SplitZ(out)
	for i := 0; i < len(entries); i++ {
		if len(entries[i]) < 4 {
			continue
		}
		code, p := entries[i][:2], entries[i][3:]
		if (code[0] == 'R' || code[0] == 'C') && i+1 < len(entries) {
			i++
			paths = append(paths, entries[i])
		}
		_, err := os.Lstat(filepath.Join(dir, p))
		if p != commitFile && !walk.AppleDouble(p) && (p != ".v2ignore" || err != nil) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// diskObject is the git object id file p in the folder would be saved as, or "" when there is none.
func diskObject(dir, p string) (string, error) {
	path := filepath.Join(dir, p)
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	out, err := gitx.Run(dir, "hash-object", "--", p)
	if fi.Mode()&os.ModeSymlink != 0 {
		var target string
		if target, err = os.Readlink(path); err == nil {
			out, err = gitx.RunInput(dir, target, "hash-object", "--stdin")
		}
	}
	return strings.TrimSpace(out), err
}

// endMove forgets the move under way: the folder is where it was going.
func endMove(dir string) error {
	path, err := movePath(dir)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// stoppedMove is the command whose move was stopped before it finished ("switch new-intro"), or "".
func stoppedMove(dir string) string {
	path, err := movePath(dir)
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(path)
	again, _, _ := strings.Cut(string(b), "\n")
	return again
}

// firstTen is lines, cut to ten with a last line saying how many more there are.
func firstTen(lines []string) []string {
	if len(lines) <= 10 {
		return lines
	}
	return append(slices.Clone(lines[:10]), fmt.Sprintf("... and %d more", len(lines)-10))
}

// moveTo puts the folder in rev's state exactly, media included. what names the move in its errors,
// like "restore v1", and again is the command that finishes it ("restore v1").
func moveTo(dir, rev, what, again string) error {
	// Before anything is written: an older v2 could save a path this one won't write, and git would stop
	// halfway through the folder.
	why, err := refusedTree(dir, rev)
	if err != nil {
		return err
	}
	if why != "" {
		return fmt.Errorf("can't %s: %s", what, why)
	}
	current, err := readAssets(dir)
	if err != nil {
		return err
	}
	target, err := assetsAt(dir, rev)
	if err != nil {
		return err
	}
	info, err := commitAt(dir, rev)
	if err != nil {
		return err
	}
	if err := fetchMissing(dir, what, target, info.Render); err != nil {
		return err
	}
	// A render v2.video no longer keeps (it drops the videos of a branch's earlier versions once the
	// branch is merged) comes back as files only: the old video at its path goes, and the user renders it again.
	render, gone := target[info.Render]
	if gone = gone && !store.Has(objectsDir(dir), render.Sha256); gone {
		delete(target, info.Render)
	}
	// Media is fetched first, so nothing in the folder changes if an object is missing or corrupt.
	fetched, err := fetchMedia(dir, what, current, target)
	defer removeTemps(fetched)
	if err != nil {
		return err
	}

	// What git ignores now (a .env with API keys, caches) must stay ignored after rev's
	// .gitignore comes back, or the next save would commit it.
	ignoredNow, err := gitx.IgnoredOthers(dir, "--exclude-standard")
	if err != nil {
		return err
	}
	// .v2ignore only grows: another version's copy must not stop ignoring what's ignored now.
	v2ignore, err := os.ReadFile(filepath.Join(dir, ".v2ignore"))
	hadV2ignore := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	// The files change from here on.
	if err := startMove(dir, again, rev); err != nil {
		return err
	}
	if err := removeMedia(dir, current, target); err != nil {
		return err
	}
	// --no-overlay is restore's default: text files that rev doesn't have are removed too. The Mac's ._
	// files an old version tracks are left as they are, like clone leaves them.
	if _, err := gitx.Run(dir, "restore", "--source="+rev, "--staged", "--worktree", "--", ".", ":(exclude,glob)**/._*", ":(exclude,glob)**/._*/**"); err != nil {
		return err
	}
	restored := map[string]string{}
	for path, tmp := range fetched {
		if err := os.Rename(tmp, filepath.Join(dir, path)); err != nil {
			return fmt.Errorf("%s stopped halfway at %s; run the same command again to finish it: %w", what, path, err)
		}
		restored[path] = target[path].Sha256
	}
	if err := walk.Remember(dir, restored); err != nil {
		return err
	}
	if hadV2ignore {
		if err := walk.WriteFile(filepath.Join(dir, ".v2ignore"), v2ignore); err != nil {
			return err
		}
	}
	if err := keepIgnored(dir, ignoredNow); err != nil {
		return err
	}
	if gone {
		fmt.Printf("%s: its video %s wasn't kept on v2.video, so it isn't back. Render the video again, then `v2 save`\n", what, info.Render)
	}
	return nil
}

// refuseUnsaved refuses to do what, like "restore v1", while the folder has unsaved changes. again is
// the command that does it, without the leading `v2`: "switch main" for what reads "switch to main".
func refuseUnsaved(dir, what, again string) error {
	dirty, err := unsaved(dir)
	if err != nil {
		return err
	}
	return refuseDirty(dir, dirty, what, again)
}

// refuseDirty is refuseUnsaved's refusal for the unsaved changes dirty, if there are any.
func refuseDirty(dir string, dirty []string, what, again string) error {
	if len(dirty) == 0 {
		return nil
	}
	shown := firstTen(dirty)
	saveThem := "Save them first with `v2 save -m \"...\" --change \"...\"`"
	if refuseMain(dir, "") != nil {
		saveThem = "Saving them here is refused: " + ownersMain
	}
	return fmt.Errorf("can't %s: %d unsaved change(s) would be lost:\n  %s\n"+
		"%s, then run `v2 %s` again.",
		what, len(dirty), strings.Join(shown, "\n  "), saveThem, again)
}

func fetchMedia(dir, what string, current, target map[string]asset) (map[string]string, error) {
	fetched := map[string]string{}
	for _, path := range slices.Sorted(maps.Keys(target)) {
		if current[path].Sha256 == target[path].Sha256 {
			continue
		}
		if !writable(dir, path) {
			return fetched, fmt.Errorf("can't %s, nothing was changed: %s goes through a link or isn't inside the project", what, path)
		}
		tmp := filepath.Join(dir, path) + ".restore.v2tmp"
		if err := store.Get(objectsDir(dir), target[path].Sha256, tmp); err != nil {
			return fetched, fmt.Errorf("can't %s, nothing was changed: %s: %w", what, path, err)
		}
		fetched[path] = tmp
	}
	return fetched, nil
}

func removeMedia(dir string, current, target map[string]asset) error {
	for path := range current {
		if _, kept := target[path]; kept {
			continue
		}
		if err := os.Remove(filepath.Join(dir, path)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func removeTemps(tmps map[string]string) {
	for _, tmp := range tmps {
		_ = os.Remove(tmp)
	}
}

// diskMedia is the media in the folder now, by path, as the next save would list it: what is there,
// not what the newest version says.
func diskMedia(dir string) (map[string]asset, error) {
	files, err := walk.Scan(dir, store.Hash) // hash only; nothing is stored
	if err != nil {
		return nil, err
	}
	onDisk := map[string]asset{}
	for _, f := range files {
		if f.Binary {
			onDisk[f.Path] = asset{Sha256: f.Sha256}
		}
	}
	return onDisk, nil
}

// unsaved lists what changed since the last save, like "M src/Video.tsx" or "+ out/new.mp4".
func unsaved(dir string) ([]string, error) {
	saved, err := readAssets(dir)
	if err != nil {
		return nil, err
	}
	onDisk, err := diskMedia(dir)
	if err != nil {
		return nil, err
	}
	changes := assetChanges(saved, onDisk)

	// A rename or copy (R or C) is followed by one more entry: the old path.
	out, err := gitx.Run(dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	entries := gitx.SplitZ(out)
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		code, path := strings.TrimSpace(entry[:2]), entry[3:]
		if code[0] == 'R' || code[0] == 'C' {
			i++
		}
		// A move keeps the folder's own .v2ignore (moveTo), so a line added to it can't be lost by one
		// and doesn't hold one up; the next save records it. A deleted .v2ignore does come back, so
		// that still counts.
		if path == ".v2ignore" {
			if _, err := os.Lstat(filepath.Join(dir, path)); err == nil {
				continue
			}
		}
		_, isMedia := onDisk[path]
		_, isAsset := saved[path]
		if !isMedia && !isAsset && !walk.AppleDouble(path) {
			changes = append(changes, code+" "+path)
		}
	}
	return changes, nil
}
