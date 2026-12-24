#!/usr/bin/env bash
# Puts the Android app in a release's notes, given on standard input, before the changes. Run
# again, it replaces what it wrote.
#
#   release-notes.sh <apk's name> <certificate's SHA-256> <address of the guide>
set -euo pipefail

SECTION="## Android app

- \`$1\`, for 64-bit phones with Android 10 or newer. [How to install it, check it and connect it]($3).
- SHA-256 of the certificate it is signed with: \`$2\`
" awk '
  /^## / { ours = ($0 == "## Android app") }
  ours { next }
  $0 == "## Changes" && !done { print ENVIRON["SECTION"]; done = 1 }
  { print }
  END { if (!done) { print ""; print ENVIRON["SECTION"] } }
'
