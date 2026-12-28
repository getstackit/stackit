#!/usr/bin/env bash
# Release the current HEAD as <new-tag>, by promoting it with trib. trib makes the tag, which starts
# .github/workflows/release.yml, and waits for the release.
# Usage: promote-release.sh <new-tag> <last-tag>
set -euo pipefail

tag="${1:?missing new tag}"
last="${2:?missing last tag}"

trib promote -from "$(git rev-parse "$last^{commit}")" -with "version=$tag" published "$(git rev-parse HEAD)"
