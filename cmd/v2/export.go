package main

// v2 export: write one version, or one folder of it, into a new folder, without touching the project
// folder. Media comes from the store as clones where the disk can, and every file is checked against
// its hash before the new folder appears.

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // git names objects by sha1; this checks bytes against that name, not a secret
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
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
			want, err := parseMeta(meta) // a lookup: unlike archive add, nothing here is kept, so no secret check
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
	return withJSON(local(c))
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
	matched    bool              // something of the version is under Path, an empty folder included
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
	destAbs, wasEmptyFolder, err := emptyDest(dir, dest)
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

	// The files go to a folder named for this run only, beside dest, so the move into place is a rename
	// on one disk and nothing already there is touched.
	if err := os.MkdirAll(filepath.Dir(destAbs), 0o755); err != nil {
		return exportResult{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destAbs), filepath.Base(destAbs)+".*.v2tmp")
	if err != nil {
		return exportResult{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	out := filepath.Join(stage, "export")
	if err := os.Mkdir(out, 0o755); err != nil {
		return exportResult{}, err
	}
	if err := writeVersion(dir, rev, sub, out, isArchive(dir), &r); err != nil {
		return exportResult{}, err
	}
	if !r.matched && sub != "" {
		return exportResult{}, codedError{code: "not_found", err: fmt.Errorf("%s has nothing in %s", r.Name, sub)}
	}
	return r, publish(out, destAbs, dest, wasEmptyFolder)
}

// publish moves the checked export at out to dest. It never removes anything that appeared at dest
// since it was checked: only the empty folder the caller gave, which os.Remove takes only while empty.
func publish(out, destAbs, dest string, wasEmptyFolder bool) error {
	taken := codedError{code: "dest_not_empty", err: fmt.Errorf("%s was filled while the export ran; nothing was exported", dest)}
	if wasEmptyFolder {
		if err := os.Remove(destAbs); err != nil {
			return taken
		}
	} else if _, err := os.Lstat(destAbs); !os.IsNotExist(err) {
		return taken
	}
	if err := os.Rename(out, destAbs); err != nil {
		return errors.Join(taken, err)
	}
	return nil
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
// an empty one (wasEmptyFolder), outside the project.
func emptyDest(dir, dest string) (string, bool, error) {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return "", false, err
	}
	if inside(abs, dir) || inside(dir, abs) {
		return "", false, codedError{code: "usage", err: fmt.Errorf("%s is inside the project folder or holds it; export to a folder outside it", dest)}
	}
	fi, err := os.Lstat(abs)
	switch {
	case os.IsNotExist(err):
		return abs, false, nil
	case err != nil:
		return "", false, err
	case !fi.IsDir():
		return "", false, codedError{code: "dest_not_empty", err: fmt.Errorf("%s is a file; export to a new or empty folder", dest)}
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", false, err
	}
	if len(entries) > 0 {
		return "", false, codedError{code: "dest_not_empty", err: fmt.Errorf("%s isn't empty; export to a new or empty folder", dest)}
	}
	return abs, true, nil
}

// writeVersion writes the files of rev under sub ("" for all) into out, counting them in r. v2's own
// records stay out, and in an archive also the ignore files v2 wrote at its top. A path that is media
// comes from the store, even if an older save also left it in git.
func writeVersion(dir, rev, sub, out string, archive bool, r *exportResult) error {
	media, err := assetsAt(dir, rev)
	if err != nil {
		return err
	}
	keep := func(p string) (string, bool) {
		if strings.HasPrefix(p, ".v2/") || walk.AppleDouble(p) || archive && (p == ".gitignore" || p == ".v2ignore") {
			return "", false
		}
		rel, ok := p, sub == ""
		if !ok {
			rel, ok = strings.CutPrefix(p, sub+"/")
		}
		r.matched = r.matched || ok
		return rel, ok
	}
	if err := writeText(dir, rev, out, archive, media, keep, r); err != nil {
		return err
	}
	return writeMedia(dir, out, media, keep, r)
}

// writeText writes rev's files from git that keep keeps, each checked against its git object id.
func writeText(dir, rev, out string, archive bool, media map[string]asset, keep func(string) (string, bool), r *exportResult) error {
	entries, err := lsTree(dir, rev)
	if err != nil {
		return err
	}
	var texts []treeEntry
	var oids []string
	for _, e := range entries {
		if _, isMedia := media[e.path]; isMedia || e.mode == "160000" {
			continue
		}
		rel, ok := keep(e.path)
		if !ok {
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
		if len(e.object) != sha1.Size*2 {
			return fmt.Errorf("%s: export reads only git's sha1 object ids, and this one is %s", e.path, e.object)
		}
		if got := gitObjectID(data); got != e.object {
			return fmt.Errorf("%s: git's copy is corrupted (its bytes hash to %s, not %s); nothing was exported", e.path, got, e.object)
		}
		if archive && path.Base(e.path) == emptyFolderMark {
			return os.MkdirAll(filepath.Join(out, filepath.FromSlash(path.Dir(e.path))), 0o755)
		}
		target, err := placeable(out, e.path)
		if err != nil {
			return err
		}
		r.Files, r.TextFiles, r.Bytes = r.Files+1, r.TextFiles+1, r.Bytes+int64(len(data))
		switch e.mode {
		case "120000":
			return os.Symlink(string(data), target)
		case "100755":
			return writeNew(target, data, 0o755)
		}
		return writeNew(target, data, 0o644)
	})
}

// writeMedia writes the media that keep keeps from the store, each checked against its sha256.
func writeMedia(dir, out string, media map[string]asset, keep func(string) (string, bool), r *exportResult) error {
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
		target, err := placeable(out, rel)
		if err != nil {
			return err
		}
		// Get clones the object and checks the clone's sha256 before it takes the file's name.
		if err := store.Get(objects, a.Sha256, target); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		r.Files, r.MediaFiles, r.Bytes = r.Files+1, r.MediaFiles+1, r.Bytes+a.Size
	}
	return nil
}

// placeable is where rel goes in out, if nothing is there yet and no folder on the way is a link or a
// file. A link in the version would send a later file outside out, and on a disk that ignores case
// Notes.txt and notes.txt are one file: either way the export stops instead of writing over one.
func placeable(out, rel string) (string, error) {
	parts := strings.Split(rel, "/")
	here := out
	for i, part := range parts {
		here = filepath.Join(here, part)
		fi, err := os.Lstat(here)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return "", err
		}
		if i == len(parts)-1 || !fi.IsDir() {
			return "", fmt.Errorf("can't export %s: %s is already taken in the new folder (a link, or a name that differs only in case on this disk); nothing was exported", rel, strings.Join(parts[:i+1], "/"))
		}
	}
	target := filepath.Join(out, filepath.FromSlash(rel))
	return target, os.MkdirAll(filepath.Dir(target), 0o755)
}

// writeNew writes data to a new file at path, and fails if something is there.
func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// gitObjectID is the sha1 id git gives a blob holding data.
func gitObjectID(data []byte) string {
	h := sha1.New() //nolint:gosec // git's object id, see the import
	h.Write([]byte("blob " + strconv.Itoa(len(data)) + "\x00"))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
