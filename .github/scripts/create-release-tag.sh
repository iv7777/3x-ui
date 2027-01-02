#!/usr/bin/env bash
# Tags HEAD with the version in internal/config/version and prints the tag, if a
# "chore(release): vX.Y.Z" commit set it. Prints nothing for a version from upstream.
set -euo pipefail

version="$(tr -d '[:space:]' < internal/config/version)"
tag="v${version}"
subject="$(git log -1 --format=%s -- internal/config/version)"

if [[ "${subject}" != "chore(release): "* ]]; then
    echo "::notice::${tag} was set by '${subject}', which is no release commit; nothing to tag" >&2
    exit 0
fi
if [[ "${subject}" != "chore(release): ${tag}" ]]; then
    echo "::error::the release commit names ${subject#chore(release): }, but internal/config/version is ${version}" >&2
    exit 1
fi
if [[ ! "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "::error::${version} is not X.Y.Z, which the release workflows expect" >&2
    exit 1
fi

head="$(git rev-parse HEAD)"
# ^{} is the commit behind an annotated tag; a lightweight tag has only the plain ref.
tagged="$(git ls-remote origin "refs/tags/${tag}" "refs/tags/${tag}^{}" | tail -n 1 | cut -f 1)"
if [[ -n "${tagged}" && "${tagged}" != "${head}" ]]; then
    echo "::error::${tag} is already on another commit (${tagged}); release a new version instead" >&2
    exit 1
fi
if [[ -z "${tagged}" ]]; then
    git tag -a "${tag}" -m "${tag}" "${head}" >&2
    git push origin "refs/tags/${tag}" >&2
fi
echo "${tag}"
