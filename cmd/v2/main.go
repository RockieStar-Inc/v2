// Command v2 is version control for AI video projects: the code and text through git, and the media
// in its own store.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/agentnativeinc/v2/internal/media"
	"github.com/agentnativeinc/v2/internal/platform"
	"github.com/spf13/cobra"
)

// version is set at release build time: go build -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	root := &cobra.Command{
		Use:   "v2",
		Short: "Version control for AI video projects",
		Long: `v2 saves every version of a video project: the code and text through git,
and the footage, music and renders in its own store, so any version comes back exactly.

Getting started:
  cd your-video-project     (or a new empty folder)
  v2 init                   sets it up and teaches Claude Code / Codex to use v2 (AGENTS.md)
                            run it in the video's own folder, never in ~, Desktop or Documents
  claude                    then ask for edits as usual; it saves a version after each one
  v2 diff                   watch every version in the browser, compare two, leave timed comments

Needs git and ffmpeg. ` + platform.InstallHint("ffmpeg") + `.`,
		Version:      version,
		SilenceUsage: true, // on error, print just the error, not the whole help text
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			startJSON()
			if offline() {
				return goOffline(cmd) // no update check and no setup refresh: both use the network
			}
			if cmd.Annotations[localAnnotation] != "" {
				return nil
			}
			if cmd.Name() != "update" {
				notifyUpdate()
			}
			if cmd.Name() != "update" && cmd.Name() != "setup" {
				setUpNewVersion()
			}
			return nil
		},
	}
	root.PersistentFlags().BoolVar(&offlineFlag, "offline", false, "make no network call (same as V2_OFFLINE=1); commands that need v2.video fail at once")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return codedError{code: "usage", err: err} })

	root.AddCommand(
		initCmd(),
		&cobra.Command{
			Use:   "guide",
			Short: "Print how an agent uses v2, for this version",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				_, err := os.Stdout.WriteString(agentsSection)
				return err
			},
		},
		remote(setupCmd()),
		cloneCmd(),
		importCmd(),
		saveCmd(),
		diffCmd(),
		withJSON(local(&cobra.Command{
			Use:   "log",
			Short: "List saved versions, newest first",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runLog(".") },
		})),
		withJSON(&cobra.Command{
			Use:   "comments",
			Short: "List open comments from the v2 diff page and v2.video",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runComments(".") },
		}),
		remote(&cobra.Command{
			Use:   "login",
			Short: "Sign in to v2.video in the browser, so push can upload",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runLogin() },
		}),
		remote(&cobra.Command{
			Use:   "logout",
			Short: "Sign this computer out of v2.video",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runLogout() },
		}),
		remote(pushCmd()),
		remote(publishCmd()),
		remote(&cobra.Command{
			Use:   "unpublish",
			Short: "Make this project private again: only you and the people you added can watch it",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runVisibility(".", "private") },
		}),
		remote(peopleCmd()),
		remote(&cobra.Command{
			Use:   "review [vN]",
			Short: "Let clients watch a pushed version (the latest if none is given)",
			Args:  cobra.MaximumNArgs(1),
			RunE:  func(_ *cobra.Command, args []string) error { return runReview(".", args) },
		}),
		remote(foldersCmd()),
		withJSON(local(&cobra.Command{
			Use:   "restore <vN>",
			Short: "Bring the folder back to version N of the branch it is on exactly (saved as a new version)",
			Args:  cobra.ExactArgs(1),
			RunE:  func(_ *cobra.Command, args []string) error { return runRestore(".", args[0]) },
		})),
		archiveCmd(),
		exportCmd(),
		remote(syncCmd()),
		&cobra.Command{
			Use:   "branch [name] [vN]",
			Short: "List the branches; with a name, make that branch from main's newest version, or from main's vN, and move this folder onto it",
			Args:  cobra.MaximumNArgs(2),
			RunE:  func(_ *cobra.Command, args []string) error { return runBranch(".", args) },
		},
		&cobra.Command{
			Use:   "switch <name>",
			Short: "Move this folder to a branch's newest version, or to main",
			Args:  cobra.ExactArgs(1),
			RunE:  func(_ *cobra.Command, args []string) error { return runSwitch(".", args[0]) },
		},
		remote(&cobra.Command{
			Use:   "propose",
			Short: "Ask the video's owner to merge the branch this folder is on into main",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runPropose(".") },
		}),
		mergeCmd(),
		remote(&cobra.Command{
			Use:   "update",
			Short: "Replace this v2 with the latest release, checked against v2.video's signature",
			Args:  cobra.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return runUpdate() },
		}),
	)

	usageArgs(root)

	// Execute only returns the error; without this the process exits 0 and agents think it worked.
	if err := root.Execute(); err != nil {
		if wantsJSON() {
			emitError(err)
		}
		os.Exit(1)
	}
}

