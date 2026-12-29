#!/usr/bin/env bash
# Install the latest release the way people do and see that it is this commit. trib runs this
# after a release, see the stage "published" in trib.yaml.
set -euo pipefail

releases=https://github.com/getstackit/stackit/releases
tag=$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' "$releases/latest")")
commit=$(git ls-remote https://github.com/getstackit/stackit.git "refs/tags/$tag" "refs/tags/$tag^{}" | tail -1 | cut -f1)
if [ "$commit" != "$(git rev-parse HEAD)" ]; then
  echo "the latest release $tag is of $commit, not of $(git rev-parse HEAD)" >&2
  exit 1
fi

arch=$(uname -m)
if [ "$arch" = aarch64 ]; then
  arch=arm64
fi
archive=stackit_$(uname -s)_$arch.tar.gz
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
curl -fsSL --retry 3 -o "$dir/$archive" "$releases/download/$tag/$archive"
curl -fsSL --retry 3 "$releases/download/$tag/checksums.txt" | grep " $archive\$" >"$dir/checksums"
if command -v sha256sum >/dev/null; then
  (cd "$dir" && sha256sum -c checksums)
else
  (cd "$dir" && shasum -a 256 -c checksums)
fi
tar -xzf "$dir/$archive" -C "$dir" stackit
said=$("$dir/stackit" --version)
echo "$said"
if [ "$said" != "stackit version ${tag#v}" ]; then
  echo "expected ${tag#v}" >&2
  exit 1
fi
