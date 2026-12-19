package e2e

// Archive add and export never lose or change data they weren't asked to touch.

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// treeOf lists every path under root (folders end in "/"), to check nothing changed.
func treeOf(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	must(t, filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if info.IsDir() {
			rel += "/"
		}
		fmt.Fprintln(&b, rel)
		return nil
	}))
	return b.String()
}

// Staging folders are this run's own: a folder already named like one is never deleted.
func TestStagingKeepsNeighbours(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	put(t, src, "a.txt", "a\n")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r1")
	put(t, archive, "r1.v2tmp/keep.txt", "not v2's")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r1")
	put(t, root, "dest.v2tmp/keep.txt", "not v2's")
	mustRun(t, root, nil, "export", "v1", filepath.Join(root, "dest"), "--folder", archive)
	for _, p := range []string{filepath.Join(archive, "r1.v2tmp/keep.txt"), filepath.Join(root, "dest.v2tmp/keep.txt")} {
		if read(t, p) != "not v2's" {
			t.Fatalf("%s was deleted", p)
		}
	}
}

// Archive add refuses before it writes anything when the archive folder holds someone's files, unsaved
// changes, or the source.
func TestArchiveAddProtectsFolders(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	put(t, src, "a.txt", "a\n")
	before := treeOf(t, src)

	// A folder with files that isn't a v2 archive.
	notes := filepath.Join(root, "notes")
	put(t, notes, "src/a.txt", "mine\n")
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", notes)
	if read(t, filepath.Join(notes, "src/a.txt")) != "mine\n" || exists(filepath.Join(notes, ".git")) || exists(filepath.Join(notes, ".v2")) {
		t.Fatal("archive add changed a folder that isn't an archive")
	}
	// The source itself, or a folder inside it.
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", src)
	refusedJSON(t, root, "usage", "archive", "add", src, "--folder", filepath.Join(src, "archive"))
	if after := treeOf(t, src); after != before {
		t.Fatalf("a refused add changed the source:\n%s\nwas:\n%s", after, before)
	}
	// Unsaved changes in the archive.
	archive := filepath.Join(root, "archive")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r1")
	put(t, archive, "r1/a.txt", "edited by hand\n")
	refusedJSON(t, root, "unsaved", "archive", "add", src, "--folder", archive, "--as", "r1")
	if read(t, filepath.Join(archive, "r1/a.txt")) != "edited by hand\n" {
		t.Fatal("archive add overwrote an unsaved change")
	}
}

// An add that fails before its version is recorded leaves the archive as it was, so the next add
// doesn't save the failed copy under its own id.
func TestFailedArchiveAddRollsBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	first := writeRandom(t, filepath.Join(src, "clip.mov"), 1<<20)
	put(t, src, "a.txt", "one\n")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r", "--meta", "id=one")
	writeRandom(t, filepath.Join(src, "clip.mov"), 1<<20)
	put(t, src, "a.txt", "two\n")
	objects := filepath.Join(archive, ".v2/objects")
	must(t, os.Chmod(objects, 0o555)) // the new video can't be stored
	out, code := v2(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r", "--meta", "id=two")
	must(t, os.Chmod(objects, 0o755))
	if code != 1 {
		t.Fatalf("an add whose video can't be stored: exit %d: %s", code, out)
	}
	clean(t, archive)
	if read(t, filepath.Join(archive, "r/a.txt")) != "one\n" || read(t, filepath.Join(archive, "r/clip.mov")) != string(first) {
		t.Fatal("the failed add didn't put the earlier copy back")
	}
	if tags := git(t, archive, "tag"); tags != "v1\n" {
		t.Fatalf("tags: %q", tags)
	}
	put(t, root, "other/b.txt", "b\n")
	mustRun(t, root, gitIdentity, "archive", "add", filepath.Join(root, "other"), "--folder", archive, "--as", "other", "--meta", "id=three")
	if got := read(t, filepath.Join(archive, "r/a.txt")); got != "one\n" || strings.Contains(git(t, archive, "show", "v2:r/a.txt"), "two") {
		t.Fatal("the next add saved the failed copy")
	}
}

