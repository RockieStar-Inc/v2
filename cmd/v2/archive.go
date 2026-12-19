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
	"strings"
	"time"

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
	add.Flags().StringVar(&in.folder, "folder", "", "the archive folder; made (with v2 init --layout archive) if it isn't one yet")
	add.Flags().StringVar(&in.as, "as", "", "the folder's path inside the archive (default: its own name); an earlier copy there is replaced")
	add.Flags().StringVarP(&in.message, "message", "m", "", "the version's title (default: \"archive <path>\")")
	add.Flags().StringVar(&in.at, "time", "", "when it was made, RFC 3339 (default: now), e.g. 2026-12-19T10:04:00Z")
	add.Flags().StringArrayVar(&meta, "meta", nil, "key=value to keep with the version, repeatable; with id=<x>, adding the same id again returns its version")
	_ = add.MarkFlagRequired("folder")
	c.AddCommand(withJSON(add))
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
	return meta, refuseSecrets("--meta", mapValues(meta)...)
}

func mapValues(m map[string]string) []string {
	values := make([]string, 0, len(m))
	for _, v := range m {
		values = append(values, v)
	}
	return values
}

func runArchiveAdd(src string, in archiveInput) (archiveResult, error) {
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		return archiveResult{}, err
	}
	if fi, err := os.Stat(srcAbs); err != nil || !fi.IsDir() {
		return archiveResult{}, codedError{code: "not_found", err: fmt.Errorf("%s isn't a folder", src)}
	}
	at, err := savedAtFlag(in.at)
	if err != nil {
		return archiveResult{}, err
	}
	if err := refuseSecrets("-m", in.message); err != nil {
		return archiveResult{}, err
	}
	as, err := archivePath(cmp.Or(in.as, filepath.Base(srcAbs)))
	if err != nil {
		return archiveResult{}, err
	}
	dir, err := openArchive(in.folder)
	if err != nil {
		return archiveResult{}, err
	}
	if inside(srcAbs, dir) || inside(dir, srcAbs) {
		return archiveResult{}, codedError{code: "usage", err: fmt.Errorf("%s and the archive folder %s can't be inside each other", src, dir)}
	}
	if id, ok := in.meta["id"]; ok {
		found, err := versionsWithMeta(dir, map[string]string{"id": id})
		if err != nil {
			return archiveResult{}, err
		}
		if len(found) > 0 {
			return archived(dir, found[len(found)-1], false)
		}
	}
	if err := refuseStopped(dir); err != nil {
		return archiveResult{}, err
	}
	if err := checkArchivable(srcAbs); err != nil {
		return archiveResult{}, err
	}
	if err := replaceWithCopy(dir, srcAbs, as); err != nil {
		return archiveResult{}, err
	}
	version, err := saveVersion(dir, saveInput{
		message: cmp.Or(in.message, "archive "+as),
		changes: []change{{Text: fmt.Sprintf("archived %s as %s", filepath.Base(srcAbs), as)}},
		savedAt: at, always: true, meta: in.meta, archived: as,
	})
	if err != nil {
		return archiveResult{}, err
	}
	return archived(dir, version, true)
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

// archivePath checks --as: a path inside the archive that isn't one of v2's or git's own.
func archivePath(as string) (string, error) {
	p := filepath.ToSlash(filepath.Clean(as))
	if filepath.IsAbs(as) || p == "." || strings.HasPrefix(p, ".") || !insideProject(p) || strings.HasSuffix(p, ".v2tmp") || strings.ContainsAny(p, "\r\n") {
		return "", codedError{code: "usage", err: fmt.Errorf("--as %q: give a path inside the archive, like r12 or revisions/r12, that doesn't start with a dot", as)}
	}
	return p, nil
}

// openArchive is the archive folder at folder, made there if it isn't a v2 folder yet.
func openArchive(folder string) (string, error) {
	if strings.TrimSpace(folder) == "" {
		return "", codedError{code: "usage", err: errors.New("give the archive folder with --folder")}
	}
	dir, err := filepath.Abs(folder)
	if err != nil {
		return "", err
	}
	_, err = os.Stat(filepath.Join(dir, assetsFile))
	if os.IsNotExist(err) {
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

// checkArchivable refuses a folder that wouldn't come back exactly: one holding a git repository or
// git's own settings files, which would change what git keeps, or a name with a line break, which
// can't be written to .gitignore.
func checkArchivable(src string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		switch name := d.Name(); {
		case rel == ".":
		case walk.AppleDouble(filepath.ToSlash(rel)):
			if d.IsDir() {
				return filepath.SkipDir
			}
		case name == ".git" || name == ".gitignore" || name == ".gitattributes" || name == ".gitmodules" || name == emptyFolderMark:
			return fmt.Errorf("can't archive %s: it holds %s, and git would then leave files out or change them; remove it and add the folder again", src, rel)
		case strings.ContainsAny(name, "\r\n"):
			return fmt.Errorf("can't archive %s: %q has a line break in its name; rename it", src, rel)
		}
		return nil
	})
}

// replaceWithCopy puts a copy of src at as in the archive at dir, replacing what was there. The copy is
// made beside it first, so a copy that fails leaves the archive as it was.
func replaceWithCopy(dir, src, as string) error {
	target := filepath.Join(dir, filepath.FromSlash(as))
	if err := realFolders(dir, as); err != nil {
		return err
	}
	tmp := target + ".v2tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := copyTree(src, tmp); err != nil {
		return errors.Join(err, os.RemoveAll(tmp))
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	return os.Rename(tmp, target)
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
// space), links as links, an empty folder with emptyFolderMark in it, the Mac's ._ files left out.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel != "." && walk.AppleDouble(filepath.ToSlash(rel)) {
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
