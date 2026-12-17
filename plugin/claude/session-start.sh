#!/bin/sh
set -eu

if [ "$(uname -s)" = "Darwin" ]; then
  login_file="${HOME:-}/Library/Application Support/v2/login.json"
else
  login_file="${XDG_CONFIG_HOME:-${HOME:-}/.config}/v2/login.json"
fi

ctx="If this session makes or edits a video, load the v2 skill first and follow it. Otherwise ignore this and do not mention v2."

project=${PWD:-/}
while [ "$project" != / ] && [ ! -d "$project/.v2" ]; do project=$(dirname "$project"); done
if [ ! -d "$project/.v2" ]; then
  videos=$(find . -maxdepth 2 \( -name node_modules -o -name .git \) -prune -o -type f \( -iname '*.mp4' -o -iname '*.mov' -o -iname '*.m4v' -o -iname '*.webm' \) -print 2>/dev/null | while IFS= read -r f; do [ -d "${f%/*}/.v2" ] || printf '%s\n' "${f#./}"; done | head -3 | tr '\n' ' ')
  if [ -n "$videos" ]; then
    ctx="$ctx v2 has not saved these videos here: ${videos% }. If this session changes or re-renders one of them, save it with v2 first, in the folder the v2 skill picks, so the original becomes v1."
  fi
fi
ctx=$(printf '%s' "$ctx" | tr '\001-\037' ' ' | sed 's/\\/\\\\/g; s/"/\\"/g')

if [ -f "$login_file" ]; then
  printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$ctx"
else
  printf '{"systemMessage":"v2: not signed in. Run /v2:login.","hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$ctx"
fi