// Names git or v2 would leave out or change are refused, whatever their case, and so is an --as that an
// archive's ignore rules would leave out.
func TestArchiveAddRefusesUnkeepableNames(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "archive")
	for i, name := range []string{".GIT/HEAD", "sub/.GitIgnore", "sub/.v2/x", "sub/clip.v2tmp", `a\b.txt`, "sub/.V2-EMPTY-FOLDER"} {
		src := filepath.Join(root, fmt.Sprint("src", i))
		put(t, src, "ok.txt", "ok")
		put(t, src, name, "x")
		if out, code := v2(t, root, gitIdentity, "archive", "add", src, "--folder", archive); code != 1 || !strings.Contains(out, "can't archive") {
			t.Fatalf("%s: exit %d: %s", name, code, out)
		}
	}
	put(t, root, "good/a.txt", "a")
	refusedJSON(t, root, "usage", "archive", "add", filepath.Join(root, "good"), "--folder", archive, "--as", "staging.v2tmp/r12")
	refusedJSON(t, root, "usage", "archive", "add", filepath.Join(root, "good"), "--folder", archive, "--as", "r12/.v2")
}

// A retry of an add returns its version even after the source was moved away, and a source that is a
// link to a folder is archived as that folder.
func TestArchiveAddRetryAndLinkedSource(t *testing.T) {
	root := t.TempDir()
	target, archive := filepath.Join(root, "target"), filepath.Join(root, "archive")
	writeRandom(t, filepath.Join(target, "media/clip.mov"), 1<<20)
	put(t, target, "metadata.json", "{}\n")
	must(t, os.Symlink("metadata.json", filepath.Join(target, "link.json")))
	link := filepath.Join(root, "rev-link")
	must(t, os.Symlink(target, link))

	var added, again archiveResult
	jsonRun(t, root, 0, &added, "archive", "add", link, "--folder", archive, "--as", "r12", "--meta", "id=R12")
	if _, ok := assetsAt(t, archive, "v1")["r12/media/clip.mov"]; !ok {
		t.Fatalf("a linked source wasn't archived as its folder: %v", assetsAt(t, archive, "v1"))
	}
	dest := filepath.Join(root, "out")
	mustRun(t, root, nil, "export", "v1", dest, "--folder", archive, "--path", "r12")
	sameTree(t, target, dest)

	must(t, os.Remove(link))
	must(t, os.RemoveAll(target))
	jsonRun(t, root, 0, &again, "archive", "add", link, "--folder", archive, "--as", "r12", "--meta", "id=R12")
	if again.Created || again.Version != "v1" {
		t.Fatalf("retry after the source went: %+v", again)
	}
}

// A file that was text and became binary goes to the store and leaves git, and export writes it once.
func TestArchiveFileBecomesBinary(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	put(t, src, "state.plist", "<plist/>\n")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "cur")
	binary := "bplist00\x00\x01\x02" + strings.Repeat("\x00", 100)
	put(t, src, "state.plist", binary)
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "cur")
	if tracked := git(t, archive, "ls-tree", "-r", "--name-only", "v2"); strings.Contains(tracked, "cur/state.plist") {
		t.Fatalf("git still tracks the binary:\n%s", tracked)
	}
	var r exportResult
	jsonRun(t, root, 0, &r, "export", "v2", filepath.Join(root, "out"), "--folder", archive, "--path", "cur")
	if r.Files != 1 || r.MediaFiles != 1 || r.TextFiles != 0 || read(t, filepath.Join(root, "out/state.plist")) != binary {
		t.Fatalf("export: %+v", r)
	}
}

// A folder that holds only empty folders exports, and re-running init keeps media out of git.
func TestArchiveEmptyFoldersAndReinit(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	must(t, os.MkdirAll(filepath.Join(src, "luts"), 0o755))
	must(t, os.MkdirAll(filepath.Join(src, "captions"), 0o755))
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r")
	for _, sub := range []string{"r", "r/luts"} {
		dest := filepath.Join(root, "out-"+filepath.Base(sub))
		mustRun(t, root, nil, "export", "v1", dest, "--folder", archive, "--path", sub)
		if sub == "r" {
			sameTree(t, src, dest)
		}
	}

	writeRandom(t, filepath.Join(src, "clip.mov"), 1<<20)
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r2")
	mustRun(t, archive, nil, "init", "--layout", "archive")
	clean(t, archive)
}

