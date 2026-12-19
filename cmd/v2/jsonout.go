package main

// --json: one JSON object on stdout for apps and agents. While a command runs with --json, everything
// v2 would print for a person goes to stderr, so stdout holds only that object. A failure is
// {"error":{"code","message"}} on stdout and exit 1. docs/archive.md lists every schema.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var (
	// jsonOut is the --json flag of the command that runs.
	jsonOut bool
	// stdout is the real standard output; os.Stdout points at stderr while --json is on.
	stdout = os.Stdout
)

// withJSON adds --json to c.
func withJSON(c *cobra.Command) *cobra.Command {
	c.Flags().BoolVar(&jsonOut, "json", false, "print one JSON object on stdout (schema: docs/archive.md); errors as {\"error\":{\"code\",\"message\"}}")
	return c
}

// startJSON sends everything printed for a person to stderr, so stdout holds only the JSON object.
func startJSON() {
	if jsonOut {
		os.Stdout = os.Stderr
	}
}

// wantsJSON says whether the run asked for --json, also when its flags didn't parse: --json or
// --json=<true>, before any "--".
func wantsJSON() bool {
	if jsonOut {
		return true
	}
	for _, a := range os.Args[1:] {
		if a == "--" {
			return false
		}
		if a == "--json" {
			return true
		}
		if v, ok := strings.CutPrefix(a, "--json="); ok {
			on, err := strconv.ParseBool(v)
			return err == nil && on
		}
	}
	return false
}

// emit prints v as the command's JSON result when --json is on, and reports whether it did.
func emit(v any) (bool, error) {
	if !jsonOut {
		return false, nil
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	return true, enc.Encode(v)
}

// codedError is an error with a code for --json: offline, not_found, dest_not_empty, usage.
type codedError struct {
	code string
	err  error
}

func (e codedError) Error() string { return e.err.Error() }
func (e codedError) Unwrap() error { return e.err }

// errorCode is err's code in {"error":{"code"}}: "error" when nothing more is known.
func errorCode(err error) string {
	var coded codedError
	switch {
	case errors.As(err, &coded):
		return coded.code
	case errors.Is(err, errOffline):
		return "offline"
	}
	return "error"
}

// emitError prints err as {"error":{"code","message"}} on stdout.
func emitError(err error) {
	type body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if encErr := enc.Encode(map[string]body{"error": {Code: errorCode(err), Message: err.Error()}}); encErr != nil {
		fmt.Fprintln(os.Stderr, "v2: can't print the error as JSON:", encErr)
	}
}
