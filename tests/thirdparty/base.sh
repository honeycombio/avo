#!/bin/bash
#
# Check out the version of avo to compare the generated code with, in the given
# directory. For a pull request it is the commit it would be merged into, to show
# what the pull request changes. Otherwise it is the latest release, to show what
# the next one would change.

set -euo pipefail

dir=$1

if [[ "${GITHUB_EVENT_NAME:-}" == pull_request ]]; then
    # The checked out commit is the merge of the pull request into its base.
    base=$(git rev-parse --verify 'HEAD^1')
else
    tags=$(git ls-remote --tags --refs --sort=-version:refname origin 'v*')
    base=$(grep -oE 'v[0-9]+\.[0-9]+\.[0-9]+$' <<<"$tags" | sed -n 1p)
    git fetch --depth=1 origin "refs/tags/$base:refs/tags/$base"
fi

git worktree add --detach "$dir" "$base"
