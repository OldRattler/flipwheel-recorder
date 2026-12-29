#!/usr/bin/env bash
# Puts the data branch in ./data. Only a repository that really has no data branch starts empty;
# any other problem stops the run, so history is never overwritten by mistake.
set -euo pipefail
git init -q -b data data
cd data
git remote add origin "$REMOTE"
code=0
git ls-remote --exit-code origin refs/heads/data >/dev/null || code=$?
if [ "$code" = 0 ]; then
  git fetch -q --depth 1 origin data
  git reset -q --hard FETCH_HEAD
elif [ "$code" != 2 ]; then
  echo "Couldn't reach the saved history." >&2
  exit 1
fi
