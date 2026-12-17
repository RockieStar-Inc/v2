# Set up coding agents

`v2 setup` gives each coding agent on the machine (Claude Code, Codex, Antigravity, Cursor, OpenCode) the v2 plugin, or the v2 skill file when the plugin can't go in, and prints one line per agent. The install script and `v2 update` run it quietly, as `v2 setup --refresh`. A new version also runs it once on its first command, because `v2 update` in v0.12.1 and older puts the new binary in place without running it.

## Sub-features

- `setup`: installs or updates the plugin for each agent whose folder exists (`~/.claude`, `~/.codex`, `~/.gemini/config` or `~/.gemini/antigravity`), else writes `skills/v2/SKILL.md`.
- A plugin that won't install: one line naming the agent command to run for the reason, then the skill goes in.
- First command of a new version: runs `setup --refresh` once, output on stderr; a run cut short runs again next time. The version that last finished setup is in `<config dir>/v2/setup-version` (`~/Library/Application Support` on macOS, `~/.config` on Linux).

## How to get to it (user POV)

Run the install script, run `v2 update`, or run `v2 setup`. After an update from v0.12.1 or older, run any v2 command.

## Driving it with scripts/verify.sh

Preconditions: the agent folders exist under `$V2_VERIFY_DIR/home`. The agents' own CLIs (`claude`, `codex`, `agy`) on `PATH` install into that home over the network; without them, setup writes skill files.

```sh
mkdir -p "$V2_VERIFY_DIR/home/.claude" "$V2_VERIFY_DIR/home/.codex" "$V2_VERIFY_DIR/home/.gemini/antigravity"
P="$V2_VERIFY_DIR/work/setup"
scripts/verify.sh run "$P" setup
ls "$V2_VERIFY_DIR/home/.claude/plugins/installed_plugins.json" "$V2_VERIFY_DIR/home/.codex/config.toml"; echo "rc=$?"
```

First run of a new version: a local build is `dev`, which skips it, so build one with a version.

```sh
go build -ldflags "-X main.version=v0.12.99" -o "$V2_VERIFY_DIR/bin/v2" ./cmd/v2
scripts/verify.sh run "$P" guide    # first command: one line per agent
scripts/verify.sh run "$P" guide    # second: none
```

`update` needs a backend (see SKILL.md), and an old release only updates from production, so for an update from v0.12.1 or older copy the build over `bin/v2`, which is all that update does, and run any command. A failing agent CLI: put a script first on `PATH` that prints a line to stderr and exits 1, named `claude`.

## Gotchas

- `scripts/verify.sh build` makes a `dev` binary: no first-run setup.
- `--refresh` prints only what changed; an agent already up to date prints nothing.