// A git hook is a program that can reach the network: offline, and in an archive folder, none runs.
func TestNoHooksOfflineOrInArchives(t *testing.T) {
	hooks := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	must(t, os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755))
	global := filepath.Join(t.TempDir(), "gitconfig")
	must(t, os.WriteFile(global, []byte("[core]\n\thooksPath = "+hooks+"\n"), 0o644))
	env := append([]string{"GIT_CONFIG_GLOBAL=" + global}, gitIdentity...)

	proj := t.TempDir()
	mustRun(t, proj, env, "init")
	put(t, proj, "src/a.txt", "1")
	mustRun(t, proj, env, "save", "-m", "one", "--change", "one", "--prompt", "p")
	if !exists(marker) {
		t.Fatal("online, the hook didn't run, so this test proves nothing")
	}
	must(t, os.Remove(marker))
	put(t, proj, "src/a.txt", "2")
	mustRun(t, proj, append([]string{"V2_OFFLINE=1"}, env...), "save", "-m", "two", "--change", "two", "--prompt", "p")
	if exists(marker) {
		t.Fatal("offline, git ran a hook")
	}
	root := t.TempDir()
	put(t, root, "src/a.txt", "a")
	mustRun(t, root, env, "archive", "add", filepath.Join(root, "src"), "--folder", filepath.Join(root, "archive"))
	if exists(marker) {
		t.Fatal("in an archive folder, git ran a hook")
	}
}

