package main

// The offline switch: with V2_OFFLINE=1 or --offline, v2 makes no network call at all. No update
// check, no setup refresh, no call to v2.video and no download. A command that only talks to
// v2.video fails at once; a local command that would ask the site something carries on without it,
// as it does when the site doesn't answer.

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/agentnativeinc/v2/internal/gitx"
	"github.com/spf13/cobra"
)

// errOffline is what every network call returns while v2 is offline.
var errOffline = errors.New("v2 is offline (V2_OFFLINE=1 or --offline), so it made no network call")

// remoteAnnotation marks a command that does nothing without the network: v2.video, or the agents' plugin
// downloads `v2 setup` runs.
const remoteAnnotation = "v2.remote"

// offlineFlag is the global --offline flag.
var offlineFlag bool

// offline says whether this run may make no network call.
func offline() bool {
	if offlineFlag {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("V2_OFFLINE"))) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// noNetwork answers every HTTP request with errOffline, before any connection is made.
type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) { return nil, errOffline }

// goOffline cuts this process off from the network. Every client in v2 (the site's API, blob
// transfers, release downloads) uses http.DefaultTransport, so this is the one place that holds it.
// It refuses a command that does nothing without the network.
func goOffline(cmd *cobra.Command) error {
	http.DefaultTransport = noNetwork{}
	gitx.NoHooks() // git runs no hook: a hook is a program of its own, which can reach the network
	for c := cmd; c != nil; c = c.Parent() {
		if c.Annotations[remoteAnnotation] != "" {
			return codedError{code: "offline", err: fmt.Errorf("`%s` needs the network: %w", cmd.CommandPath(), errOffline)}
		}
	}
	return nil
}

// localAnnotation marks a command that reads and writes only this computer's folders, so it skips
// the update check and the setup refresh before it runs.
const localAnnotation = "v2.local"

// local marks c as a command that uses no network.
func local(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[localAnnotation] = "true"
	return c
}

// remote marks c as a command that does nothing without the network.
func remote(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[remoteAnnotation] = "true"
	return c
}
