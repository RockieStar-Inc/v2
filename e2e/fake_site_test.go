package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// siteEnv runs v2 against the fake site at url, in a home of its own. login opens its link in the
// browser (open on the Mac, xdg-open on Linux); a stub first on PATH notes the link in opened instead.
func siteEnv(t *testing.T, url string) ([]string, string) {
	t.Helper()
	noBrowser := t.TempDir()
	opened := filepath.Join(noBrowser, "opened")
	for _, name := range []string{"open", "xdg-open"} {
		must(t, os.WriteFile(filepath.Join(noBrowser, name), []byte("#!/bin/sh\necho \"$1\" >> "+opened+"\n"), 0o755))
	}
	return append([]string{"PATH=" + noBrowser + ":" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "V2_SERVER=" + url, "V2_SITE=https://site.test"}, gitIdentity...), opened
}

// fakeSite stands in for v2.video's HTTP API, and for the signed part uploads and downloads of its
// storage.
type fakeSite struct {
	mu        sync.Mutex
	srv       *httptest.Server
	url       string
	uploads   map[string][]byte // sha256 -> bytes, completed by cli:r2Complete
	types     map[string]string // sha256 -> Content-Type cli:r2Start was given
	blobs     map[string]bool   // sha256 registered, each checked against its bytes
	pushes    []map[string]any
	approved  bool
	loggedOut bool
	parts     map[string]map[int][]byte // upload id -> its parts so far
	starts    map[string]int            // sha256 -> times cli:r2Start was called
	ids       int
	hangBig   bool                // hold every full-size part after the first open, like a push about to be killed
	hung      chan struct{}       // gets a value when a part is held
	bigParts  int                 // full-size parts stored
	etagsOf   map[string][]string // sha256 -> etags it was completed with
	comments  []map[string]any
	resolved  []any
	// For v2 clone: what cli:clone returns, and the blobs it can download.
	project      map[string]any
	cloneArgs    map[string]any
	stored       map[string][]byte // sha256 -> bytes; stored blobs come through a redirect, the rest in two parts
	completed    map[string]bool   // stored by cli:r2Complete
	redirects    int
	downloads    map[string]int
	failAfter    int    // refuse blob downloads after this many blobs, like a dropping connection
	corrupt      string // this sha256 is served with its bytes changed
	calls        []string
	argsOf       map[string][]map[string]any // function -> the arguments of each call to it
	refuse       bool                        // reply to cli:push the way the site rejects a request: {"code", "message"}
	limit        float64                     // when set, cli:whoami says the account holds 0 bytes of this many
	stray        string                      // cli:blobUrls also returns this hash, which wasn't asked for, with stored["stray"] as its bytes
	dropComplete string                      // cut the connection on this sha256's next cli:r2Complete, like Wi-Fi dropping at the end of an upload
	pollFaults   []string                    // how the next cli:whoami calls fail while login waits: "drop" the connection, "cut" the reply short, "502" from a gateway, or "503" from an overloaded server
	pollError    string                      // cli:whoami fails with this message
	revoked      bool                        // cli:whoami knows no one by the old token, as after a logout on the site; a new login clears it
	// For v2 update: what cli:latest says, and the release files (version/file -> bytes) behind /cli/.
	latest     string
	release    map[string][]byte
	tooOld     bool // refuse every call but cli:latest, as the site does a v2 below CLI_MIN
	taken      bool // refuse a new project's cli:push: the account already has one of that name
	visibility map[string]string
	people     map[string]string // email -> role, for v2 people
	reviewed   []int             // versions sent for review
	folders    []string          // the account's folder names, in the order made
	filed      map[string]string // videoId -> the folder it's in
	notOwner   bool              // the video belongs to another account, as when signed in as someone else
	stallHead  int               // hold this many cli:head calls until the caller gives up, like a site that doesn't answer
	checking   int               // answer this many cli:merge calls with checking, as the site does while it checks a merge just pushed
	owner      bool              // cli:clone answers the owner from the pushes and merges so far, not from project
	gone       map[string]bool   // blobs storage answers 404 for, like a render the site deleted after a merge
	// People: who each login token is (by its hash), the name the next login gets, and who was added to
	// the video. The video's owner is Alice.
	byToken       map[string]string
	as            string
	collaborators map[string]bool
	branches      []*fakeBranch
	branchPushes  []map[string]any // pushes of a branch; pushes holds main's
	merges        []map[string]any // main's versions merged from branches: {mainN, commit, version, branch}
}

// fakeBranch is a branch of the video on the fake site: its versions as pushed, who pushed each, and
// its proposal and merge.
type fakeBranch struct {
	name, by string
	fork     float64
	versions []map[string]any
	byOf     []string
	pushers  []string
	proposal map[string]any
	mergedAs float64
	comments map[float64][]map[string]any // open comments by version
}

const partSize = 64 << 20