// Commands that only read and write this computer's folders don't check for updates.
func TestLocalCommandsSkipTheUpdateCheck(t *testing.T) {
	buildReleases(t)
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"status":"success","value":null}`))
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	put(t, userConfig(home), "setup-version", "v0.9.1")
	env := append([]string{"HOME=" + home, "V2_SERVER=" + srv.URL}, gitIdentity...)
	run := func(dir string, args ...string) {
		t.Helper()
		if out, code := runBin(t, newBin, dir, env, args...); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, out)
		}
	}
	root := t.TempDir()
	put(t, root, "src/a.txt", "a")
	archive := filepath.Join(root, "archive")
	run(root, "archive", "add", filepath.Join(root, "src"), "--folder", archive)
	run(archive, "log")
	run(root, "export", "v1", filepath.Join(root, "out"), "--folder", archive)
	run(archive, "restore", "v1")
	if n := requests.Load(); n != 0 {
		t.Fatalf("local commands made %d request(s)", n)
	}
	run(archive, "comments")
	if requests.Load() == 0 {
		t.Fatal("comments made no request, so this test proves nothing")
	}
}

// Bad arguments are "usage" in JSON, whichever check finds them.
func TestJSONUsageErrors(t *testing.T) {
	proj := t.TempDir()
	newProject(t, proj)
	refusedJSON(t, proj, "usage", "restore")
	refusedJSON(t, proj, "usage", "archive", "add", proj)
	refusedJSON(t, proj, "usage", "export")
	stdout, _, code := runSplit(t, proj, "log", "--json=true", "--bad")
	if code != 1 || !strings.HasPrefix(stdout, `{"error":{"code":"usage"`) {
		t.Fatalf("--json=true with a bad flag: exit %d: %s", code, stdout)
	}
	stdout, _, _ = runSplit(t, proj, "log", "--bad", "--", "--json")
	if stdout != "" {
		t.Fatalf("--json after -- isn't the flag: %s", stdout)
	}
}

// Export checks text against git's object id: bytes git returns that don't match it are refused.
func TestExportRefusesCorruptedText(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	put(t, src, "a.txt", "hello\n")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r")
	oid := strings.TrimSpace(git(t, archive, "rev-parse", "v1:r/a.txt"))
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, err := zw.Write([]byte("blob 6\x00HELLO\n"))
	must(t, err)
	must(t, zw.Close())
	obj := filepath.Join(archive, ".git/objects", oid[:2], oid[2:])
	must(t, os.Chmod(obj, 0o644))
	must(t, os.WriteFile(obj, z.Bytes(), 0o444))
	dest := filepath.Join(root, "out")
	if out, code := v2(t, root, nil, "export", "v1", dest, "--folder", archive); code != 1 || !strings.Contains(out, "corrupted") || exists(dest) {
		t.Fatalf("exit %d: %s", code, out)
	}
}

// commitTree saves, as version tag in dir, v1's tree with these files added: path -> mode and content.
func commitTree(t *testing.T, dir, tag string, files map[string][2]string) {
	t.Helper()
	git(t, dir, "read-tree", "v1")
	for p, f := range files {
		cmd := gitCmd(dir, "hash-object", "-w", "--stdin")
		cmd.Stdin = strings.NewReader(f[1])
		out, err := cmd.Output()
		must(t, err)
		git(t, dir, "update-index", "--add", "--cacheinfo", f[0]+","+strings.TrimSpace(string(out))+","+p)
	}
	tree := strings.TrimSpace(git(t, dir, "write-tree"))
	commit := strings.TrimSpace(git(t, dir, "commit-tree", tree, "-p", "v1", "-m", tag))
	git(t, dir, "tag", tag, commit)
	git(t, dir, "read-tree", "HEAD")
}

// Export never writes through a link in the version, nor onto a file it already wrote.
func TestExportNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	put(t, src, "a.txt", "a")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r")

	outside := t.TempDir()
	sha := storeObject(t, archive, []byte("video"))
	assetsJSON := `{"r/media/clip.mov":{"sha256":"` + sha + `","size":5,"source":"derived"}}`
	commitTree(t, archive, "v2", map[string][2]string{"r/media": {"120000", outside}, ".v2/assets.json": {"100644", assetsJSON}})
	if out, code := v2(t, root, nil, "export", "v2", filepath.Join(root, "out2"), "--folder", archive); code != 1 || !strings.Contains(out, "already taken") {
		t.Fatalf("export through a link: exit %d: %s", code, out)
	}
	if entries, _ := os.ReadDir(outside); len(entries) > 0 || exists(filepath.Join(root, "out2")) {
		t.Fatal("export wrote through a link")
	}

	commitTree(t, archive, "v3", map[string][2]string{"r/Notes.txt": {"100644", "one"}, "r/notes.txt": {"100644", "two"}})
	put(t, root, "probe/Case", "")
	caseless := exists(filepath.Join(root, "probe/case"))
	out, code := v2(t, root, nil, "export", "v3", filepath.Join(root, "out3"), "--folder", archive)
	switch {
	case caseless && (code != 1 || !strings.Contains(out, "already taken") || exists(filepath.Join(root, "out3"))):
		t.Fatalf("Notes.txt and notes.txt on a disk that ignores case: exit %d: %s", code, out)
	case !caseless && (code != 0 || read(t, filepath.Join(root, "out3/r/notes.txt")) != "two"):
		t.Fatalf("Notes.txt and notes.txt: exit %d: %s", code, out)
	}
}

// gitCmd is git run in dir like git does in the tests, for a command that needs its own stdin.
func gitCmd(dir string, args ...string) *exec.Cmd {
	return exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
}

// A release binary (V2_OLD_BIN) reads an archive folder this one wrote: its versions with their meta
// and the media they list.
func TestReleaseBinaryReadsAnArchive(t *testing.T) {
	old := os.Getenv("V2_OLD_BIN")
	if old == "" {
		t.Skip("set V2_OLD_BIN to a release binary")
	}
	root := t.TempDir()
	src, archive := filepath.Join(root, "src"), filepath.Join(root, "archive")
	clip := writeRandom(t, filepath.Join(src, "media/clip.mov"), 1<<20)
	put(t, src, "metadata.json", "{}\n")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r1", "-m", "revision one", "--meta", "id=R1")
	put(t, src, "metadata.json", "{\"n\":2}\n")
	mustRun(t, root, gitIdentity, "archive", "add", src, "--folder", archive, "--as", "r1", "-m", "revision two", "--meta", "id=R2")
	out, code := runBin(t, old, archive, nil, "log")
	if code != 0 || !strings.Contains(out, "revision one") || !strings.Contains(out, "revision two") || !strings.Contains(out, "r1/media/clip.mov") {
		t.Fatalf("old log of an archive: exit %d: %s", code, out)
	}
	// The old binary brings v1 back, its media included, and the new one still reads the archive after.
	if out, code := runBin(t, old, archive, gitIdentity, "restore", "v1"); code != 0 {
		t.Fatalf("old restore v1: exit %d: %s", code, out)
	}
	if read(t, filepath.Join(archive, "r1/metadata.json")) != "{}\n" || read(t, filepath.Join(archive, "r1/media/clip.mov")) != string(clip) {
		t.Fatal("old restore v1 didn't bring back v1's files")
	}
	var got exportResult
	jsonRun(t, root, 0, &got, "export", "--meta", "id=R2", filepath.Join(root, "out"), "--folder", archive, "--path", "r1")
	if got.Version != "v2" || read(t, filepath.Join(root, "out/metadata.json")) != "{\"n\":2}\n" {
		t.Fatalf("export after the old restore: %+v", got)
	}
}
