package main

// v2 archive add: copy a folder from outside into an archive folder (v2 init --layout archive) and
// save it as a new version, in one step. An app keeps its old copies of a project there, outside the
// project itself, and gets one back with v2 export.

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/agentnativeinc/v2/internal/gitx"
	"github.com/agentnativeinc/v2/internal/store"
	"github.com/agentnativeinc/v2/internal/walk"
	"github.com/spf13/cobra"
)

func archiveCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "archive",
		Short: "Keep copies of folders from outside in an archive folder, one version each (docs/archive.md)",
		Args:  cobra.NoArgs,
	}
	var in archiveInput
	var meta []string
	add := &cobra.Command{
		Use:   "add <src-dir>",
		Short: "Copy a folder into the archive folder and save it as a new version",
		Example: "  v2 archive add ~/Movies/Demo.screenkite/review/r12 --folder ~/Library/Application\\ Support/ScreenKite/review-archive/P1 \\\n" +
			"    --as r12 -m \"revision 12\" --meta id=R12 --meta projectId=P1 --json",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var err error
			if in.meta, err = parseMeta(meta); err != nil {
				return err
			}
			r, err := runArchiveAdd(args[0], in)
			if err != nil {
				return err
			}
			if done, err := emit(r); done || err != nil {
				return err
			}
			if r.Created {
				fmt.Printf("archived %s as %s in %s: %s\n", args[0], r.Path, r.Folder, r.Version)
			} else {
				fmt.Printf("already archived as %s (id=%s); nothing changed\n", r.Version, r.Meta["id"])
			}
			return nil
		},
	}
	add.Flags().StringVar(&in.folder, "folder", "", "the archive folder (required); made (with v2 init --layout archive) if it doesn't exist or is empty")
	add.Flags().StringVar(&in.as, "as", "", "the folder's path inside the archive (default: its own name); an earlier copy there is replaced")
	add.Flags().StringVarP(&in.message, "message", "m", "", "the version's title (default: \"archive <path>\")")
	add.Flags().StringVar(&in.at, "time", "", "when it was made, RFC 3339 (default: now), e.g. 2026-12-19T10:04:00Z")
	add.Flags().StringArrayVar(&meta, "meta", nil, "key=value to keep with the version, repeatable; with id=<x>, adding the same id again returns its version")
	c.AddCommand(withJSON(local(add)))
	return c
}

type archiveInput struct {
	folder, as, message, at string
	meta                    map[string]string
}

// archiveResult is `v2 archive add --json`'s result. Created is false when --meta id named a version
// the archive already had: that version is returned and nothing changed.
type archiveResult struct {
	Version string            `json:"version"`
	Created bool              `json:"created"`
	Path    string            `json:"path"`
	Folder  string            `json:"folder"`
	SavedAt string            `json:"saved_at"`
	Meta    map[string]string `json:"meta"`
}

var metaKey = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// parseMeta reads --meta key=value pairs.
func parseMeta(pairs []string) (map[string]string, error) {
	meta := map[string]string{}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || !metaKey.MatchString(k) {
			return nil, codedError{code: "usage", err: fmt.Errorf("--meta %q: give key=value, the key made of letters, digits, _ . or -", p)}
		}
		if _, dup := meta[k]; dup {
			return nil, codedError{code: "usage", err: fmt.Errorf("--meta %s is given twice", k)}
		}
		meta[k] = v
	}
	return meta, nil
}

func mapValues(m map[string]string) []string {
	values := make([]string, 0, len(m))
	for _, v := range m {
		values = append(values, v)
	}
	return values
}

