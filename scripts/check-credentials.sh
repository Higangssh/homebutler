#!/usr/bin/env bash
# Checks that the release's long-lived credentials still work, before anything
# is published.
#
# v0.41.3 built its binaries, pushed its image and updated the tap, and then
# npm answered the publish with a 404: NPM_TOKEN, set 93 days earlier, was
# refused (whoami returns 401), whether expired or revoked. The release
# stopped with half its channels out, the same state v0.41.0 was left in, and
# a tag cannot be published twice. A dead token is cheap to find at the start
# and expensive to find at the end.
#
# npm now publishes through trusted publishing (#318), with no stored token,
# so the one credential left to check is HOMEBREW_TAP_TOKEN.
#
# The release runs this first. .github/workflows/credentials.yml runs it on
# demand, so a replaced secret can be checked without cutting a tag.
#
# A credential that is not set is skipped, as the release itself skips that
# channel. A credential that is set and does not work fails.
set -euo pipefail

failed=0

if [ -z "${TAP_TOKEN:-}" ]; then
  echo "homebrew: HOMEBREW_TAP_TOKEN not set, the release will skip the tap"
else
  tap="${TAP_REPO:-Higangssh/homebrew-homebutler}"
  push="$(curl -fsS -H "Authorization: Bearer ${TAP_TOKEN}" -H "Accept: application/vnd.github+json" \
    "https://api.github.com/repos/${tap}" 2>/dev/null | jq -r '.permissions.push // false' || echo "unreachable")"
  if [ "$push" = "true" ]; then
    echo "homebrew: token can push to ${tap}"
  else
    echo "::error::homebrew: HOMEBREW_TAP_TOKEN cannot push to ${tap} (push=${push}). Replace the secret and run the Credentials workflow."
    failed=1
  fi
fi

exit "$failed"