// startSite starts a fake site that lives until the test ends.
func startSite(t *testing.T) *fakeSite {
	t.Helper()
	site := &fakeSite{
		uploads: map[string][]byte{}, types: map[string]string{}, blobs: map[string]bool{},
		parts: map[string]map[int][]byte{}, starts: map[string]int{}, etagsOf: map[string][]string{},
		stored: map[string][]byte{}, completed: map[string]bool{}, downloads: map[string]int{}, visibility: map[string]string{}, people: map[string]string{}, filed: map[string]string{},
		argsOf: map[string][]map[string]any{}, byToken: map[string]string{}, as: "Alice", collaborators: map[string]bool{},
	}
	site.srv = httptest.NewServer(site)
	t.Cleanup(site.srv.Close)
	site.url = site.srv.URL
	return site
}

// newSite is a fake site and the env to reach it, with nobody signed in.
func newSite(t *testing.T) (*fakeSite, []string) {
	t.Helper()
	site := startSite(t)
	env, _ := siteEnv(t, site.url)
	return site, env
}

// cloneSite is a fake site and the env to reach it, signed in.
func cloneSite(t *testing.T) (*fakeSite, []string) {
	t.Helper()
	site, env := newSite(t)
	mustRun(t, t.TempDir(), env, "login")
	return site, env
}

func (f *fakeSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if rest, ok := strings.CutPrefix(r.URL.Path, "/part/"); ok && r.Method == http.MethodPut {
		f.putPart(w, r, rest, body)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/blob/"); ok {
		blob, part, inParts := strings.Cut(rest, "/")
		if !inParts {
			f.redirects++
			http.Redirect(w, r, f.url+"/storage/"+blob, http.StatusFound)
			return
		}
		f.download(w, blob, part == "0", func(b []byte) []byte {
			if part == "0" {
				return b[:len(b)/2]
			}
			return b[len(b)/2:]
		})
		return
	}
	if file, ok := strings.CutPrefix(r.URL.Path, "/cli/"); ok {
		http.Redirect(w, r, f.url+"/storage-cli/"+file, http.StatusFound)
		return
	}
	if file, ok := strings.CutPrefix(r.URL.Path, "/storage-cli/"); ok {
		if b, ok := f.release[file]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
		return
	}
	if blob, ok := strings.CutPrefix(r.URL.Path, "/storage/"); ok {
		f.download(w, blob, true, func(b []byte) []byte { return b })
		return
	}
	var req struct {
		Path string         `json:"path"`
		Args map[string]any `json:"args"`
	}
	_ = json.Unmarshal(body, &req) // a bad body leaves no version, which is refused below
	f.calls = append(f.calls, req.Path)
	f.argsOf[req.Path] = append(f.argsOf[req.Path], req.Args)
	if req.Path == "cli:head" && f.stallHead > 0 {
		f.stallHead--
		f.mu.Unlock()
		<-r.Context().Done()
		f.mu.Lock()
		return
	}
	v, _ := req.Args["version"].(string)
	if v == "" {
		http.Error(w, req.Path+" was called without the CLI's version", http.StatusBadRequest)
		return
	}
	if f.tooOld && req.Path != "cli:latest" {
		refuse(w, "This v2 ("+v+") is too old for v2.video. Update with: curl -fsSL https://v2.video/install.sh | sh")
		return
	}
	f.call(w, req.Path, req.Args)
}

// serve registers bytes as a blob on the fake site and returns their hash.
func (f *fakeSite) serve(b []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored[sum(b)] = b
	return sum(b)
}

// putPart stores one part of an upload.
func (f *fakeSite) putPart(w http.ResponseWriter, r *http.Request, rest string, body []byte) {
	id, n, _ := strings.Cut(rest, "/")
	number, _ := strconv.Atoi(n)
	if f.parts[id] == nil {
		http.Error(w, "NoSuchUpload", http.StatusNotFound)
		return
	}
	if len(body) == partSize && f.hangBig && f.bigParts > 0 {
		f.mu.Unlock()
		f.hung <- struct{}{}
		<-r.Context().Done()
		f.mu.Lock()
		return
	}
	if len(body) == partSize {
		f.bigParts++
	}
	f.parts[id][number] = body
	w.Header().Set("ETag", etag(body))
}

func etag(part []byte) string {
	return fmt.Sprintf("%q", sum(part)[:32])
}

// send writes v as the JSON answer.
func send(w http.ResponseWriter, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(append(b, '\n'))
}

// reply answers a call with its value.
func reply(w http.ResponseWriter, v any) {
	send(w, map[string]any{"status": "success", "value": v})
}

// refuse answers a call the way a function's thrown error does: the message is in errorData.
func refuse(w http.ResponseWriter, msg string) {
	send(w, map[string]any{"status": "error", "errorMessage": "Server Error", "errorData": msg})
}

// drop cuts the connection without an answer.
func drop(w http.ResponseWriter) {
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		_ = conn.Close()
	}
}

