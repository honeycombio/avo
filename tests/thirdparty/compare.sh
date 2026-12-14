#!/bin/bash
#
# Show how the code generated with the avo version under test, which is in the
# git index, differs from the code generated with the base version, which is in
# the working tree. In GitHub Actions, the difference is added to the summary of
# the job, and the "changes" output is set to the number of changed lines.

set -euo pipefail

title=$1

# Limit for the job summary. GitHub drops a summary that is over 1 MiB.
limit=200000

# Reversed, to show the change from the base version to the one under test.
compare() {
    git --no-pager diff -R --no-color --no-ext-diff --src-prefix=b/ --dst-prefix=a/ "$@" -- '*.s' '*.go'
}

changes=$(compare --numstat | awk '{ add += $1; del += $2 } END { if (NR) printf "+%d -%d", add, del; else print "none" }')

echo "Changes to generated code: $changes"
compare

if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
    echo "changes=$changes" >>"$GITHUB_OUTPUT"
fi

if [[ -n "${GITHUB_STEP_SUMMARY:-}" && "$changes" != none ]]; then
    patch=$(mktemp)
    trap 'rm -f "$patch"' EXIT
    compare >"$patch"
    {
        echo "### $title: $changes"
        echo
        echo '<details><summary>Changes to generated code</summary>'
        echo
        echo '````diff'
        # Whole lines only, also when truncated.
        awk -v limit="$limit" '
            { size += length($0) + 1 }
            size > limit { print "... truncated: see the log of the job for the rest"; exit }
            { print }
        ' "$patch"
        echo '````'
        echo
        echo '</details>'
        echo
    } >>"$GITHUB_STEP_SUMMARY"
fi
