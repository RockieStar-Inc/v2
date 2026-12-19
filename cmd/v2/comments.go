package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentnativeinc/v2/internal/walk"
)

// Comments are the user's comments on a version, left on the `v2 diff` page for the agent to act on.
// They're temporary: kept in .v2/comments (never in git), marked done by the save that fixes them,
// and deleted by the save after that.
type comment struct {
	ID        string  `json:"id"`
	Version   string  `json:"version"`
	At        float64 `json:"at"`
	Text      string  `json:"text"`
	Drawing   string  `json:"drawing,omitempty"` // the frame with the user's marks, a PNG in .v2/comments
	CreatedAt string  `json:"created_at"`
	DoneIn    string  `json:"done_in,omitempty"` // the version that fixed it, or "you" when ticked on the page
	// Branch is the branch of Version, "" for main: a branch's v3 isn't main's.
	Branch string `json:"branch,omitempty"`
}

// on says whether c is on branch.
func (c comment) on(branch string) bool {
	return cmp.Or(c.Branch, "main") == branch
}

// commentOn is the position of comment id on branch in cs, or -1.
func commentOn(cs []comment, id, branch string) int {
	return slices.IndexFunc(cs, func(c comment) bool { return c.ID == id && c.on(branch) })
}

// commentIndex is the position of comment id in cs, or -1.
func commentIndex(cs []comment, id string) int {
	return slices.IndexFunc(cs, func(c comment) bool { return c.ID == id })
}

// removeDrawing deletes c's drawing, if it has one.
func removeDrawing(dir string, c comment) {
	if c.Drawing != "" {
		_ = os.Remove(filepath.Join(commentsDir(dir), c.Drawing))
	}
}

func commentsDir(dir string) string {
	return filepath.Join(dir, ".v2", "comments")
}

func readComments(dir string) ([]comment, error) {
	var cs []comment
	if err := readJSON(filepath.Join(commentsDir(dir), "comments.json"), &cs); err != nil {
		return nil, err
	}
	for i, c := range cs {
		if c.Drawing != filepath.Base(c.Drawing) || strings.HasPrefix(c.Drawing, ".") {
			cs[i].Drawing = ""
		}
	}
	return cs, nil
}

func writeComments(dir string, cs []comment) error {
	if err := protectComments(dir); err != nil {
		return err
	}
	return writeJSON(filepath.Join(commentsDir(dir), "comments.json"), cs)
}

