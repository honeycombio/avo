#!/bin/bash
#
# List the changes to the generated code of all test cases. Reads the "needs"
# context of the GitHub Actions job as JSON, and writes Markdown.

set -euo pipefail

jq -r '
    # Skipped projects have nothing to compare.
    map_values(select(.result != "skipped") | .outputs.changes // "")
    | to_entries
    | (map(select(.value == "none")) | length) as $same
    | map(select(.value == "")) as $missing
    | map(select(.value != "none" and .value != "")) as $changed
    | "## Changes to generated code",
      "",
      (if $changed == [] then "None." else
          "| Test | Lines |",
          "| --- | --- |",
          ($changed[] | "| \(.key) | \(.value) |")
      end),
      "",
      "Unchanged: \($same).",
      (if $missing == [] then empty else
          "",
          "Not compared, see the log of the job: \($missing | map(.key) | join(", "))."
      end)
'