// call runs the site function fn.
func (f *fakeSite) call(w http.ResponseWriter, fn string, args map[string]any) {
	switch fn {
	case "cli:latest":
		reply(w, map[string]string{"latest": f.latest, "min": "v0.8.0"})
	case "cli:startLogin":
		f.approved = true // the user approves in the browser right away
		f.revoked = false
		f.byToken[args["tokenHash"].(string)] = f.as
		reply(w, map[string]string{"code": "ABCD-2345", "url": "/cli/ABCD-2345"})
	case "cli:whoami":
		f.whoami(w, f.who(args))
	case "cli:missingBlobs":
		if len(args["hashes"].([]any)) > 200 {
			send(w, map[string]any{"status": "error", "errorMessage": "Too many reads in a single function execution"})
			return
		}
		missing := []string{}
		for _, h := range args["hashes"].([]any) {
			if !f.blobs[h.(string)] {
				missing = append(missing, h.(string))
			}
		}
		reply(w, missing)
	case "cli:r2Start":
		sha := args["sha256"].(string)
		f.ids++
		id := fmt.Sprintf("u%d", f.ids)
		f.parts[id] = map[int][]byte{}
		f.starts[sha]++
		f.types[sha] = args["contentType"].(string)
		reply(w, map[string]string{"uploadId": id})
	case "cli:r2Parts":
		urls := []string{}
		for _, n := range args["parts"].([]any) {
			urls = append(urls, fmt.Sprintf("%s/part/%s/%g", f.url, args["uploadId"], n))
		}
		reply(w, map[string]any{"urls": urls})
	case "cli:r2Complete":
		f.r2Complete(w, args)
	case "cli:comments":
		if b := f.branch(args["branch"]); b != nil {
			cs := []map[string]any{}
			for _, n := range slices.Sorted(maps.Keys(b.comments)) {
				cs = append(cs, b.comments[n]...)
			}
			reply(w, cs)
			return
		}
		reply(w, f.comments)
	case "cli:resolveComments":
		f.resolved = append(f.resolved, args["done"].([]any)...)
		reply(w, nil)
	case "cli:head":
		if name, ok := args["branch"].(string); ok {
			reply(w, f.branchHead(name))
			return
		}
		reply(w, f.head())
	case "cli:branches", "cli:branch", "cli:propose", "cli:merge":
		f.branchCall(w, fn, f.who(args), args)
	case "cli:clone":
		f.clone(w, f.who(args), args)
	case "cli:blobUrls":
		f.blobURLs(w, args)
	case "cli:shareBlobs":
		reply(w, nil)
	case "cli:setVisibility":
		id, want := args["videoId"].(string), args["visibility"].(string)
		if want != "private" && want != "unlisted" && want != "public" {
			send(w, map[string]any{"status": "error", "errorMessage": "ArgumentValidationError: Value does not match validator."})
			return
		}
		before := f.visibility[id]
		if before == "" {
			before = "private"
		}
		f.visibility[id] = want
		reply(w, map[string]any{"changed": before != want, "url": "/v/demo"})
	case "cli:people", "cli:addPeople", "cli:removePeople", "cli:sendForReview":
		f.peopleCall(w, fn, args)
	case "cli:folders":
		f.listFolders(w, args)
	case "cli:moveToFolder":
		f.moveToFolder(w, args)
	case "cli:logout":
		f.loggedOut = true
		reply(w, nil)
	case "cli:push":
		if args["branch"] != nil {
			f.pushBranch(w, f.who(args), args)
			return
		}
		f.push(w, f.who(args), args)
	default:
		http.Error(w, fn, http.StatusNotFound)
	}
}

func (f *fakeSite) whoami(w http.ResponseWriter, name string) {
	if len(f.pollFaults) > 0 {
		fault := f.pollFaults[0]
		f.pollFaults = f.pollFaults[1:]
		switch fault {
		case "502":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "<html><body>502 Bad Gateway</body></html>")
			return
		case "503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"code":"ServiceUnavailable","message":"Service temporarily unavailable"}`)
			return
		case "cut":
			w.Header().Set("Content-Length", "200")
			_, _ = io.WriteString(w, `{"status":"succ`)
			w.(http.Flusher).Flush()
		}
		drop(w)
		return
	}
	if f.pollError != "" {
		refuse(w, f.pollError)
		return
	}
	if f.revoked {
		reply(w, nil)
		return
	}
	who := map[string]any{"name": name, "email": strings.ToLower(name[:1]) + "@example.com"}
	if f.limit > 0 {
		who["storedBytes"], who["limitBytes"] = 0.0, f.limit
	}
	reply(w, who)
}

func (f *fakeSite) r2Complete(w http.ResponseWriter, args map[string]any) {
	if f.dropComplete == args["sha256"] {
		f.dropComplete = ""
		drop(w)
		return
	}
	id, sha := args["uploadId"].(string), args["sha256"].(string)
	var all []byte
	for i, e := range args["etags"].([]any) {
		part := f.parts[id][i+1]
		if e != etag(part) {
			refuse(w, fmt.Sprintf("part %d's etag doesn't match", i+1))
			return
		}
		all = append(all, part...)
	}
	if got := sum(all); got != sha || float64(len(all)) != args["size"] {
		refuse(w, "bytes don't match "+got)
		return
	}
	delete(f.parts, id)
	f.blobs[sha] = true
	f.uploads[sha] = all
	f.stored[sha], f.completed[sha] = all, true
	for _, e := range args["etags"].([]any) {
		f.etagsOf[sha] = append(f.etagsOf[sha], e.(string))
	}
	reply(w, nil)
}

