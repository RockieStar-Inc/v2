package e2e

import (
	"strings"
	"testing"
)

func TestPeopleAndReview(t *testing.T) {
	site, env := newSite(t)
	proj := t.TempDir()
	newProject(t, proj)
	put(t, proj, "src/edit.txt", "a")
	save(t, proj, "-m", "first", "--change", "title card")
	if out, code := v2(t, proj, env, "people", "add", "a@example.com"); code != 1 || !strings.Contains(out, "Run v2 push first") {
		t.Fatalf("adding someone before any push: exit %d: %s", code, out)
	}
	mustRun(t, proj, env, "login")
	mustRun(t, proj, env, "push")

	if out := mustRun(t, proj, env, "people"); !strings.Contains(out, "nobody is added") {
		t.Fatalf("people on a new project: %s", out)
	}
	for _, step := range []struct {
		args []string
		want string
	}{
		{[]string{"people", "add", "Ann@Example.com", "bo@example.com"}, "added ann@example.com as a collaborator; v2.video emailed them a link"},
		{[]string{"people", "add", "ann@example.com"}, "ann@example.com was already a collaborator"},
		{[]string{"people", "add", "--client", "cy@example.com"}, "added cy@example.com as a client"},
		{[]string{"people", "add", "--client", "bo@example.com"}, "bo@example.com is now a client; v2.video emailed them a new link"},
		{[]string{"people", "remove", "ann@example.com", "zed@example.com"}, "removed ann@example.com"},
	} {
		if out := mustRun(t, proj, env, step.args...); !strings.Contains(out, step.want) {
			t.Fatalf("%v: want %q in: %s", step.args, step.want, out)
		}
	}
	if out := mustRun(t, proj, env, "people", "remove", "zed@example.com"); !strings.Contains(out, "zed@example.com wasn't on this project") {
		t.Fatalf("removing someone never added: %s", out)
	}
	for _, publish := range [][]string{{"publish"}, {"publish", "--unlisted"}} {
		mustRun(t, proj, env, publish...)
		mustRun(t, proj, env, "people", "add", "dee@example.com")
		if out := mustRun(t, proj, env, "people", "remove", "dee@example.com"); !strings.Contains(out, "they can't comment anymore, though anyone with the link can still watch it") || strings.Contains(out, "can't open it") {
			t.Fatalf("removing someone after %v: %s", publish, out)
		}
	}
	mustRun(t, proj, env, "unpublish")
	if out, code := v2(t, proj, env, "people", "add", "not-an-email"); code != 1 || !strings.Contains(out, "isn't an email address") {
		t.Fatalf("a bad email must be refused with the site's reason: exit %d: %s", code, out)
	}
	out := mustRun(t, proj, env, "people")
	if !strings.Contains(out, "bo@example.com: client") || !strings.Contains(out, "cy@example.com: client") || strings.Contains(out, "ann@") || !strings.Contains(out, "clients see nothing") {
		t.Fatalf("people after changes: %s", out)
	}

	put(t, proj, "src/edit.txt", "b")
	save(t, proj, "-m", "second", "--change", "new ending")
	mustRun(t, proj, env, "push")
	if out := mustRun(t, proj, env, "review"); !strings.Contains(out, "sent v2 for review: 2 client(s) can watch it now; v2.video emailed them a link") || !strings.Contains(out, "https://site.test/v/demo/2") {
		t.Fatalf("review sends the latest pushed version: %s", out)
	}
	if out := mustRun(t, proj, env, "review", "V1"); !strings.Contains(out, "sent v1 for review") {
		t.Fatalf("review vN: %s", out)
	}
	if out := mustRun(t, proj, env, "review", "v1"); !strings.Contains(out, "v1 was already sent for review") {
		t.Fatalf("review twice: %s", out)
	}
	if out, code := v2(t, proj, env, "review", "v9"); code != 1 || !strings.Contains(out, "V9 isn't on v2.video") {
		t.Fatalf("review of a version never pushed: exit %d: %s", code, out)
	}
	if out, code := v2(t, proj, env, "review", "latest"); code != 1 || !strings.Contains(out, `"latest" isn't a version`) {
		t.Fatalf("review of a non-version: exit %d: %s", code, out)
	}
	if out := mustRun(t, proj, env, "people"); !strings.Contains(out, "sent for review (clients see only these): v2, v1") {
		t.Fatalf("people lists versions sent for review: %s", out)
	}
	site.mu.Lock()
	clients := len(site.people)
	site.mu.Unlock()
	if clients != 2 {
		t.Fatalf("site has %d people, want 2", clients)
	}
}

func TestReviewWithoutClients(t *testing.T) {
	_, env := newSite(t)
	proj := t.TempDir()
	newProject(t, proj)
	put(t, proj, "src/edit.txt", "a")
	save(t, proj, "-m", "first", "--change", "title card")
	mustRun(t, proj, env, "login")
	mustRun(t, proj, env, "push")
	if out := mustRun(t, proj, env, "review"); !strings.Contains(out, "No clients are added yet") {
		t.Fatalf("review with no clients should say how to add one: %s", out)
	}
}
