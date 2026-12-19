package e2e

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runSplit runs v2 in dir and returns stdout and stderr apart, and the exit code: --json's object
// must be all of stdout.
func runSplit(t *testing.T, dir string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), gitIdentity...), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run()
	return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
}

// jsonRun runs v2 with --json, checks stdout is exactly one JSON object and the exit code is want,
// and decodes it into out.
func jsonRun(t *testing.T, dir string, want int, out any, args ...string) {
	t.Helper()
	stdout, stderr, code := runSplit(t, dir, nil, append(args, "--json")...)
	if code != want {
		t.Fatalf("%v: exit %d, want %d\nstdout: %s\nstderr: %s", args, code, want, stdout, stderr)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		t.Fatalf("%v: stdout isn't the JSON object documented: %v\n%s", args, err, stdout)
	}
	if dec.More() {
		t.Fatalf("%v: stdout holds more than one JSON object:\n%s", args, stdout)
	}
}

type jsonError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// refusedJSON runs v2 with --json, wants exit 1 and {"error":{"code":code}}, and returns the message.
func refusedJSON(t *testing.T, dir, code string, args ...string) string {
	t.Helper()
	var e jsonError
	jsonRun(t, dir, 1, &e, args...)
	if e.Error.Code != code || e.Error.Message == "" {
		t.Fatalf("%v: error %+v, want code %s", args, e.Error, code)
	}
	return e.Error.Message
}

type archiveResult struct {
	Version string            `json:"version"`
	Created bool              `json:"created"`
	Path    string            `json:"path"`
	Folder  string            `json:"folder"`
	SavedAt string            `json:"saved_at"`
	Meta    map[string]string `json:"meta"`
}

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

// bundle makes a folder like a ScreenKite project: a big video in media/ (which a video project's
// .v2ignore leaves out), a binary project file at the top, text sidecars in assets/ and out/ (which a
// video project leaves to the store whole), an empty folder, a link, a script and CRLF text.
func bundle(t *testing.T, dir string) {
	t.Helper()
	writeRandom(t, filepath.Join(dir, "media/recording.mov"), 3<<20)
	writeRandom(t, filepath.Join(dir, "project.bin"), 200<<10)
	writeRandom(t, filepath.Join(dir, "review/r12/proxy.mp4"), 1<<20)
	put(t, dir, "metadata.json", `{"projectId":"P1","title":"Demo"}`+"\n")
	put(t, dir, "metadata/cursor.json", "[1,2,3]\n")
	put(t, dir, "captions/en.srt", "1\r\n00:00:00,000 --> 00:00:01,000\r\nhi\r\n")
	put(t, dir, "assets/notes.json", "{}\n")
	put(t, dir, "out/readme.txt", "text in out\n")
	put(t, dir, "script.md", "# Script\n")
	put(t, dir, "scripts/run.sh", "#!/bin/sh\necho hi\n")
	must(t, os.Chmod(filepath.Join(dir, "scripts/run.sh"), 0o755))
	must(t, os.MkdirAll(filepath.Join(dir, "luts"), 0o755))
	must(t, os.Symlink("metadata.json", filepath.Join(dir, "meta-link.json")))
}

// sameTree fails the test unless b holds exactly a's files, folders and links, byte for byte.
func sameTree(t *testing.T, a, b string) {
	t.Helper()
	list := func(root string) map[string]string {
		got := map[string]string{}
		must(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			info, err := d.Info()
			if err != nil {
				return err
			}
			switch {
			case d.Type()&fs.ModeSymlink != 0:
				link, err := os.Readlink(p)
				got[rel] = "link " + link
				return err
			case d.IsDir():
				got[rel] = "dir"
			default:
				b, err := os.ReadFile(p)
				got[rel] = info.Mode().Perm().String()[3:4] + sum(b) // the owner's x bit and the bytes
				return err
			}
			return nil
		}))
		return got
	}
	want, have := list(a), list(b)
	for p, w := range want {
		if have[p] != w {
			t.Fatalf("%s: %q in the original, %q in the copy", p, w, have[p])
		}
	}
	for p := range have {
		if _, ok := want[p]; !ok {
			t.Fatalf("%s is in the copy and not in the original", p)
		}
	}
}

