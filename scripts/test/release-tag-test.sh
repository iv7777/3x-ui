#!/usr/bin/env bash
# Runs .github/scripts/create-release-tag.sh against a throwaway origin.
set -euo pipefail

script="$(cd "$(dirname "$0")/../.." && pwd)/.github/scripts/create-release-tag.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com

fail() {
    echo "FAIL ${case_name}: $*" >&2
    exit 1
}

# start <name>: a clone whose history is a released v1.0.0.
start() {
    case_name="$1"
    rm -rf "${work:?}/origin" "${work}/clone"
    git init -q --bare "${work}/origin"
    git init -q -b my-branch "${work}/clone"
    cd "${work}/clone"
    git remote add origin "${work}/origin"
    mkdir -p internal/config
    bump 1.0.0 "chore(release): v1.0.0"
    git tag -a v1.0.0 -m v1.0.0
    git push -q origin my-branch v1.0.0
}

bump() {
    printf '%s' "$1" > internal/config/version
    git add internal/config/version
    git commit -q -m "$2"
}

# expect <printed tag or empty> <tags on origin>
expect() {
    local printed
    printed="$(bash "${script}" 2> "${work}/err")" || fail "exited with an error: $(cat "${work}/err")"
    [[ "${printed}" == "$1" ]] || fail "printed '${printed}', want '$1'"
    [[ "$(git ls-remote --tags --refs origin | sed 's#.*/##' | xargs)" == "$2" ]] || fail "origin has other tags than '$2'"
}

expect_refusal() {
    local before
    before="$(git ls-remote --tags origin)"
    if bash "${script}" > /dev/null 2> "${work}/err"; then fail "was accepted"; fi
    grep -q "$1" "${work}/err" || fail "refused with: $(cat "${work}/err")"
    [[ "$(git ls-remote --tags origin)" == "${before}" ]] || fail "changed the tags"
}

start "release commit"
bump 1.1.0 "chore(release): v1.1.0"
expect v1.1.0 "v1.0.0 v1.1.0"
[[ "$(git ls-remote origin 'refs/tags/v1.1.0^{}' | cut -f1)" == "$(git rev-parse HEAD)" ]] || fail "the tag is not on HEAD"
# A second attempt after a failed dispatch has to get as far as the dispatch again.
expect v1.1.0 "v1.0.0 v1.1.0"
git commit -q --allow-empty -m "fix: later"
expect_refusal "already on another commit"

start "fix pushed together with the release commit"
bump 1.1.0 "chore(release): v1.1.0"
git commit -q --allow-empty -m "fix: last minute"
expect v1.1.0 "v1.0.0 v1.1.0"
[[ "$(git ls-remote origin 'refs/tags/v1.1.0^{}' | cut -f1)" == "$(git rev-parse HEAD)" ]] || fail "the tag leaves the fix out"

start "version commit of upstream"
bump 1.2.0 "v1.2.0"
expect "" "v1.0.0"

start "merge of an upstream version"
git checkout -q -b upstream
bump 1.2.0 "v1.2.0"
git checkout -q my-branch
git commit -q --allow-empty -m "fix: ours"
git merge -q --no-ff -m "Merge upstream main (v1.2.0)" upstream
expect "" "v1.0.0"

start "commit that names another version"
bump 1.1.0 "chore(release): v1.1.1"
expect_refusal "names v1.1.1"

start "version that is no release number"
bump 1.1 "chore(release): v1.1"
expect_refusal "not X.Y.Z"

echo "release tag tests passed"
