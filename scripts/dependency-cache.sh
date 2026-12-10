# shellcheck shell=bash
# Archive helpers for deps.sh and the CI setup. Archives are read with 7-Zip,
# which deps.sh needs anyway: unzip is not on every Windows runner image.

# zip_members ARCHIVE PATTERN...: fail unless each pattern names a member.
# 7-Zip succeeds, extracting nothing, when a pattern matches nothing, which
# would let a changed archive ship without a file it should carry.
zip_members() {
  local archive=$1 pattern listing
  shift
  for pattern in "$@"; do
    listing=$(7z l -ba -slt "$archive" "$pattern") || return
    if [[ $listing != *"Path = "* ]]; then
      echo "$archive has no member $pattern" >&2
      return 1
    fi
  done
}

# zip_flat ARCHIVE DIR PATTERN...: extract the matching members into DIR
# without their folders, replacing files already there.
zip_flat() {
  local archive=$1 dir=$2
  shift 2
  zip_members "$archive" "$@" || return
  7z e -y -bso0 -bsp0 "-o$dir" "$archive" "$@"
}

# zip_print ARCHIVE PATTERN...: write the matching members to standard
# output, one after another in archive order.
zip_print() {
  local archive=$1
  shift
  zip_members "$archive" "$@" || return
  7z e -so -bsp0 "$archive" "$@"
}

# zip_tree ARCHIVE DIR: extract the whole archive into DIR, folders and all.
zip_tree() {
  7z x -y -bso0 -bsp0 "-o$2" "$1"
}

# Extract a pinned archive again when its hash changes, including on a warm
# checkout. Stage it first so a damaged archive cannot remove a working copy.
unpack_dependency_zip() {
  local archive=$1 destination=$2 archive_root=$3 fingerprint=$4 staging
  if [ "$(cat "$destination/.lumen-archive" 2>/dev/null)" = "$fingerprint" ]; then return; fi
  staging=$(mktemp -d "$destination.unpack.XXXXXX") || return
  if ! zip_tree "$archive" "$staging" || [ ! -d "$staging/$archive_root" ]; then
    rm -rf "$staging"
    return 1
  fi
  rm -rf "$destination" || { rm -rf "$staging"; return 1; }
  mv "$staging/$archive_root" "$destination" || { rm -rf "$staging"; return 1; }
  rm -rf "$staging"
  printf '%s\n' "$fingerprint" >"$destination/.lumen-archive"
}