func TestArchiveAddAndExportRoundTrip(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "Demo.screenkite"), filepath.Join(root, "review-archive/P1")
	bundle(t, src)

	var added archiveResult
	jsonRun(t, root, 0, &added, "archive", "add", src, "--folder", archive, "--as", "revisions/r12",
		"-m", "revision 12", "--time", "2026-12-01T10:00:00+02:00", "--meta", "id=R12", "--meta", "revisionNumber=12", "--meta", "projectId=P1")
	if !added.Created || added.Version != "v1" || added.Path != "revisions/r12" || added.SavedAt != "2026-12-01T08:00:00Z" ||
		added.Meta["revisionNumber"] != "12" || added.Folder != archive && !strings.HasSuffix(added.Folder, "/review-archive/P1") {
		t.Fatalf("archive add: %+v", added)
	}
	// A plain archive folder: no project layout, no agent files, no hooks, and nothing of the bundle
	// left out of git but its binaries.
	for _, p := range []string{"AGENTS.md", "CLAUDE.md", "README.md", "assets", "src", "out", ".git/hooks/pre-commit"} {
		if exists(filepath.Join(archive, p)) {
			t.Fatalf("an archive folder shouldn't have %s", p)
		}
	}
	if v2ignore := read(t, filepath.Join(archive, ".v2ignore")); strings.Contains(v2ignore, "media") {
		t.Fatalf(".v2ignore leaves media out:\n%s", v2ignore)
	}
	clean(t, archive)
	tracked := git(t, archive, "ls-files")
	for _, p := range []string{"revisions/r12/assets/notes.json", "revisions/r12/out/readme.txt", "revisions/r12/captions/en.srt", "revisions/r12/luts/.v2-empty-folder"} {
		if !strings.Contains(tracked, p+"\n") {
			t.Fatalf("%s isn't in git:\n%s", p, tracked)
		}
	}
	stored := assetsAt(t, archive, "v1")
	for _, p := range []string{"revisions/r12/media/recording.mov", "revisions/r12/project.bin", "revisions/r12/review/r12/proxy.mp4"} {
		if _, ok := stored[p]; !ok || strings.Contains(tracked, p) {
			t.Fatalf("%s should be in the store and not in git: %v", p, stored)
		}
	}

	var log struct {
		Branch   string `json:"branch"`
		Versions []map[string]any
	}
	jsonRunLoose(t, archive, &log, "log")
	if len(log.Versions) != 1 || log.Versions[0]["archived"] != "revisions/r12" || log.Versions[0]["message"] != "revision 12" ||
		log.Versions[0]["meta"].(map[string]any)["id"] != "R12" {
		t.Fatalf("log --json: %+v", log)
	}

	// Export the folder into a new one, and the whole version into another: the project folder stays
	// as it is.
	var exported exportResult
	dest := filepath.Join(root, "restored")
	jsonRun(t, root, 0, &exported, "export", "v1", dest, "--folder", archive, "--path", "revisions/r12")
	if exported.Version != "v1" || exported.MediaFiles != 3 || exported.Files != exported.TextFiles+3 || exported.Path != "revisions/r12" || exported.Meta["id"] != "R12" {
		t.Fatalf("export: %+v", exported)
	}
	sameTree(t, src, dest)
	whole := filepath.Join(root, "whole")
	mustRun(t, archive, nil, "export", "v1", whole)
	sameTree(t, src, filepath.Join(whole, "revisions/r12"))
	for _, p := range []string{".v2", ".gitignore", ".v2ignore", ".git"} {
		if exists(filepath.Join(whole, p)) {
			t.Fatalf("export wrote v2's own %s", p)
		}
	}
	clean(t, archive)
}

// jsonRunLoose is jsonRun for a result read only in part.
func jsonRunLoose(t *testing.T, dir string, out any, args ...string) {
	t.Helper()
	stdout, stderr, code := runSplit(t, dir, nil, append(args, "--json")...)
	if code != 0 {
		t.Fatalf("%v: exit %d: %s%s", args, code, stdout, stderr)
	}
	must(t, json.Unmarshal([]byte(stdout), out))
}

