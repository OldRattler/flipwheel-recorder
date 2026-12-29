#!/usr/bin/env bash
# Saves ./data as a single commit, so the repository doesn't grow with every run.
set -euo pipefail
cd data
if [ -z "$(git status --porcelain)" ]; then
  echo "Nothing new to save."
  exit 0
fi
git config user.name "FlipWheel recorder"
git config user.email "actions@users.noreply.github.com"
# the first save of a day keeps yesterday's last one as the backup
if git rev-parse -q --verify HEAD >/dev/null && [ "$(TZ=UTC git log -1 --date=format-local:%F --format=%cd)" != "$(date -u +%F)" ]; then
  git push -q --force origin HEAD:refs/heads/backup
fi
git checkout -q --orphan fresh
git add -A
git commit -q -m "Auction history, $(date -u '+%F %H:%M') UTC"
git push -q --force origin fresh:refs/heads/data
echo "Saved."
