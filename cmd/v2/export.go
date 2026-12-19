package main

// v2 export: write one version, or one folder of it, into a new folder, without touching the project
// folder. Media comes from the store as clones where the disk can, and every file is checked against
// its hash before the new folder appears.

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // git names objects by sha1; this checks bytes against that name, not a secret
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/agentnativeinc/v2/internal/gitx"
	"github.com/agentnativeinc/v2/internal/store"
	"github.com/agentnativeinc/v2/internal/walk"
	"github.com/spf13/cobra"
)

func exportCmd() *cobra.Command {
	var folder, sub string
	var meta []string
	c := &cobra.Command{
		Use:   "export (<vN> | --meta key=value) <dest-dir>",
		Short: "Write a version, or one folder of it, into a new folder; the project folder stays as it is",
		Example: "  v2 export v3 ~/Desktop/old-cut\n" +
			"  v2 export --meta id=R12 /tmp/r12 --folder <archive> --path r12 --json",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			want, err := parseMeta(meta)
			if err != nil {
				return err
			}
			version := ""
			switch {
			case len(want) > 0 && len(args) == 1:
			case len(want) == 0 && len(args) == 2:
				version = args[0]
			default:
				return codedError{code: "usage", err: errors.New("give a version and a folder (`v2 export v3 <dest-dir>`), or --meta key=value and a folder")}
			}
			r, err := runExport(cmp.Or(folder, "."), version, want, args[len(args)-1], sub)
			if err != nil {
				return err
			}
			if done, err := emit(r); done || err != nil {
				return err
			}
			fmt.Printf("exported %s to %s (%d files, %d media, every one checked)\n", r.Name, r.Dest, r.Files, r.MediaFiles)
			return nil
		},
	}
	c.Flags().StringVar(&folder, "folder", "", "the project or archive folder (default: the one you are in)")
	c.Flags().StringVar(&sub, "path", "", "export only this folder of the version, like r12")
	c.Flags().StringArrayVar(&meta, "meta", nil, "pick the newest version whose meta has key=value, repeatable (all must match)")
	return withJSON(c)
}

// exportResult is `v2 export --json`'s result.
type exportResult struct {
	Version    string            `json:"version"`
	Name       string            `json:"name"`
	Branch     string            `json:"branch"`
	Dest       string            `json:"dest"`
	Path       string            `json:"path"`
	Files      int               `json:"files"`
	TextFiles  int               `json:"text_files"`
	MediaFiles int               `json:"media_files"`
	Bytes      int64             `json:"bytes"`
	Meta       map[string]string `json:"meta"`
}

func runExport(folder, version string, want map[string]string, dest, sub string) (exportResult, error) {
	dir, err := findProject(folder)
	if err != nil {
		return exportResult{}, err
	}
	if version, err = pickVersion(dir, version, want); err != nil {
		return exportResult{}, err
	}
	if sub != "" {
		if sub = filepath.ToSlash(filepath.Clean(sub)); sub == "." {
			sub = ""
		} else if !insideProject(sub) {
			return exportResult{}, codedError{code: "usage", err: fmt.Errorf("--path %s isn't a folder inside the project", sub)}
		}
	}
	destAbs, err := emptyDest(dir, dest)
	if err != nil {
		return exportResult{}, err
	}
	rev := versionRefs(dir) + version
	info, err := commitAt(dir, rev)
	if err != nil {
		return exportResult{}, err
	}
	branch := currentBranch(dir)
	r := exportResult{Version: version, Name: versionName(branch, version), Branch: branch, Dest: destAbs, Path: sub, Meta: info.Meta}
	if r.Meta == nil {
		r.Meta = map[string]string{}
	}

	tmp := destAbs + ".v2tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return exportResult{}, err
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return exportResult{}, err
	}
	if err := writeVersion(dir, rev, sub, tmp, isArchive(dir), &r); err != nil {
		return exportResult{}, errors.Join(err, os.RemoveAll(tmp))
	}
	if r.Files == 0 && sub != "" {
		return exportResult{}, errors.Join(codedError{code: "not_found", err: fmt.Errorf("%s has nothing in %s", r.Name, sub)}, os.RemoveAll(tmp))
	}
	// An empty dest the caller made gives way to the export; os.Remove removes only an empty folder.
	if err := os.Remove(destAbs); err != nil && !os.IsNotExist(err) {
		return exportResult{}, errors.Join(err, os.RemoveAll(tmp))
	}
	if err := os.Rename(tmp, destAbs); err != nil {
		return exportResult{}, errors.Join(err, os.RemoveAll(tmp))
	}
	return r, nil
}

// pickVersion is version, checked, or the newest version whose meta holds every pair in want.
func pickVersion(dir, version string, want map[string]string) (string, error) {
	if len(want) > 0 {
		found, err := versionsWithMeta(dir, want)
		if err != nil {
			return "", err
		}
		if len(found) == 0 {
			return "", codedError{code: "not_found", err: errors.New("no version has that --meta; `v2 log --json` lists each one's meta")}
		}
		return found[len(found)-1], nil
	}
	versions, err := listVersions(dir)
	if err != nil {
		return "", err
	}
	if !slices.Contains(versions, version) {
		return "", codedError{code: "not_found", err: fmt.Errorf("no version %s; run `v2 log` to see versions", version)}
	}
	return version, nil
}

