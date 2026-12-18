package main

import (
	"errors"
	"fmt"

	"github.com/agentnativeinc/v2/internal/gitx"
)

// pushedProject is the signed-in login and the v2.video id of the project in dir.
func pushedProject(dir string) (login, string, error) {
	dir, err := findProject(dir)
	if err != nil {
		return login{}, "", err
	}
	videoID := gitx.Config(dir, "v2.video")
	if videoID == "" {
		return login{}, "", errors.New("this project isn't on v2.video yet. Run v2 push first, then try again")
	}
	l, err := readLogin()
	return l, videoID, err
}

func runVisibility(dir, visibility string) error {
	l, videoID, err := pushedProject(dir)
	if err != nil {
		return err
	}
	var out struct {
		Changed bool   `json:"changed"`
		URL     string `json:"url"`
	}
	if err := l.call("mutation", "cli:setVisibility", l.authed(map[string]any{"videoId": videoID, "visibility": visibility}), &out); err != nil {
		return err
	}
	link := l.Site + out.URL
	switch {
	case visibility == "public" && out.Changed:
		fmt.Printf("public: anyone can watch it, and it shows on your profile, in feeds and in search: %s\n", link)
		fmt.Println("To share it with only people who have the link, run v2 publish --unlisted.")
	case visibility == "unlisted" && out.Changed:
		fmt.Printf("unlisted: anyone with the link can watch it. It isn't on your profile, in feeds or in search: %s\n", link)
	case visibility != "private":
		fmt.Printf("already %s: %s\n", visibility, link)
	case out.Changed:
		fmt.Printf("private: only you and the people you added can watch it now. Links you shared stop working: %s\n", link)
	default:
		fmt.Printf("already private: %s\n", link)
	}
	return nil
}
