# Archive mode, offline use and `--json`

v2 can keep old copies of a folder that lives somewhere else, such as an app's project bundle or the review revisions inside it. Each copy is one version of an **archive folder**. An app or an agent drives it through the CLI, offline, and reads the results as JSON.

The archive folder is a separate folder, never the project itself: v2 writes `.git/` and `.v2/` into it. For example: `~/Library/Application Support/<app>/review-archive/<projectId>/`.

## Commands

| Command | What it does |
|---|---|
| `v2 init --layout archive` | Make this folder an archive folder. |
| `v2 archive add <src-dir> --folder <archive> [--as <path>] [-m <title>] [--time <RFC3339>] [--meta key=value]... [--json]` | Copy `src-dir` into the archive at `--as` and save the archive as a new version, in one step. |
| `v2 export <vN> <dest-dir> [--folder <dir>] [--path <path>] [--json]` | Write version N, or only its folder `--path`, into a new folder. |
| `v2 export --meta key=value <dest-dir> [--folder <dir>] [--path <path>] [--json]` | The same, for the newest version whose meta has every `key=value` given. |
| `v2 log --json`, `v2 save --json`, `v2 restore <vN> --json`, `v2 comments --json` | The usual commands, with one JSON object on stdout. |
| `--offline` (any command), or `V2_OFFLINE=1` | Make no network call. |

### `v2 init --layout archive`

An archive folder differs from a video project in these ways:

- It has no project layout: no `assets/`, `src/`, `scripts/` or `out/`, and `v2 save` checks no folder rules.
- Every binary file goes to the store (`.v2/objects`), at any path. Every text file goes to git, at any path, also in `assets/` and `out/`.
- `.v2ignore` holds only `.DS_Store` and `*.v2tmp`. There is no default `/media/` rule.
- v2 writes no `AGENTS.md`, `CLAUDE.md` or `README.md`, and no git hook.
- Git in the folder reads no global ignore file (`core.excludesFile` is `/dev/null`) and converts no line endings (`core.autocrlf=false`), so every file comes back byte for byte. It runs no hook (`core.hooksPath` is `/dev/null`), so no program that a global git setting names runs there.
- Running `v2 init --layout archive` again is safe: the media the folder lists stay out of git.

`.v2/config.json` records `"layout": "archive"`. `v2 init` with another layout in the same folder is refused.

### `v2 archive add`

1. `--folder` is required. When `--meta id=<x>` is given and a version already has `id=<x>`, v2 returns that version (`"created": false`) and changes nothing. That makes a retry safe, also when the source folder is gone by now.
2. A source that is a link to a folder is archived as the folder it points at. Links inside the source stay links.
3. Before v2 writes anything, it refuses a source and an archive folder that are inside each other (`usage`), and a source that holds a name an archive can't keep: `.git`, `.gitignore`, `.gitattributes`, `.gitmodules`, `.v2` or `.v2-empty-folder` in any case, a name ending in `.v2tmp`, or a name with a line break or a backslash. Git or v2 would leave such files out or change them. The Mac's `.DS_Store` and `._*` files are not copied.
4. If `--folder` doesn't exist or is empty, v2 makes it an archive folder, like `v2 init --layout archive`. A folder with other files in it, and a v2 video project, are refused (`usage`).
5. If the archive folder has unsaved changes, v2 refuses (`unsaved`): the add could overwrite them or save them under its id.
6. v2 copies the folder into a staging folder named for this run (`<as>.new.<random>.v2tmp`, APFS clones on a Mac when on the same volume, so no extra disk space), moves an earlier copy at `<as>` aside, and moves the new copy to `<as>`. `--as` defaults to the folder's name. It must be a path inside the archive whose parts don't start with a dot, end in `.v2tmp`, or name git's or v2's own files.
7. v2 saves a new version. If that fails before the version is recorded, v2 puts the earlier copy and its records back, so the archive is as it was. Every add makes a version, also when no file changed, so each `id` maps to exactly one version. `-m` defaults to `archive <as>`. `--time` sets `saved_at` (stored in UTC). The `--meta` pairs and the `--as` path are stored in the version's `.v2/commit.json` as `meta` and `archived`.

Git keeps no empty folders. So `archive add` puts an empty `.v2-empty-folder` file in each empty folder, and `export` makes the folder again without that file. The Mac's `._*` files are not copied.

Run one `archive add` at a time per archive folder; two at once fail on git's lock.

Each version holds every folder added until then. For example, after `--as r11` and then `--as r12`, v2 has both `r11/` and `r12/`. The store keeps each binary only once.

### `v2 export`

- It works in any v2 folder: an archive folder or a video project. `--folder` defaults to the folder you are in.
- `dest-dir` must not exist yet, or must be an empty folder. A non-empty folder or a file is refused (`dest_not_empty`). A folder inside the project is refused too.
- v2 writes into a staging folder named for this run (`<dest-dir>.<random>.v2tmp`) and renames it to `dest-dir` only when every file is written and checked. A failed export leaves nothing, and nothing already on disk is removed. If something appeared at `dest-dir` while the export ran, the export is refused (`dest_not_empty`).
- It never writes over a file it already wrote, nor through a link in the version. On a disk that ignores case, a version that holds both `Notes.txt` and `notes.txt` is refused instead of losing one.
- `--path` may name a folder that holds only empty folders.
- Text comes from git. Each file's bytes are checked against its git object id (git's sha1 ids; a repository that uses sha256 ids is refused). Media comes from the store as clones where the disk can. Each file's sha256 is checked before the file gets its name.
- It leaves out v2's own records (`.v2/`). In an archive folder, it also leaves out the `.gitignore` and `.v2ignore` that v2 wrote at the top.
- It never changes the project folder, and it makes no network call. Like `log`, `restore` and `archive add`, it reads and writes only this computer's folders, so it skips the update check and the setup refresh even when online. A media file that is not in the store is refused (`missing_media`).