// emptyDest is dest as a full path, if it's a folder export may fill: one that doesn't exist yet, or
// an empty one, outside the project.
func emptyDest(dir, dest string) (string, error) {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return "", err
	}
	if inside(abs, dir) || inside(dir, abs) {
		return "", codedError{code: "usage", err: fmt.Errorf("%s is inside the project folder or holds it; export to a folder outside it", dest)}
	}
	fi, err := os.Lstat(abs)
	switch {
	case os.IsNotExist(err):
		return abs, nil
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", codedError{code: "dest_not_empty", err: fmt.Errorf("%s is a file; export to a new or empty folder", dest)}
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	if len(entries) > 0 {
		return "", codedError{code: "dest_not_empty", err: fmt.Errorf("%s isn't empty; export to a new or empty folder", dest)}
	}
	return abs, nil
}

// writeVersion writes the files of rev under sub ("" for all) into out, counting them in r. v2's own
// records stay out, and in an archive also the ignore files v2 wrote at its top.
func writeVersion(dir, rev, sub, out string, archive bool, r *exportResult) error {
	keep := func(p string) (string, bool) {
		if strings.HasPrefix(p, ".v2/") || walk.AppleDouble(p) || archive && (p == ".gitignore" || p == ".v2ignore") {
			return "", false
		}
		if sub == "" {
			return p, true
		}
		return strings.CutPrefix(p, sub+"/")
	}
	if err := writeText(dir, rev, out, archive, keep, r); err != nil {
		return err
	}
	return writeMedia(dir, rev, out, keep, r)
}

// writeText writes rev's files from git that keep keeps, each checked against its git object id.
func writeText(dir, rev, out string, archive bool, keep func(string) (string, bool), r *exportResult) error {
	entries, err := lsTree(dir, rev)
	if err != nil {
		return err
	}
	var texts []treeEntry
	var oids []string
	for _, e := range entries {
		rel, ok := keep(e.path)
		if !ok || e.mode == "160000" {
			continue
		}
		if !insideProject(e.path) {
			return fmt.Errorf("%s holds %q, which isn't a path inside a folder", r.Name, e.path)
		}
		texts = append(texts, treeEntry{mode: e.mode, object: e.object, path: rel})
		oids = append(oids, e.object)
	}
	return gitx.Blobs(dir, oids, func(i int, data []byte) error {
		e := texts[i]
		if got := gitObjectID(data, len(e.object)); got != e.object {
			return fmt.Errorf("%s: git's copy is corrupted (its bytes hash to %s, not %s)", e.path, got, e.object)
		}
		target := filepath.Join(out, filepath.FromSlash(e.path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil || archive && path.Base(e.path) == emptyFolderMark {
			return err
		}
		r.Files, r.TextFiles, r.Bytes = r.Files+1, r.TextFiles+1, r.Bytes+int64(len(data))
		switch e.mode {
		case "120000":
			return os.Symlink(string(data), target)
		case "100755":
			return os.WriteFile(target, data, 0o755)
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// writeMedia writes rev's media that keep keeps from the store, each checked against its sha256.
func writeMedia(dir, rev, out string, keep func(string) (string, bool), r *exportResult) error {
	media, err := assetsAt(dir, rev)
	if err != nil {
		return err
	}
	objects := objectsDir(dir)
	for _, p := range slices.Sorted(maps.Keys(media)) {
		rel, ok := keep(p)
		if !ok {
			continue
		}
		a := media[p]
		if !insideProject(p) {
			return fmt.Errorf("%s holds %q, which isn't a path inside a folder", r.Name, p)
		}
		if !store.Has(objects, a.Sha256) {
			return codedError{code: "missing_media", err: fmt.Errorf("%s of %s isn't in this folder's store (.v2/objects); nothing was exported", p, r.Name)}
		}
		// Get clones the object and checks the clone's sha256 before it takes the file's name.
		if err := store.Get(objects, a.Sha256, filepath.Join(out, filepath.FromSlash(rel))); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		r.Files, r.MediaFiles, r.Bytes = r.Files+1, r.MediaFiles+1, r.Bytes+a.Size
	}
	return nil
}

// gitObjectID is the id git gives a blob holding data: sha1, or sha256 in a repository that uses it
// (a 64-character id).
func gitObjectID(data []byte, idLen int) string {
	header := fmt.Sprintf("blob %d\x00", len(data))
	if idLen == 64 {
		h := sha256.New()
		h.Write([]byte(header))
		h.Write(data)
		return hex.EncodeToString(h.Sum(nil))
	}
	h := sha1.New() //nolint:gosec // git's object id, see the import
	h.Write([]byte(header))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
