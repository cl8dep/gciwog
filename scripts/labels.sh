#!/bin/sh
# Creates or updates the labels in .github/labels.yml. Needs gh, signed in with access to the repository.
set -eu
repo=${1:-cl8dep/gciwog}
sed -n 's/^- {name: \(.*\), color: \([0-9a-f]*\), description: "\(.*\)"}$/\1|\2|\3/p' "$(dirname "$0")/../.github/labels.yml" |
while IFS='|' read -r name color desc; do
  gh label create "$name" --repo "$repo" --color "$color" --description "$desc" --force
done