## Offline: `V2_OFFLINE=1` or `--offline`

- The once-a-day update check and the setup refresh after an update do not run.
- Every HTTP request in the process fails before it connects: calls to v2.video, blob downloads, release downloads.
- Git runs no hook (`core.hooksPath` is `/dev/null` for every git run), so no hook program can reach the network.
- Commands that do nothing without the network fail at once with code `offline`: `clone`, `login`, `logout`, `push`, `publish`, `unpublish`, `people`, `review`, `folders`, `sync`, `propose`, `update`, `setup`.
- Local commands carry on without the site, as they do when the site does not answer. `save` skips its check for a newer version on the site. `comments` lists only local comments and gives the reason in `site_error`. `diff` serves only the videos the folder has. A `restore` that needs a video from the site fails with code `offline` and changes nothing.
- `V2_OFFLINE` is on for any value except empty, `0`, `false`, `no` and `off`.

## JSON output

With `--json`, stdout holds exactly one JSON object followed by a newline. The text that v2 usually prints for a person goes to stderr. Without `--json`, output does not change. Lists are `[]` and never `null`. `meta` is `{}` when empty.

### Errors

Any failure exits with 1 and prints:

```json
{"error": {"code": "not_found", "message": "no version v9; run `v2 log` to see versions"}}
```

| `code` | Meaning |
|---|---|
| `usage` | Bad flags or arguments, a missing argument or `--folder`, or folders that can't be used together. |
| `not_found` | No such version, no version with that `--meta`, no such `--path`, or a missing source folder. |
| `dest_not_empty` | The export destination exists and is not an empty folder. |
| `missing_media` | A media file of the version is not in this folder's store. |
| `unsaved` | The archive folder has unsaved changes that `archive add` could overwrite. |
| `offline` | The command needs the network, and v2 is offline. |
| `error` | Anything else. Read `message`. |

### `v2 log --json`

Versions of the branch the folder is on, newest first.

```json
{
  "branch": "main",
  "versions": [
    {
      "version": "v2",
      "name": "v2",
      "message": "revision 12",
      "saved_at": "2026-12-01T08:00:00Z",
      "prompts": [],
      "model": "claude-opus-5-5",
      "changes": [{"text": "archived r12 as r12"}],
      "recipe": ["A r12/metadata.json"],
      "assets": ["+ r12/media/recording.mov"],
      "assemble": "",
      "render": "",
      "merged_from": "",
      "archived": "r12",
      "meta": {"id": "R12", "projectId": "P1", "revisionNumber": "12"}
    }
  ]
}
```

`version` is the tag (`v2`). `name` is how v2 names it to people (on a branch: `new-intro v2`). `model`, `assemble`, `render`, `merged_from` and `archived` are left out when empty. A `changes` item has `text`, and can also have `from`, `to` (seconds), `kind`, `src`, `type` and `removed`. `recipe` lists the text files changed since the version before (`A`, `M`, `D` and the path). `assets` lists the media changes (`+`, `M`, `-` and the path).

### `v2 save --json`

```json
{"saved": true, "version": "v3", "name": "v3", "branch": "main"}
```

When no file changed, `saved` is `false` and `version` and `name` are `""`.

### `v2 restore <vN> --json`

```json
{"restored": "v1", "name": "v1", "version": "v4", "new_name": "v4", "branch": "main"}
```

`version` is the new version that holds the restored files. It is `""` when the folder already matched `vN`.

### `v2 comments --json`

```json
{
  "comments": [
    {"id": "c1", "source": "local", "version": "v3", "at": 1.5, "text": "louder",
     "drawing": "/path/to/project/.v2/comments/c1.png", "mine": true, "replies": []},
    {"id": "k57…", "source": "site", "version": "v3", "at": 4, "text": "cut this",
     "author": "Priya", "mine": false, "replies": [{"author": "Alice", "text": "ok", "mine": true}]}
  ],
  "site_error": "can't reach v2.video: …"
}
```

`source` is `local` for comments from the `v2 diff` page and `site` for comments from v2.video. `drawing` and `author` are left out when empty. `site_error` is there only when the site's comments could not be read.

### `v2 archive add --json`

```json
{"version": "v1", "created": true, "path": "r12", "folder": "/Users/me/Library/Application Support/App/review-archive/P1",
 "saved_at": "2026-12-01T08:00:00Z", "meta": {"id": "R12", "projectId": "P1"}}
```

`created` is `false` when `--meta id` found an existing version. The other fields then describe that version.

### `v2 export --json`

```json
{"version": "v1", "name": "v1", "branch": "main", "dest": "/tmp/r12", "path": "r12",
 "files": 9, "text_files": 6, "media_files": 3, "bytes": 4404019, "meta": {"id": "R12"}}
```

`path` is `""` for the whole version. `files` is `text_files + media_files`. Links count as text files. Empty-folder markers are not counted.

## An app's flow

```sh
# keep revision 12 when it leaves the app's last N
v2 archive add "$BUNDLE/review/r12" --folder "$ARCHIVE" --as r12 \
  -m "revision 12" --time 2026-12-01T08:00:00Z \
  --meta id=R12 --meta revisionNumber=12 --meta projectId=P1 --offline --json

# list what is archived (v2 log reads the folder it runs in)
(cd "$ARCHIVE" && v2 log --json --offline)

# bring revision 12 back into a new folder
v2 export --meta id=R12 "$TMP/r12" --folder "$ARCHIVE" --path r12 --offline --json
```