func TestArchiveAddIsIdempotentByID(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "Demo.pilotcut"), filepath.Join(root, "archive")
	put(t, src, "script.md", "first\n")
	writeRandom(t, filepath.Join(src, "proxy.mp4"), 2<<20)
	first := read(t, filepath.Join(src, "proxy.mp4"))

	var a, again, b archiveResult
	jsonRun(t, root, 0, &a, "archive", "add", src, "--folder", archive, "--as", "current", "--meta", "id=rev1")
	jsonRun(t, root, 0, &again, "archive", "add", src, "--folder", archive, "--as", "current", "--meta", "id=rev1")
	if !a.Created || again.Created || again.Version != a.Version || again.Path != "current" {
		t.Fatalf("adding rev1 twice: %+v then %+v", a, again)
	}
	// The same path again under another id replaces the copy in the folder; rev1 stays in its version.
	put(t, src, "script.md", "second\n")
	writeRandom(t, filepath.Join(src, "proxy.mp4"), 2<<20)
	jsonRun(t, root, 0, &b, "archive", "add", src, "--folder", archive, "--as", "current", "--meta", "id=rev2")
	if !b.Created || b.Version != "v2" {
		t.Fatalf("rev2: %+v", b)
	}
	// An add with nothing changed still gets its own version, so its id finds one.
	var same archiveResult
	jsonRun(t, root, 0, &same, "archive", "add", src, "--folder", archive, "--as", "current", "--meta", "id=rev3")
	if same.Version != "v3" {
		t.Fatalf("rev3 with nothing changed: %+v", same)
	}
	if tags := git(t, archive, "tag"); tags != "v1\nv2\nv3\n" {
		t.Fatalf("tags: %q", tags)
	}

	var got exportResult
	out := filepath.Join(root, "r1")
	jsonRun(t, root, 0, &got, "export", "--meta", "id=rev1", out, "--folder", archive, "--path", "current")
	if got.Version != "v1" || read(t, filepath.Join(out, "script.md")) != "first\n" || read(t, filepath.Join(out, "proxy.mp4")) != first {
		t.Fatalf("export of rev1: %+v", got)
	}
	refusedJSON(t, root, "not_found", "export", "--meta", "id=nope", filepath.Join(root, "none"), "--folder", archive)
	refusedJSON(t, root, "not_found", "export", "v9", filepath.Join(root, "none"), "--folder", archive)
	refusedJSON(t, root, "not_found", "export", "v1", filepath.Join(root, "none"), "--folder", archive, "--path", "missing")
	if exists(filepath.Join(root, "none")) || exists(filepath.Join(root, "none.v2tmp")) {
		t.Fatal("a refused export left a folder behind")
	}
}

func TestExportRefusesNonEmptyDest(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	must(t, os.MkdirAll(proj, 0o755))
	newProject(t, proj)
	writeRandom(t, filepath.Join(proj, "assets/imported/clip.mov"), 1<<20)
	put(t, proj, "src/Video.tsx", "x\n")
	save(t, proj, "-m", "one", "--change", "first")
	before := git(t, proj, "status", "--porcelain")

	dest := filepath.Join(root, "dest")
	put(t, dest, "mine.txt", "keep me")
	msg := refusedJSON(t, proj, "dest_not_empty", "export", "v1", dest)
	if !strings.Contains(msg, "isn't empty") || read(t, filepath.Join(dest, "mine.txt")) != "keep me" || exists(dest+".v2tmp") {
		t.Fatalf("refused export: %s", msg)
	}
	refusedJSON(t, proj, "dest_not_empty", "export", "v1", filepath.Join(dest, "mine.txt"))
	refusedJSON(t, proj, "usage", "export", "v1", filepath.Join(proj, "inside"))

	// An empty folder is filled; a video project's version comes back without v2's records.
	empty := filepath.Join(root, "empty")
	must(t, os.MkdirAll(empty, 0o755))
	mustRun(t, proj, nil, "export", "v1", empty)
	if read(t, filepath.Join(empty, "src/Video.tsx")) != "x\n" || read(t, filepath.Join(empty, "assets/imported/clip.mov")) != read(t, filepath.Join(proj, "assets/imported/clip.mov")) || exists(filepath.Join(empty, ".v2")) {
		t.Fatal("export of a video project's version is wrong")
	}
	if after := git(t, proj, "status", "--porcelain"); after != before {
		t.Fatalf("export changed the project folder: %q -> %q", before, after)
	}
}

