#!/usr/bin/env bash
set -euo pipefail

run_id=${1:-}
if [[ ! $run_id =~ ^[1-9][0-9]*$ || $# != 1 ]]; then
    echo "Usage: GRAIL_BASE_URL=<origin> bash packaging/publish-candidate.sh <GitHub run ID>" >&2
    exit 2
fi
: "${GRAIL_BASE_URL:?GRAIL_BASE_URL must point to the Cupbearer distribution origin}"
grail=${GRAIL_BIN:-grail}
repo=CoreMatch/SamuelClient

commit="$(gh run view "$run_id" --repo "$repo" \
    --json workflowName,event,headBranch,headSha,conclusion \
    --jq 'select(.workflowName == "Grail candidate packages" and
        .event == "workflow_dispatch" and .headBranch == "main" and .conclusion == "success") | .headSha')"
if [[ ! $commit =~ ^[0-9a-f]{40}$ ]]; then
    echo "Expected a successful Grail candidate packages run dispatched on $repo main." >&2
    exit 1
fi

artifact_dir="$(mktemp -d)"
trap 'find "$artifact_dir" -depth -delete' EXIT
gh run download "$run_id" --repo "$repo" --dir "$artifact_dir" \
    --name samuel-client-deb-amd64 \
    --name samuel-client-rpm-x86_64 \
    --name samuel-client-macos-universal-unnotarized-test

shopt -s nullglob
deb=("$artifact_dir"/samuel-client-deb-amd64/*.deb)
rpm=("$artifact_dir"/samuel-client-rpm-x86_64/*.rpm)
app=("$artifact_dir"/samuel-client-macos-universal-unnotarized-test/*-unnotarized-test.app.zip)
if [[ ${#deb[@]} != 1 || ${#rpm[@]} != 1 || ${#app[@]} != 1 ]]; then
    echo "Expected exactly one deb, RPM, and unnotarized macOS test archive." >&2
    exit 1
fi

# Each canonical URL is keyed by platform. Include the format to distinguish
# packages for the same OS and architecture and retain the file extension.
"$grail" --base-url "$GRAIL_BASE_URL" --project samuel-client --channel candidate \
    --version "test-${commit:0:12}-$run_id" --force \
    --builder "github-actions:$repo/actions/runs/$run_id" --commit "$commit" \
    --resource "${deb[0]##*/}:linux-amd64.deb:${deb[0]}" \
    --resource "${rpm[0]##*/}:linux-amd64.rpm:${rpm[0]}" \
    --resource "${app[0]##*/}:darwin-universal-test.app.zip:${app[0]}"