func syncCmd() *cobra.Command {
	var keep []string
	var undo bool
	c := &cobra.Command{
		Use:   "sync",
		Short: "Bring in what's newer on v2.video: main's newer versions, or on a branch its own and then main's",
		Example: "  v2 sync --keep mine <file>...     sync, keeping your version of each media file both sides changed\n" +
			"  v2 sync --keep theirs <file>...   sync, taking the other side's version of each of them\n" +
			"  v2 sync --keep <file>...          in a sync under way, keep each file one side deleted and the other changed, as it is now",
		Args: cobra.ArbitraryArgs,
		RunE: func(_ *cobra.Command, files []string) error {
			if undo {
				return undoSync(".")
			}
			if len(files) > 0 {
				if len(keep) != 1 || (keep[0] != "mine" && keep[0] != "theirs") {
					return errors.New("`v2 sync` takes files only after --keep mine or --keep theirs: `v2 sync --keep mine <file>` keeps your version of a media file both sides changed, `--keep theirs` takes the other side's")
				}
				return syncKeeping(".", keep[0], files)
			}
			if len(keep) > 0 {
				return keepFiles(".", keep)
			}
			return runSync(".")
		},
	}
	c.Flags().StringArrayVar(&keep, "keep", nil, "keep `<file>` (repeatable); see the three uses in the examples above")
	c.Flags().BoolVar(&undo, "undo", false, "go back to before a sync that is under way or was stopped")
	return c
}

func publishCmd() *cobra.Command {
	var unlisted bool
	c := &cobra.Command{
		Use:   "publish",
		Short: "Make this project public on v2.video: anyone can watch it, and it shows on your profile, in feeds and in search",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if unlisted {
				return runVisibility(".", "unlisted")
			}
			return runVisibility(".", "public")
		},
	}
	c.Flags().BoolVar(&unlisted, "unlisted", false, "anyone with the link can watch it, and it isn't on your profile, in feeds or in search")
	return c
}

func mergeCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "merge <name>",
		Short: "On main, review a branch; with --yes after the user's yes, make the newest version the review showed main's next one",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runMerge(".", args[0], yes) },
	}
	c.Flags().BoolVar(&yes, "yes", false, "the user said yes to the review: merge what it showed, if nothing was pushed since")
	return c
}

func peopleCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "people",
		Short: "List the people added to this project on v2.video",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runPeople(".") },
	}
	var client bool
	add := &cobra.Command{
		Use:   "add <email>...",
		Short: "Add these emails to this project: collaborators watch, comment and push branches of it; clients (--client) only watch and comment",
		Args:  cobra.MinimumNArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runPeopleAdd(".", args, client) },
	}
	add.Flags().BoolVar(&client, "client", false, "add them as clients: people outside the team who watch and give feedback on versions sent for review")
	c.AddCommand(add, &cobra.Command{
		Use:   "remove <email>...",
		Short: "Stop these emails from opening this project",
		Args:  cobra.MinimumNArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runPeopleRemove(".", args) },
	})
	return c
}

func importCmd() *cobra.Command {
	var as string
	c := &cobra.Command{
		Use:   "import <files>...",
		Short: "Bring footage into the project (lands in assets/imported/<name>)",
		Args:  cobra.MinimumNArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runImport(".", args, as) },
	}
	c.Flags().StringVar(&as, "as", "", "name to use inside assets/ (one file only)")
	return c
}