func (f *fakeSite) blobURLs(w http.ResponseWriter, args map[string]any) {
	found := []map[string]any{}
	for _, h := range args["hashes"].([]any) {
		urls := []string{f.url + "/blob/" + h.(string) + "/0", f.url + "/blob/" + h.(string) + "/1"}
		if f.completed[h.(string)] {
			urls = []string{f.url + "/blob/" + h.(string)}
		}
		if data, ok := f.stored[h.(string)]; ok {
			found = append(found, map[string]any{"sha256": h, "size": len(data), "urls": urls})
		}
	}
	if f.stray != "" {
		found = append(found, map[string]any{"sha256": f.stray, "size": len(f.stored["stray"]), "urls": []string{f.url + "/blob/stray/0", f.url + "/blob/stray/1"}})
	}
	reply(w, found)
}

func (f *fakeSite) push(w http.ResponseWriter, who string, args map[string]any) {
	if f.collaborators[who] {
		refuse(w, "That project doesn't exist or you can't push to it.")
		return
	}
	if f.refuse {
		w.WriteHeader(http.StatusBadRequest)
		send(w, map[string]string{"code": "BadJsonBody", "message": "the request was too large"})
		return
	}
	if f.taken && args["videoId"] == nil {
		refuse(w, fmt.Sprintf("You already have a project called %q: /alice/demo\nNothing was pushed.", args["title"]))
		return
	}
	for _, ver := range args["versions"].([]any) {
		ver := ver.(map[string]any)
		// Like the site, a version it has stays as it is and needs none of its files again.
		if missing := f.missingBlob(ver, f.has(ver)); missing != "" {
			refuse(w, fmt.Sprintf("V%v needs blobs you haven't uploaded: %s", ver["n"], missing))
			return
		}
	}
	if n := f.notOnTop(args["versions"].([]any)); n != nil {
		refuse(w, fmt.Sprintf("V%v wasn't saved on top of V%v, so nothing was pushed.", n, n.(float64)-1))
		return
	}
	pushed := f.newOnMain(args["versions"].([]any))
	f.pushes = append(f.pushes, args)
	reply(w, map[string]any{"videoId": "vid1", "url": "/v/demo", "pushed": pushed})
}

// notWhole says why a bundle isn't one the site can check without git's other objects, or "": its
// refs must be exactly ref at commit, the one v2 fetches from it, and its pack must index with no
// object from outside it (a thin pack's deltas need them) and hold commit.
func notWhole(bundle []byte, commit, ref string) string {
	header, pack, ok := strings.Cut(string(bundle), "\n\n")
	if !ok {
		return "no bundle header"
	}
	var refs []string
	for _, line := range strings.Split(header, "\n")[1:] {
		if !strings.HasPrefix(line, "-") {
			refs = append(refs, line)
		}
	}
	if !slices.Equal(refs, []string{commit + " " + ref}) {
		return fmt.Sprintf("its refs are %q, not %s at %s", refs, ref, commit)
	}
	repo, err := os.MkdirTemp("", "fakepack")
	if err != nil {
		return err.Error()
	}
	defer func() { _ = os.RemoveAll(repo) }()
	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		return string(out)
	}
	index := exec.Command("git", "-C", repo, "index-pack", "--stdin")
	index.Stdin = strings.NewReader(pack)
	if out, err := index.CombinedOutput(); err != nil {
		return "thin pack: " + strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("git", "-C", repo, "cat-file", "-e", commit+"^{commit}").CombinedOutput(); err != nil {
		return "no commit: " + string(out)
	}
	return ""
}

// missingBlob is a blob ver names that wasn't uploaded, or "". A version the site has (stored) needs
// none of its files again, only a new merge's.
func (f *fakeSite) missingBlob(ver map[string]any, stored bool) string {
	hashes := []any{}
	if ready, ok := ver["ready"].(map[string]any); ok {
		hashes = append(hashes, ready["bundle"], ready["proof"], ready["parentProof"])
	}
	if !stored {
		hashes = append(hashes, ver["bundle"], ver["poster"], ver["preview"], ver["proof"])
		for _, file := range ver["files"].([]any) {
			hashes = append(hashes, file.(map[string]any)["sha256"])
		}
	}
	for _, h := range hashes {
		if h, _ := h.(string); h != "" && !f.blobs[h] {
			return h
		}
	}
	return ""
}

// notOnTop is the number of a version the push says was saved on something other than main's version
// before it, like the site refuses, or nil.
func (f *fakeSite) notOnTop(versions []any) any {
	commits := map[float64]any{}
	for _, v := range f.ownerVersions() {
		commits[v["n"].(float64)] = v["commit"]
	}
	for _, v := range versions {
		v := v.(map[string]any)
		n := v["n"].(float64)
		if parents, ok := v["parents"].([]any); ok && commits[n-1] != nil && !slices.Contains(parents, commits[n-1]) {
			return n
		}
		if commits[n] == nil {
			commits[n] = v["commit"]
		}
	}
	return nil
}