func runArchiveAdd(src string, in archiveInput) (archiveResult, error) {
	if strings.TrimSpace(in.folder) == "" {
		return archiveResult{}, codedError{code: "usage", err: errors.New("give the archive folder with --folder")}
	}
	folder, err := filepath.Abs(in.folder)
	if err != nil {
		return archiveResult{}, err
	}
	// A retry of an add that worked returns its version, even when the source is gone by now.
	if id, ok := in.meta["id"]; ok && isArchive(folder) {
		found, err := versionsWithMeta(folder, map[string]string{"id": id})
		if err != nil {
			return archiveResult{}, err
		}
		if len(found) > 0 {
			return archived(folder, found[len(found)-1], false)
		}
	}
	at, err := savedAtFlag(in.at)
	if err != nil {
		return archiveResult{}, err
	}
	if err := refuseSecrets("-m", in.message); err != nil {
		return archiveResult{}, err
	}
	if err := refuseSecrets("--meta", mapValues(in.meta)...); err != nil {
		return archiveResult{}, err
	}
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		return archiveResult{}, err
	}
	as, err := archivePath(cmp.Or(in.as, filepath.Base(srcAbs)))
	if err != nil {
		return archiveResult{}, err
	}
	// A link to the folder is archived as the folder it points at; links inside it stay links.
	root, err := filepath.EvalSymlinks(srcAbs)
	if fi, statErr := os.Stat(root); err != nil || statErr != nil || !fi.IsDir() {
		return archiveResult{}, codedError{code: "not_found", err: fmt.Errorf("%s isn't a folder", src)}
	}
	// Before anything is written: an archive inside the source would change the app's own folder.
	if inside(root, folder) || inside(folder, root) {
		return archiveResult{}, codedError{code: "usage", err: fmt.Errorf("%s and the archive folder %s can't be inside each other", src, folder)}
	}
	if err := checkArchivable(root); err != nil {
		return archiveResult{}, err
	}
	dir, err := openArchive(folder)
	if err != nil {
		return archiveResult{}, err
	}
	if err := refuseStopped(dir); err != nil {
		return archiveResult{}, err
	}
	// Only saved files may be replaced: they stay in their versions.
	dirty, err := unsaved(dir)
	if err != nil {
		return archiveResult{}, err
	}
	// The records and ignore files v2 itself wrote into a new archive aren't anyone's changes.
	dirty = slices.DeleteFunc(dirty, func(line string) bool {
		_, p, _ := strings.Cut(line, " ")
		return p == ".gitignore" || p == ".v2ignore" || strings.HasPrefix(p, ".v2/")
	})
	if len(dirty) > 0 {
		return archiveResult{}, codedError{code: "unsaved", err: fmt.Errorf("nothing archived: the archive folder %s has %d unsaved change(s), which this add could overwrite or save under its id:\n  %s\nSave them (`v2 save` in the archive folder) or undo them, then add again", dir, len(dirty), strings.Join(firstTen(dirty), "\n  "))}
	}
	version, err := addCopy(dir, root, as, saveInput{
		message: cmp.Or(in.message, "archive "+as),
		changes: []change{{Text: fmt.Sprintf("archived %s as %s", filepath.Base(srcAbs), as)}},
		savedAt: at, always: true, meta: in.meta, archived: as,
	})
	if err != nil {
		return archiveResult{}, err
	}
	return archived(dir, version, true)
}

// addCopy puts a copy of src at as in the archive at dir and saves the archive as a version. Until the
// version is recorded, the earlier copy at as and v2's records are kept, and a failure puts them back.
func addCopy(dir, src, as string, in saveInput) (string, error) {
	target := filepath.Join(dir, filepath.FromSlash(as))
	if err := realFolders(dir, as); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	// Both temporary folders end in .v2tmp, which an archive never saves, and are named for this run only.
	stage, err := os.MkdirTemp(filepath.Dir(target), filepath.Base(target)+".new.*.v2tmp")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := copyTree(src, filepath.Join(stage, "copy")); err != nil {
		return "", err
	}
	aside, err := os.MkdirTemp(filepath.Dir(target), filepath.Base(target)+".old.*.v2tmp")
	if err != nil {
		return "", err
	}
	records, err := keepRecords(dir)
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(aside))
	}
	old := filepath.Join(aside, "old")
	_, err = os.Lstat(target)
	hadOld := err == nil
	if hadOld {
		if err := os.Rename(target, old); err != nil {
			return "", errors.Join(err, os.RemoveAll(aside))
		}
	}
	before, _ := listVersions(dir)
	version, err := "", os.Rename(filepath.Join(stage, "copy"), target)
	if err == nil {
		version, err = saveVersion(dir, in)
	}
	if after, _ := listVersions(dir); err != nil && len(after) == len(before) {
		// No version was recorded: the archive goes back to how it was.
		undo := []error{err, os.RemoveAll(target)}
		if hadOld {
			undo = append(undo, os.Rename(old, target))
		}
		undo = append(undo, records.put(dir))
		return "", errors.Join(append(undo, os.RemoveAll(aside))...)
	}
	return version, errors.Join(err, os.RemoveAll(aside))
}