func pushCmd() *cobra.Command {
	var folder string
	c := &cobra.Command{
		Use:   "push",
		Short: "Upload every saved version to v2.video (private) and print its link",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var to *string
			if cmd.Flags().Changed("folder") {
				if strings.TrimSpace(folder) == "" {
					return errors.New("give the folder a name")
				}
				to = &folder
			}
			if err := media.Need(); err != nil {
				return err
			}
			return runPush(".", to)
		},
	}
	c.Flags().StringVar(&folder, "folder", "", "then put the video in your folder on v2.video with this name, making it if needed")
	return c
}

func saveCmd() *cobra.Command {
	var message, model, assemble, render string
	var prompts, change, resolves []string
	c := &cobra.Command{
		Use:   "save",
		Short: "Save a new version (v1, v2, ...)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			changes, err := checkSaveFlags(message, prompts, change)
			if err != nil {
				return err
			}
			version, err := runSave(".", saveInput{message: message, prompts: prompts, model: model, changes: changes, assemble: assemble, render: render, resolves: resolves})
			if err != nil {
				return err
			}
			_, err = emit(savedJSON(".", version))
			return err
		},
	}
	withJSON(c)
	c.Flags().StringVarP(&message, "message", "m", "", "title: a one-line summary of what this version is")
	c.Flags().StringArrayVar(&prompts, "prompt", nil, "one of the user's messages that asked for this version, word for word, repeatable")
	c.Flags().StringVar(&model, "model", "", "the model that made this version, e.g. claude-opus-5-5")
	c.Flags().StringArrayVar(&change, "change", nil, "one change, repeatable: \"0:04-0:09 video assets/generated/broll.mp4: new b-roll\", \"cut 0:03.4 3.4s removed the slow intro\", or no time for the whole video")
	c.Flags().StringVar(&assemble, "assemble", "", "command that rebuilds the final video (overrides .v2/config.json for this save)")
	c.Flags().StringVar(&render, "render", "", "the rendered video for this version (overrides .v2/config.json for this save)")
	c.Flags().StringArrayVar(&resolves, "resolves", nil, "a comment this version fixes, repeatable: --resolves c3")
	return c
}

func diffCmd() *cobra.Command {
	var port int
	var noOpen bool
	c := &cobra.Command{
		Use:   "diff",
		Short: "Open every version in the browser, to watch one or compare two",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := media.Need(); err != nil {
				return err
			}
			return runDiff(".", port, !noOpen)
		},
	}
	c.Flags().IntVar(&port, "port", 0, "port to serve on (default: any free one)")
	c.Flags().BoolVar(&noOpen, "no-open", false, "print the address instead of opening the browser")
	return c
}

func cloneCmd() *cobra.Command {
	return remote(&cobra.Command{
		Use:   "clone <address> [dir]",
		Short: "Download a project from v2.video with all its versions (owner/slug or its link)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			dir := ""
			if len(args) == 2 {
				dir = args[1]
			}
			return runClone(args[0], dir)
		},
	})
}

func initCmd() *cobra.Command {
	var layout string
	c := &cobra.Command{
		Use:   "init",
		Short: "Start tracking this folder",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if layout != layoutVideo && layout != layoutArchive {
				return codedError{code: "usage", err: fmt.Errorf("--layout is %q or %q, not %q", layoutVideo, layoutArchive, layout)}
			}
			if layout == layoutVideo {
				if err := media.Need(); err != nil {
					return err
				}
			}
			return runInit(".", layout)
		},
	}
	c.Flags().StringVar(&layout, "layout", layoutVideo, "\"archive\" for a plain archive folder: no project layout, every binary in the store, every text file in git (docs/archive.md)")
	return c
}

// usageArgs makes an argument count that doesn't fit, in c or any command under it, a "usage" error.
func usageArgs(c *cobra.Command) {
	if args := c.Args; args != nil {
		c.Args = func(cmd *cobra.Command, given []string) error {
			if err := args(cmd, given); err != nil {
				return codedError{code: "usage", err: err}
			}
			return nil
		}
	}
	for _, sub := range c.Commands() {
		usageArgs(sub)
	}
}