// has says whether an earlier push to main sent ver.
func (f *fakeSite) has(ver map[string]any) bool {
	for _, push := range f.pushes {
		for _, v := range push["versions"].([]any) {
			if v := v.(map[string]any); v["n"] == ver["n"] && v["commit"] == ver["commit"] {
				return true
			}
		}
	}
	return false
}

// ownerVersions is main's versions as cli:clone answers them: the owner's last push, then the merges
// made on the site since.
func (f *fakeSite) ownerVersions() []map[string]any {
	versions := cloneShaped(f.kept())
	for _, m := range f.merges {
		v, ok := m["version"].(map[string]any)
		switch n := int(m["mainN"].(float64)); {
		case !ok:
		case n > len(versions):
			versions = append(versions, v)
		default: // the owner's push of a merged version leaves it as the merge made it
			versions[n-1] = v
		}
	}
	return versions
}

// kept is main's versions as the site keeps them from the owner's pushes: each as first pushed, since the
// site leaves a version it has as it is.
func (f *fakeSite) kept() []any {
	kept := []any{}
	for _, push := range f.pushes {
		for _, v := range push["versions"].([]any) {
			n := int(v.(map[string]any)["n"].(float64))
			switch {
			case n > len(kept):
				kept = append(kept, v)
			case kept[n-1].(map[string]any)["commit"] != v.(map[string]any)["commit"]:
				kept[n-1] = v
			}
		}
	}
	return kept
}

// ownerView is what cli:clone answers from the pushes and merges so far.
func (f *fakeSite) ownerView() map[string]any {
	versions := f.ownerVersions()
	return map[string]any{"videoId": "vid1", "mine": true, "owner": "alice", "slug": "demo", "title": "demo", "latestN": float64(len(versions)), "versions": versions}
}

// who is the person signed in with args' token: whoever logged in with it, else Alice.
func (f *fakeSite) who(args map[string]any) string {
	token, _ := args["token"].(string)
	if name := f.byToken[sum([]byte(token))]; name != "" {
		return name
	}
	return "Alice"
}

// role is who's role on the video: its owner, Alice, unless the test's project isn't hers.
func (f *fakeSite) role(who string) string {
	switch {
	case f.collaborators[who]:
		return "collaborator"
	case who == "Alice" && (f.project == nil || f.project["mine"] == true || f.owner):
		return "owner"
	}
	return ""
}

// clone answers cli:clone like the site: main's versions, and for the owner and collaborators, with
// branches set, the branches.
func (f *fakeSite) clone(w http.ResponseWriter, who string, args map[string]any) {
	f.cloneArgs = args
	if id, byID := args["videoId"]; byID && id != "vid1" && id != f.project["videoId"] {
		refuse(w, "That project doesn't exist or you can't read it.")
		return
	}
	role := f.role(who)
	if role == "collaborator" && args["branches"] != true {
		refuse(w, "You're a collaborator on this video. Update v2 to clone it and push to its branches: curl -fsSL https://v2.video/install.sh | sh")
		return
	}
	view := f.ownerView()
	if f.project != nil && !f.owner && role != "collaborator" {
		view = maps.Clone(f.project)
	}
	view["role"] = nil
	if role != "" {
		view["role"] = role
		view["mine"] = role == "owner"
	}
	if args["branches"] == true && role != "" {
		view["branches"] = f.summaries()
	}
	reply(w, view)
}

// branch is the branch called name, or nil.
func (f *fakeSite) branch(name any) *fakeBranch {
	for _, b := range f.branches {
		if b.name == name {
			return b
		}
	}
	return nil
}

// summary is b as cli:branches lists it.
func (b *fakeBranch) summary() map[string]any {
	var merged any
	if b.mergedAs > 0 {
		merged = b.mergedAs
	}
	var proposal any
	if b.proposal != nil {
		proposal = b.proposal
	}
	newest := b.versions[len(b.versions)-1]
	return map[string]any{"name": b.name, "by": b.by, "fork": b.fork, "latestN": float64(len(b.versions)), "commit": newest["commit"], "pushers": b.pushers, "proposal": proposal, "mergedAs": merged, "updatedAt": 0.0}
}

func (f *fakeSite) summaries() []map[string]any {
	list := []map[string]any{}
	for _, b := range slices.Backward(f.branches) {
		list = append(list, b.summary())
	}
	return list
}

// branchHead is cli:head's answer for branch name: its newest version, or nil before its first push.
func (f *fakeSite) branchHead(name string) any {
	b := f.branch(name)
	if b == nil {
		return nil
	}
	newest := b.versions[len(b.versions)-1]
	var merged any
	if b.mergedAs > 0 {
		merged = b.mergedAs
	}
	return map[string]any{"n": float64(len(b.versions)), "commit": newest["commit"], "by": b.byOf[len(b.byOf)-1], "fork": b.fork, "mergedAs": merged, "proposal": b.proposal}
}