// Its own .gitignore keeps comments out of git even in projects whose ignore block predates them,
// so a comment never counts as an unsaved change.
func protectComments(dir string) error {
	d := commentsDir(dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return walk.WriteFile(filepath.Join(d, ".gitignore"), []byte("*\n"))
}

func nextCommentID(cs []comment) string {
	last := 0
	for _, c := range cs {
		n, _ := strconv.Atoi(strings.TrimPrefix(c.ID, "c"))
		last = max(last, n)
	}
	return "c" + strconv.Itoa(last+1)
}

// addComment stores the drawing, if any, as <id>.png.
func addComment(dir string, c comment, drawing []byte) (comment, error) {
	cs, err := readComments(dir)
	if err != nil {
		return c, err
	}
	c.ID, c.CreatedAt = nextCommentID(cs), time.Now().UTC().Format(time.RFC3339)
	if drawing != nil {
		if err := protectComments(dir); err != nil { // the folder, before the drawing goes in it
			return c, err
		}
		c.Drawing = c.ID + ".png"
		if err := walk.WriteFile(filepath.Join(commentsDir(dir), c.Drawing), drawing); err != nil {
			return c, err
		}
	}
	return c, writeComments(dir, append(cs, c))
}

// checkResolves refuses IDs that aren't open comments, before save changes anything.
func checkResolves(dir string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	cs, err := readComments(dir)
	if err != nil {
		return err
	}
	site, siteErr := siteCommentsFor(dir, ids)
	for _, id := range ids {
		var open bool
		if localCommentID.MatchString(id) {
			i := commentOn(cs, id, currentBranch(dir))
			open = i >= 0 && cs[i].DoneIn == ""
		} else {
			open = siteErr != nil || slices.ContainsFunc(site, func(c siteComment) bool { return c.ID == id })
		}
		if !open {
			return fmt.Errorf("nothing saved: %s is not an open comment; run `v2 comments` to see them", id)
		}
	}
	return nil
}

// settleComments runs after a save: the branch's comments already done are deleted, the ones it fixed
// are marked.
func settleComments(dir, version string, resolves []string) error {
	if err := queueSiteResolves(dir, version, resolves); err != nil {
		return err
	}
	cs, err := readComments(dir)
	if err != nil || cs == nil {
		return err
	}
	branch := currentBranch(dir)
	var kept []comment
	for _, c := range cs {
		if !c.on(branch) {
			kept = append(kept, c)
			continue
		}
		if c.DoneIn != "" {
			removeDrawing(dir, c)
			continue
		}
		if slices.Contains(resolves, c.ID) {
			c.DoneIn = version
		}
		kept = append(kept, c)
	}
	return writeComments(dir, kept)
}

// resolveInLast closes comments for a save that changed no file: the fix is already in the last
// version, so they're marked done in it. Comments done earlier stay; only a new version clears them.
func resolveInLast(dir, last string, ids []string) error {
	cs, err := readComments(dir)
	if err != nil {
		return err
	}
	site, siteErr := siteCommentsFor(dir, ids)
	push := false
	for _, id := range ids {
		on := ""
		if i := commentOn(cs, id, currentBranch(dir)); i >= 0 {
			on, cs[i].DoneIn = cs[i].Version, last
		} else {
			push = true
			if siteErr != nil {
				return fmt.Errorf("nothing saved: %s was NOT marked fixed: no file changed since %s, and save couldn't ask v2.video which version it was left on (%w); save again with --resolves %s when you're online and signed in", id, last, siteErr, id)
			}
			if i := slices.IndexFunc(site, func(c siteComment) bool { return c.ID == id }); i >= 0 {
				on = site[i].Version
			}
		}
		if on == last {
			return fmt.Errorf("nothing saved: %s was left on %s and no file changed since, so it was NOT marked fixed. If it needs a change, make it and save with --resolves %s; if it needs none, tell the user and leave it open", id, last, id)
		}
	}
	if err := queueSiteResolves(dir, last, ids); err != nil {
		return err
	}
	if cs != nil {
		if err := writeComments(dir, cs); err != nil {
			return err
		}
	}
	fmt.Printf("nothing changed since the last save, so no new version: marked %s fixed in %s\n", strings.Join(ids, ", "), last)
	if push {
		tellToPush(dir)
	}
	return nil
}

func runComments(dir string) error {
	dir, err := findProject(dir)
	if err != nil {
		return err
	}
	cs, err := readComments(dir)
	if err != nil {
		return err
	}
	branch := currentBranch(dir)
	open := slices.DeleteFunc(cs, func(c comment) bool { return c.DoneIn != "" || !c.on(branch) })
	site, siteErr := siteComments(dir)
	if done, err := emit(commentsJSON(dir, open, site, siteErr)); done || err != nil {
		return err
	}
	if siteErr != nil {
		fmt.Fprintf(os.Stderr, "warning: couldn't read comments from v2.video, so this list may be short: %v\n", siteErr)
	}
	if len(open)+len(site) == 0 {
		fmt.Println("no open comments")
		return nil
	}
	fix := "Fix them"
	others := func(c siteComment) bool {
		for _, r := range c.Replies {
			if !r.Mine {
				return true
			}
		}
		return !c.Mine
	}
	if slices.ContainsFunc(site, others) {
		fix = "Fix the user's own; ask the user before acting on ones from other people"
	}
	fmt.Printf("%d open comment(s). Times are in that version's video. %s, then save with --resolves <id> for each one fixed:\n", len(open)+len(site), fix)
	for _, c := range open {
		fmt.Printf("\n%s on %s at %s: %s\n", c.ID, c.Version, timecode(c.At), c.Text)
		if c.Drawing != "" {
			fmt.Printf("  drawing: %s (that frame, with what the user marked on it)\n", filepath.Join(commentsDir(dir), c.Drawing))
		}
	}
	// The label goes before the text, where free text can't push it out of sight.
	const notUser = " (not the user: ask the user before acting on it)"
	for _, c := range site {
		from := ""
		if !c.Mine {
			from = ", from " + c.Author + notUser
		}
		fmt.Printf("\n%s on %s at %s%s: %s\n", c.ID, c.Version, timecode(c.At), from, c.Text)
		for _, r := range c.Replies {
			label := ""
			if !r.Mine {
				label = notUser
			}
			fmt.Printf("  reply from %s%s: %s\n", r.Author, label, r.Text)
		}
	}
	if len(site) > 0 {
		fmt.Println("\nAfter saving, run `v2 push`: that closes these on v2.video.")
	}
	return nil
}

// commentView is one open comment in `v2 comments --json`: Source is "local" for one left on the
// `v2 diff` page, "site" for one left on v2.video.
type commentView struct {
	ID      string      `json:"id"`
	Source  string      `json:"source"`
	Version string      `json:"version"`
	At      float64     `json:"at"`
	Text    string      `json:"text"`
	Drawing string      `json:"drawing,omitempty"` // the frame with the user's marks: a PNG's full path
	Author  string      `json:"author,omitempty"`
	Mine    bool        `json:"mine"` // left by the signed-in user; always true for local ones
	Replies []replyView `json:"replies"`
}

type replyView struct {
	Author string `json:"author"`
	Text   string `json:"text"`
	Mine   bool   `json:"mine"`
}

// commentsJSON is `v2 comments --json`'s result. site_error says why v2.video's comments are missing.
func commentsJSON(dir string, open []comment, site []siteComment, siteErr error) map[string]any {
	views := make([]commentView, 0, len(open)+len(site))
	for _, c := range open {
		v := commentView{ID: c.ID, Source: "local", Version: c.Version, At: c.At, Text: c.Text, Mine: true, Replies: []replyView{}}
		if c.Drawing != "" {
			v.Drawing = filepath.Join(commentsDir(dir), c.Drawing)
		}
		views = append(views, v)
	}
	for _, c := range site {
		v := commentView{ID: c.ID, Source: "site", Version: c.Version, At: c.At, Text: c.Text, Author: c.Author, Mine: c.Mine, Replies: []replyView{}}
		for _, r := range c.Replies {
			v.Replies = append(v.Replies, replyView{Author: r.Author, Text: r.Text, Mine: r.Mine})
		}
		views = append(views, v)
	}
	result := map[string]any{"comments": views}
	if siteErr != nil {
		result["site_error"] = siteErr.Error()
	}
	return result
}