func TestExportChecksTheStoredMedia(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	b := writeRandom(t, filepath.Join(src, "clip.mov"), 1<<20)
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive)
	// A store object whose bytes changed on disk is refused, and nothing is written.
	obj := objectPath(archive, sum(b))
	must(t, os.Chmod(obj, 0o644))
	must(t, os.WriteFile(obj, []byte("not the video"), 0o644))
	out, code := v2(t, root, nil, "export", "v1", filepath.Join(root, "dest"), "--folder", archive)
	if code != 1 || !strings.Contains(out, "corrupted") || exists(filepath.Join(root, "dest")) {
		t.Fatalf("exit %d: %s", code, out)
	}
	must(t, os.Remove(obj))
	refusedJSON(t, root, "missing_media", "export", "v1", filepath.Join(root, "dest"), "--folder", archive)
}

func TestArchiveAddRefuses(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	put(t, src, "a.txt", "a")
	// A video project isn't an archive folder.
	video := filepath.Join(root, "video")
	must(t, os.MkdirAll(video, 0o755))
	newProject(t, video)
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", video)
	// Paths that aren't inside the archive, or are v2's own.
	archive := filepath.Join(root, "archive")
	for _, as := range []string{"../out", ".v2", ".git", "/abs", "."} {
		refusedJSON(t, root, "usage", "archive", "add", src, "--folder", archive, "--as", as)
	}
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", archive, "--meta", "no-equals")
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", archive, "--time", "yesterday")
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", filepath.Join(src, "archive"))
	refusedJSON(t, root, "not_found", "archive", "add", filepath.Join(root, "missing"), "--folder", archive)
	// A folder git would change or leave files out of.
	for _, name := range []string{".git/HEAD", "sub/.gitignore", ".gitattributes"} {
		bad := filepath.Join(root, "bad-"+strings.ReplaceAll(name, "/", "_"))
		put(t, bad, name, "x")
		out, code := v2(t, root, gitIdentity, "archive", "add", bad, "--folder", archive)
		if code != 1 || !strings.Contains(out, "can't archive") {
			t.Fatalf("%s: exit %d: %s", name, code, out)
		}
	}
	if exists(filepath.Join(archive, ".git")) && git(t, archive, "tag") != "" {
		t.Fatal("a refused add made a version")
	}
}

// An archive folder made with init saves binaries and text from any path, with no layout rules.
func TestInitArchiveLayout(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, nil, "init", "--layout", "archive")
	if cfg := read(t, filepath.Join(dir, ".v2/config.json")); !strings.Contains(cfg, `"layout": "archive"`) {
		t.Fatalf("config: %s", cfg)
	}
	writeRandom(t, filepath.Join(dir, "top.mov"), 1<<20)
	put(t, dir, "assets/data.json", "{}\n")
	put(t, dir, "public/x.txt", "x\n")
	put(t, dir, "media/notes.txt", "n\n")
	out := save(t, dir, "-m", "first", "--change", "everything")
	if strings.Contains(out, "warning") || !strings.Contains(out, "saved v1") {
		t.Fatalf("save in an archive folder: %s", out)
	}
	if _, ok := assetsAt(t, dir, "v1")["top.mov"]; !ok {
		t.Fatal("top.mov isn't in the store")
	}
	for _, p := range []string{"assets/data.json", "public/x.txt", "media/notes.txt"} {
		git(t, dir, "cat-file", "-e", "v1:"+p)
	}
	mustRun(t, dir, nil, "init", "--layout", "archive") // again is safe
	if out, code := v2(t, dir, nil, "init"); code != 1 || !strings.Contains(out, "already a v2 archive folder") {
		t.Fatalf("init as a video project over an archive: exit %d: %s", code, out)
	}
	if out, code := v2(t, t.TempDir(), nil, "init", "--layout", "nope"); code != 1 || !strings.Contains(out, "--layout") {
		t.Fatalf("exit %d: %s", code, out)
	}
}