// savedRecords is what a save rewrites in an archive folder, kept to put back after a failed add.
type savedRecords struct {
	files map[string][]byte // path in the folder -> bytes; nil bytes for a file that wasn't there
	head  string            // the commit HEAD was on, "" for none
}

// recordFiles are the files a save writes besides the store, which only gains objects.
var recordFiles = []string{assetsFile, commitFile, ".gitignore"}

func keepRecords(dir string) (savedRecords, error) {
	r := savedRecords{files: map[string][]byte{}}
	for _, p := range recordFiles {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil && !os.IsNotExist(err) {
			return r, err
		}
		r.files[p] = b
	}
	head, err := gitx.Run(dir, "rev-parse", "-q", "--verify", "HEAD")
	if err == nil {
		r.head = strings.TrimSpace(head)
	}
	return r, nil
}

// put writes the records back, and git's index and HEAD with them.
func (r savedRecords) put(dir string) error {
	var errs []error
	for _, p := range recordFiles {
		path := filepath.Join(dir, p)
		if r.files[p] == nil {
			errs = append(errs, ignoreMissing(os.Remove(path)))
			continue
		}
		errs = append(errs, walk.WriteFile(path, r.files[p]))
	}
	if r.head == "" {
		_, err := gitx.Run(dir, "read-tree", "--empty")
		return errors.Join(append(errs, err)...)
	}
	_, err := gitx.Run(dir, "reset", "-q", r.head)
	return errors.Join(append(errs, err)...)
}

func ignoreMissing(err error) error {
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// archived is the result for version v of the archive at dir.
func archived(dir, v string, created bool) (archiveResult, error) {
	info, err := commitAt(dir, versionRefs(dir)+v)
	if err != nil {
		return archiveResult{}, err
	}
	meta := info.Meta
	if meta == nil {
		meta = map[string]string{}
	}
	return archiveResult{Version: v, Created: created, Path: info.Archived, Folder: dir, SavedAt: info.SavedAt, Meta: meta}, nil
}

// savedAtFlag is --time as a version's saved_at, in UTC; "" for now.
func savedAtFlag(at string) (string, error) {
	if at == "" {
		return "", nil
	}
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return "", codedError{code: "usage", err: fmt.Errorf("--time %q isn't an RFC 3339 time like 2026-12-19T10:04:00Z", at)}
	}
	return t.UTC().Format(time.RFC3339), nil
}

// archivePath checks --as: a path inside the archive that isn't one of v2's or git's own, and that
// no ignore rule of an archive leaves out.
func archivePath(as string) (string, error) {
	p := filepath.ToSlash(filepath.Clean(as))
	bad := filepath.IsAbs(as) || p == "." || strings.HasPrefix(p, ".") || !insideProject(p)
	for part := range strings.SplitSeq(p, "/") {
		bad = bad || refusedName(part) != ""
	}
	if bad {
		return "", codedError{code: "usage", err: fmt.Errorf("--as %q: give a path inside the archive, like r12 or revisions/r12, that doesn't start with a dot or name git's or v2's own files", as)}
	}
	return p, nil
}

// refusedName says why an archive can't keep a file or folder named name exactly, or "".
func refusedName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case slices.Contains([]string{".git", ".gitignore", ".gitattributes", ".gitmodules", ".v2", emptyFolderMark}, lower):
		return "git or v2 reads it as its own and would leave files out or change them"
	case strings.HasSuffix(lower, ".v2tmp"), name == ".DS_Store":
		return "an archive never saves it"
	case strings.ContainsAny(name, "\r\n\\"):
		return "a line break or a backslash in a name can't be saved"
	}
	return ""
}