// branchCall answers cli:branches, cli:branch, cli:propose and cli:merge like the site.
func (f *fakeSite) branchCall(w http.ResponseWriter, fn, who string, args map[string]any) {
	if f.role(who) == "" {
		refuse(w, "That project doesn't exist or you can't read it.")
		return
	}
	if fn == "cli:branches" {
		reply(w, f.summaries())
		return
	}
	name, _ := args["name"].(string)
	if fn != "cli:branch" {
		name, _ = args["branch"].(string)
	}
	b := f.branch(name)
	switch {
	case fn == "cli:propose" && b == nil:
		refuse(w, "There's no branch called "+name+" on v2.video. Push it first: `v2 push`.")
	case b == nil:
		refuse(w, "There's no branch called "+name+" on this video.")
	case fn == "cli:branch":
		reply(w, f.branchView(b))
	case fn == "cli:propose" && b.mergedAs > 0:
		refuse(w, fmt.Sprintf("%s was merged as V%v.", name, b.mergedAs))
	case fn == "cli:propose":
		already := b.proposal != nil
		if !already {
			b.proposal = map[string]any{"by": who, "at": 0.0}
		}
		reply(w, map[string]any{"url": "/alice/demo/branch/" + name, "already": already})
	case f.role(who) != "owner":
		refuse(w, "Only the video's owner can merge into it.")
	default:
		commit, _ := args["commit"].(string)
		if merged, refusal := f.merge(b, commit); refusal != "" {
			refuse(w, refusal)
		} else {
			reply(w, merged)
		}
	}
}

// branchView is cli:branch's answer: b's summary, the main version its newest holds, its merge, and its
// versions with their comments.
func (f *fakeSite) branchView(b *fakeBranch) map[string]any {
	view := b.summary()
	newest := b.versions[len(b.versions)-1]
	view["base"] = newest["base"]
	view["ready"] = nil
	if ready, ok := newest["ready"].(map[string]any); ok {
		check, ok := ready["check"]
		if !ok {
			check = map[string]any{"state": "ok", "parent": f.head()["commit"]}
		}
		view["ready"] = map[string]any{"commit": ready["commit"], "bundle": ready["bundle"], "check": check}
	}
	versions := cloneShaped(b.versions)
	for i, v := range versions {
		v["by"] = b.byOf[i]
		v["comments"] = b.comments[v["n"].(float64)]
		if v["comments"] == nil {
			v["comments"] = []any{}
		}
	}
	view["versions"] = versions
	return view
}

// pushBranch takes a push of a branch's versions like the site: from the owner or a collaborator, never
// to a closed branch, and refused when the branch has a version this push doesn't.
func (f *fakeSite) pushBranch(w http.ResponseWriter, who string, args map[string]any) {
	if f.role(who) == "" {
		refuse(w, "That project doesn't exist or you can't push to it.")
		return
	}
	to := args["branch"].(map[string]any)
	name, fork := to["name"].(string), to["fork"].(float64)
	b := f.branch(name)
	switch {
	case b != nil && b.mergedAs > 0:
		refuse(w, fmt.Sprintf("%s was merged as V%v, so nothing was pushed. Run `v2 sync` to move this folder to main with your work, then make a new branch with `v2 branch <name>`.", name, b.mergedAs))
		return
	case b != nil && b.fork != fork:
		refuse(w, fmt.Sprintf("There's already a branch called %s on this video, made from V%v. Pick another name, or run `v2 switch %s` to work on it.", name, b.fork, name))
		return
	case fork < 1 || fork > float64(len(f.ownerVersions())):
		refuse(w, fmt.Sprintf("This video has no V%v on v2.video.", fork))
		return
	}
	var have []map[string]any
	if b != nil {
		have = b.versions
	}
	var fresh []map[string]any
	pushed := []json.Number{}
	for _, v := range args["versions"].([]any) {
		v := v.(map[string]any)
		n := int(v["n"].(float64))
		stored := n <= len(have) && have[n-1]["commit"] == v["commit"]
		switch {
		case n <= len(have) && !stored:
			refuse(w, fmt.Sprintf("%s has a newer version on v2.video (v%d, %s) that this folder doesn't have, so nothing was pushed. Run `v2 sync`.", name, len(have), b.byOf[len(b.byOf)-1]))
			return
		case n > len(have)+len(fresh)+1:
			refuse(w, fmt.Sprintf("%s v%d can't follow v%d; push the versions in between first.", name, n, len(have)+len(fresh)))
			return
		}
		if missing := f.missingBlob(v, stored); missing != "" {
			refuse(w, fmt.Sprintf("%s v%d needs a blob you haven't uploaded: %s", name, n, missing))
			return
		}
		// Every branch version's bundle is a whole pack whose one ref is the one v2 fetches.
		if why := notWhole(f.stored[v["bundle"].(string)], v["commit"].(string), fmt.Sprintf("refs/v2/branch/%s/v%d", name, n)); !stored && why != "" {
			refuse(w, fmt.Sprintf("%s v%d's bundle can't be checked (%s). Update v2 and push again.", name, n, why))
			return
		}
		if ready, ok := v["ready"].(map[string]any); ok {
			if why := notWhole(f.stored[ready["bundle"].(string)], ready["commit"].(string), fmt.Sprintf("refs/tags/v%d", len(f.ownerVersions())+1)); why != "" {
				refuse(w, fmt.Sprintf("The merge pushed with %s v%d can't be checked (%s). Update v2 and push again.", name, n, why))
				return
			}
		}
		if !stored {
			fresh = append(fresh, v)
			pushed = append(pushed, whole(n))
		}
	}
	if b == nil {
		b = &fakeBranch{name: name, by: who, fork: fork, comments: map[float64][]map[string]any{}}
		f.branches = append(f.branches, b)
	}
	// A repeat of the newest brings its new merge and proof.
	if last := lastOf(args["versions"]); len(fresh) == 0 && last != nil && len(b.versions) > 0 {
		b.versions[len(b.versions)-1]["ready"] = last["ready"]
	}
	for _, v := range fresh {
		b.versions = append(b.versions, v)
		b.byOf = append(b.byOf, who)
	}
	if len(fresh) > 0 && !slices.Contains(b.pushers, who) {
		b.pushers = append(b.pushers, who)
	}
	f.branchPushes = append(f.branchPushes, args)
	reply(w, map[string]any{"videoId": "vid1", "owner": "alice", "slug": "demo", "url": "/alice/demo/branch/" + name, "pushed": pushed, "skipped": []any{}, "branch": name})
}

