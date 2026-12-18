# v2 verification map

This folder is the maintained source for verifying what a v2 user can do. Read this index, then follow the feature file as the recipe. Commands are run from the repo root, with `V2_VERIFY_DIR` set as in [../SKILL.md](../SKILL.md).

## Baseline preconditions

- `scripts/verify.sh build` has built `$V2_VERIFY_DIR/bin/v2` from the code you are verifying.
- `scripts/verify.sh doctor` exits 0.
- Each journey uses a new project folder under `$V2_VERIFY_DIR/work/`, written `P` below (`P="$V2_VERIFY_DIR/work/<name>"`).
- Network journeys also need `V2_SERVER` (and, for readable links, `V2_SITE`) set to a non-production backend a maintainer gave you, running site code as new as the build (see [push-and-clone.md](./push-and-clone.md)).

## Driving conventions

- Run v2 only as `scripts/verify.sh run "$P" <args>`. Never run the binary bare.
- Edit project files with ordinary shell commands between v2 commands.
- Treat every command as literal. `save` needs `-m`, at least one `--prompt` and at least one `--change`.
- Media goes in `assets/imported/` (brought in) or `assets/generated/` (made); elsewhere, `save` still saves but warns.
- Take a `scripts/verify.sh snap "$P" <label>` at every state you will compare, and compare with `scripts/verify.sh same <a> <b>`.

## Proof and skip reporting

- CLI proof is the transcript entry: command, output and `exit <code>`.
- State proof is a `snap` file: tags, git log, git status, `.v2/` and file hashes.
- A claim like "restored" or "pushed" needs a second, read-only view of the result.
- Record the feature ID with each artifact you cite.
- If a journey can't run (no backend given, missing ffmpeg), report the command you tried and the unmet precondition. Don't report it as verified some other way.

## Feature entry contract

Each feature file starts with an H1 and one paragraph on what the user sees, then four H2s in this order: `Sub-features`, `How to get to it (user POV)`, `Driving it with scripts/verify.sh` (starting with `Preconditions:`), and `Gotchas`.

## Features

- [Start a project](./init.md): `v2 init` in a new or existing folder, run twice safely.
- [Save and list versions](./save-and-log.md): `v2 save`, its refusals, and `v2 log`.
- [Restore a version](./restore.md): `v2 restore vN` brings files back byte for byte as a new version, and reads across a release binary.
- [Push and clone](./push-and-clone.md): sign in, upload versions, and download them again. Needs a non-production backend.
- [Folders on v2.video](./folders.md): list the account's folders, file the pushed video in one by name, take it out, or push into one. Needs a non-production backend.
- [People and review](./people.md): add collaborators and clients, send versions for review, list and remove people, make the video public, unlisted or private, and read others' comments. Needs a backend with the feature.
- [Branches](./branches.md): `v2 branch`, `switch`, `sync`, `propose` and `merge` (review, then `--yes`), offline and with a collaborator on a backend, and a release binary on a video with branches.
- [Set up coding agents](./setup.md): `v2 setup`, plugin failures, and the setup a new version runs on its first command.

Not mapped yet: `v2 import`, `v2 diff` (the browser page), `v2 update`.