// openArchive is the archive folder at dir, made there if it doesn't exist or is empty.
func openArchive(dir string) (string, error) {
	_, err := os.Stat(filepath.Join(dir, assetsFile))
	if os.IsNotExist(err) {
		entries, readErr := os.ReadDir(dir)
		if readErr != nil && !os.IsNotExist(readErr) {
			return "", readErr
		}
		if len(entries) > 0 {
			return "", codedError{code: "usage", err: fmt.Errorf("%s holds files and isn't a v2 archive folder; give a new or empty folder, or one made with `v2 init --layout archive`", dir)}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		if err := checkPlace(dir); err != nil {
			return "", err
		}
		err = setUpArchive(dir)
	}
	if err != nil {
		return "", err
	}
	if !isArchive(dir) {
		return "", codedError{code: "usage", err: fmt.Errorf("%s is a v2 video project, not an archive folder; give an empty folder, or one made with `v2 init --layout archive`", dir)}
	}
	return dir, nil
}

// inside says whether path is dir or inside it, links followed: on a Mac /var is /private/var.
func inside(path, dir string) bool {
	rel, err := filepath.Rel(followedPath(dir), followedPath(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// followedPath is the full path p stands for with every link followed, for as much of it as exists.
func followedPath(p string) string {
	p, _ = filepath.Abs(p)
	var rest []string
	for {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(append([]string{p}, rest...)...)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}

// checkArchivable refuses a folder that wouldn't come back exactly: one holding a git repository,
// git's or v2's own settings files, or a name an archive can't keep.
func checkArchivable(src string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		if walk.AppleDouble(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if why := refusedName(d.Name()); why != "" && d.Name() != ".DS_Store" {
			return fmt.Errorf("can't archive %s: it holds %q, and %s; rename or remove it and add the folder again", src, rel, why)
		}
		return nil
	})
}

// realFolders refuses a path inside the archive that goes through a link, so a copy can't land
// outside it.
func realFolders(dir, as string) error {
	parts := strings.Split(as, "/")
	here := dir
	for i, part := range parts {
		here = filepath.Join(here, part)
		fi, err := os.Lstat(here)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() && (i < len(parts)-1 || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular()) {
			return codedError{code: "usage", err: fmt.Errorf("--as %s goes through %s, which isn't a folder", as, strings.Join(parts[:i+1], "/"))}
		}
	}
	return nil
}

// emptyFolderMark is the empty file an archive keeps in each empty folder, because git keeps no empty
// folders. v2 export makes the folder and leaves the file out.
const emptyFolderMark = ".v2-empty-folder"

// copyTree copies the folder src to dst: files as clones where the disk can (instant, no extra
// space), links as links, an empty folder with emptyFolderMark in it, the Mac's ._ files and .DS_Store
// left out.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel != "." && (walk.AppleDouble(filepath.ToSlash(rel)) || d.Name() == ".DS_Store") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			if empty, err := emptyFolder(p); err != nil || !empty {
				return err
			}
			return os.WriteFile(filepath.Join(target, emptyFolderMark), nil, 0o644)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target) //nolint:gosec // target is in the folder this copy just made, which nothing else writes
		case d.Type().IsRegular():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if err := store.Clone(p, target); err != nil {
				return err
			}
			return os.Chmod(target, fi.Mode().Perm())
		}
		return nil // a socket or device isn't a file to keep
	})
}

// emptyFolder says whether the folder at p holds nothing an archive keeps.
func emptyFolder(p string) (bool, error) {
	entries, err := os.ReadDir(p)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !walk.AppleDouble(e.Name()) && e.Name() != ".DS_Store" {
			return false, nil
		}
	}
	return true, nil
}

// versionsWithMeta lists the versions, in number order, whose meta holds every pair in want.
func versionsWithMeta(dir string, want map[string]string) ([]string, error) {
	versions, err := listVersions(dir)
	if err != nil {
		return nil, err
	}
	refs := versionRefs(dir)
	var found []string
	for _, v := range versions {
		info, err := commitAt(dir, refs+v)
		if err != nil {
			return nil, err
		}
		match := true
		for k, w := range want {
			if got, ok := info.Meta[k]; !ok || got != w {
				match = false
				break
			}
		}
		if match {
			found = append(found, v)
		}
	}
	return found, nil
}