// head is cli:head's answer: the owner's newest version, the last merge's or else the newest of the
// owner's push and the project clone serves the owner.
func (f *fakeSite) head() map[string]any {
	newest := map[string]any{"n": 0.0, "commit": ""}
	candidates := []map[string]any{lastOf(f.ownerVersions())}
	if f.project["mine"] == true {
		candidates = append(candidates, lastOf(f.project["versions"]))
	}
	for _, m := range f.merges {
		candidates = append(candidates, map[string]any{"n": m["mainN"], "commit": m["commit"]})
	}
	for _, c := range candidates {
		if c != nil && c["n"].(float64) > newest["n"].(float64) {
			newest = map[string]any{"n": c["n"], "commit": c["commit"]}
		}
	}
	return newest
}

// merge does what the site's merge of a branch does: it refuses one with no proposal, a newer version
// than the review showed, or a newest version that doesn't hold main's newest, and otherwise makes the
// merge the newest carries main's next version, credited to everyone who pushed. A refusal is the
// site's message.
func (f *fakeSite) merge(b *fakeBranch, commit string) (map[string]any, string) {
	if b.mergedAs > 0 {
		return map[string]any{"n": b.mergedAs, "already": true, "url": fmt.Sprintf("/alice/demo/v%v", b.mergedAs)}, ""
	}
	newest, head := lastOf(b.versions), f.head()["n"].(float64)
	ready, _ := newest["ready"].(map[string]any)
	switch {
	case b.proposal == nil:
		return nil, b.name + " isn't proposed yet. Ask for a merge first: `v2 propose` on that branch."
	case f.checking > 0:
		f.checking--
		return map[string]any{"checking": true}, ""
	case ready == nil:
		return nil, b.name + "'s newest version was pushed by a v2 that can't prepare a merge. Someone on it needs to update v2 and push again."
	case commit != ready["commit"]:
		return nil, b.name + " has a newer version since you looked. Review it first."
	case newest["base"] != head:
		return nil, fmt.Sprintf("%s was made from V%v. V%v isn't in it. Someone on it needs to sync.", b.name, newest["base"], head)
	}
	merged := cloneShaped([]any{newest})[0]
	merged["n"], merged["commit"], merged["bundle"] = head+1, ready["commit"], ready["bundle"]
	var prompts []any
	for _, v := range b.versions {
		prompts = append(prompts, v["prompts"].([]any)...)
	}
	merged["prompts"], merged["by"] = prompts, credit(b.pushers)
	delete(merged, "ready")
	delete(merged, "base")
	b.mergedAs = head + 1
	f.merges = append(f.merges, map[string]any{"mainN": head + 1, "commit": ready["commit"], "version": merged, "branch": b.name})
	return map[string]any{"n": head + 1, "already": false, "url": fmt.Sprintf("/alice/demo/v%v", head+1)}, ""
}

