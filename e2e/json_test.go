package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

type logJSON struct {
	Branch   string `json:"branch"`
	Versions []struct {
		Version  string            `json:"version"`
		Name     string            `json:"name"`
		Message  string            `json:"message"`
		SavedAt  string            `json:"saved_at"`
		Prompts  []string          `json:"prompts"`
		Model    string            `json:"model"`
		Changes  []map[string]any  `json:"changes"`
		Recipe   []string          `json:"recipe"`
		Assets   []string          `json:"assets"`
		Assemble string            `json:"assemble"`
		Render   string            `json:"render"`
		Archived string            `json:"archived"`
		Meta     map[string]string `json:"meta"`
	} `json:"versions"`
}

type savedJSON struct {
	Saved   bool   `json:"saved"`
	Version string `json:"version"`
	Name    string `json:"name"`
	Branch  string `json:"branch"`
}

// --json prints one object of the documented shape on stdout, and errors as {"error":{"code","message"}}.
func TestJSONOutput(t *testing.T) {
	proj := t.TempDir()
	newProject(t, proj)

	var empty logJSON
	jsonRun(t, proj, 0, &empty, "log")
	if empty.Branch != "main" || empty.Versions == nil || len(empty.Versions) != 0 {
		t.Fatalf("log of no versions: %+v", empty)
	}

	put(t, proj, "src/Video.tsx", "1\n")
	writeRandom(t, filepath.Join(proj, "out/final.mp4"), 1<<20)
	var saved savedJSON
	jsonRun(t, proj, 0, &saved, "save", "-m", "first cut", "--change", "0:01-0:02 text src/Video.tsx: title", "--prompt", "make it", "--model", "m1")
	if saved != (savedJSON{Saved: true, Version: "v1", Name: "v1", Branch: "main"}) {
		t.Fatalf("save: %+v", saved)
	}
	jsonRun(t, proj, 0, &saved, "save", "-m", "again", "--change", "nothing", "--prompt", "again")
	if saved.Saved || saved.Version != "" {
		t.Fatalf("save with nothing changed: %+v", saved)
	}
	put(t, proj, "src/Video.tsx", "2\n")
	save(t, proj, "-m", "second", "--change", "edit")

	var log logJSON
	jsonRun(t, proj, 0, &log, "log")
	if len(log.Versions) != 2 || log.Versions[0].Version != "v2" || log.Versions[1].Version != "v1" {
		t.Fatalf("log: want v2 then v1: %+v", log)
	}
	v1 := log.Versions[1]
	if v1.Message != "first cut" || v1.Model != "m1" || len(v1.Prompts) != 1 || v1.Changes[0]["src"] != "src/Video.tsx" ||
		v1.Render != "out/final.mp4" || v1.SavedAt == "" || v1.Meta == nil || len(v1.Assets) != 1 || v1.Assets[0] != "+ out/final.mp4" {
		t.Fatalf("log v1: %+v", v1)
	}
	if v2 := log.Versions[0]; len(v2.Recipe) != 1 || v2.Recipe[0] != "M src/Video.tsx" || len(v2.Assets) != 0 {
		t.Fatalf("log v2: %+v", v2)
	}

	var restored struct {
		Restored string `json:"restored"`
		Name     string `json:"name"`
		Version  string `json:"version"`
		NewName  string `json:"new_name"`
		Branch   string `json:"branch"`
	}
	jsonRun(t, proj, 0, &restored, "restore", "v1")
	if restored.Restored != "v1" || restored.Version != "v3" || restored.NewName != "v3" || restored.Branch != "main" {
		t.Fatalf("restore: %+v", restored)
	}
	if read(t, filepath.Join(proj, "src/Video.tsx")) != "1\n" {
		t.Fatal("restore --json didn't restore")
	}
	refusedJSON(t, proj, "not_found", "restore", "v9")

	// A comment left on the diff page.
	put(t, proj, ".v2/comments/comments.json", `[{"id":"c1","version":"v3","at":1.5,"text":"louder","created_at":"2026-12-01T00:00:00Z","drawing":"c1.png"}]`)
	var comments struct {
		Comments []struct {
			ID      string           `json:"id"`
			Source  string           `json:"source"`
			Version string           `json:"version"`
			At      float64          `json:"at"`
			Text    string           `json:"text"`
			Drawing string           `json:"drawing"`
			Author  string           `json:"author"`
			Mine    bool             `json:"mine"`
			Replies []map[string]any `json:"replies"`
		} `json:"comments"`
		SiteError string `json:"site_error"`
	}
	jsonRun(t, proj, 0, &comments, "comments")
	if len(comments.Comments) != 1 {
		t.Fatalf("comments: %+v", comments)
	}
	c := comments.Comments[0]
	if c.ID != "c1" || c.Source != "local" || c.At != 1.5 || c.Text != "louder" || !c.Mine || c.Replies == nil || c.Drawing != filepath.Join(proj, ".v2/comments/c1.png") && filepath.Base(c.Drawing) != "c1.png" {
		t.Fatalf("comment: %+v", c)
	}

	// Errors, also before the command runs: outside a project, and a flag that doesn't parse.
	outside := t.TempDir()
	refusedJSON(t, outside, "error", "log")
	refusedJSON(t, proj, "usage", "log", "--no-such-flag")
	refusedJSON(t, proj, "error", "save", "-m", "x", "--change", "y") // no --prompt
	if _, err := os.Stat(filepath.Join(proj, ".v2/comments/comments.json")); err != nil {
		t.Fatal(err)
	}
}