// credit names people the way the site does: "Sam", "Sam and Priya", "Sam, Priya and Lee".
func credit(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// lastOf is the last of a list of versions, as a test or a push wrote it.
func lastOf(versions any) map[string]any {
	switch vs := versions.(type) {
	case []map[string]any:
		if len(vs) > 0 {
			return vs[len(vs)-1]
		}
	case []any:
		if len(vs) > 0 {
			last, _ := vs[len(vs)-1].(map[string]any)
			return last
		}
	}
	return nil
}

// newOnMain is the numbers of a push's versions that no earlier push to main sent, as the site answers them.
func (f *fakeSite) newOnMain(versions []any) []json.Number {
	pushed := []json.Number{}
	for _, v := range versions {
		if v := v.(map[string]any); !f.has(v) {
			pushed = append(pushed, whole(int(v["n"].(float64))))
		}
	}
	return pushed
}

// download serves a stored blob, or the piece of it that cut picks; first is the request that starts it.
func (f *fakeSite) download(w http.ResponseWriter, blob string, first bool, cut func([]byte) []byte) {
	if f.gone[blob] {
		http.Error(w, "NoSuchKey", http.StatusNotFound)
		return
	}
	data, begun := f.stored[blob], f.downloads[blob] > 0
	if first && !begun && f.failAfter > 0 && len(f.downloads) >= f.failAfter {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	if blob == f.corrupt {
		data = append([]byte{data[0] ^ 1}, data[1:]...)
	}
	if first {
		f.downloads[blob]++
	}
	_, _ = w.Write(cut(data))
}

// peopleCall answers the calls behind v2 people and v2 review, like the site: emails lowercased, one role each.
func (f *fakeSite) peopleCall(w http.ResponseWriter, fn string, args map[string]any) {
	emails := []string{}
	if list, ok := args["emails"].([]any); ok {
		for _, e := range list {
			emails = append(emails, strings.ToLower(strings.TrimSpace(e.(string))))
		}
	}
	switch fn {
	case "cli:people":
		people := make([]map[string]string, 0, len(f.people))
		for email, role := range f.people {
			people = append(people, map[string]string{"email": email, "role": role})
		}
		reviewed := make([]json.Number, len(f.reviewed))
		for i, n := range f.reviewed {
			reviewed[i] = whole(n)
		}
		reply(w, map[string]any{"people": people, "reviewed": reviewed, "url": "/v/demo"})
	case "cli:addPeople":
		results := []map[string]string{}
		for _, e := range emails {
			if !strings.Contains(e, "@") {
				refuse(w, `"`+e+`" isn't an email address.`)
				return
			}
			result := "added"
			if had, ok := f.people[e]; ok && had == args["role"] {
				result = "same"
			} else if ok {
				result = "changed"
			}
			f.people[e] = args["role"].(string)
			results = append(results, map[string]string{"email": e, "result": result})
		}
		reply(w, map[string]any{"results": results, "url": "/v/demo"})
	case "cli:removePeople":
		results := []map[string]any{}
		v := f.visibility[args["videoId"].(string)]
		for _, e := range emails {
			_, had := f.people[e]
			delete(f.people, e)
			results = append(results, map[string]any{"email": e, "removed": had, "public": v == "public" || v == "unlisted"})
		}
		reply(w, results)
	case "cli:sendForReview":
		f.sendForReview(w, args)
	}
}

func (f *fakeSite) sendForReview(w http.ResponseWriter, args map[string]any) {
	latest := 0
	for _, push := range f.pushes {
		for _, v := range push["versions"].([]any) {
			latest = max(latest, int(v.(map[string]any)["n"].(float64)))
		}
	}
	n := latest
	if want, ok := args["n"].(float64); ok {
		n = int(want)
	}
	if n == 0 || n > latest {
		refuse(w, fmt.Sprintf("V%d isn't on v2.video. Run `v2 push` first.", n))
		return
	}
	already := false
	for _, r := range f.reviewed {
		already = already || r == n
	}
	if !already {
		f.reviewed = append(f.reviewed, n)
	}
	clients := 0
	for _, role := range f.people {
		if role == "client" {
			clients++
		}
	}
	reply(w, map[string]any{"n": whole(n), "already": already, "clients": whole(clients), "url": fmt.Sprintf("/v/demo/%d", n)})
}

// whole writes n the way the site does: 1.0, not 1.
func whole(n int) json.Number {
	return json.Number(strconv.Itoa(n) + ".0")
}

func (f *fakeSite) listFolders(w http.ResponseWriter, args map[string]any) {
	folders := make([]map[string]any, 0, len(f.folders))
	for _, name := range f.folders {
		n := 0
		for _, in := range f.filed {
			if in == name {
				n++
			}
		}
		folders = append(folders, map[string]any{"name": name, "count": n})
	}
	var current any
	if id, ok := args["videoId"].(string); ok && f.filed[id] != "" {
		current = f.filed[id]
	}
	reply(w, map[string]any{"folders": folders, "current": current})
}

// moveToFolder matches a name the way the site does: trimmed, ignoring case.
func (f *fakeSite) moveToFolder(w http.ResponseWriter, args map[string]any) {
	if f.notOwner {
		refuse(w, "That project doesn't exist or you can't read it.")
		return
	}
	id := args["videoId"].(string)
	before, to, created := f.filed[id], "", false
	if name, ok := args["folder"].(string); ok {
		name = strings.TrimSpace(name)
		if name == "" {
			refuse(w, "Give the folder a name.")
			return
		}
		for _, have := range f.folders {
			if strings.EqualFold(have, name) {
				to = have
			}
		}
		if to == "" {
			to, created = name, true
			f.folders = append(f.folders, name)
		}
	}
	if to == "" {
		delete(f.filed, id)
	} else {
		f.filed[id] = to
	}
	var folder any
	if to != "" {
		folder = to
	}
	reply(w, map[string]any{"folder": folder, "created": created, "changed": before != to, "url": "/v/demo"})
}
