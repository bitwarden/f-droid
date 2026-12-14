#!/bin/bash
#
# Run metascoop locally, for development purposes.
#
# Usage: ./run_metascoop_local.sh [--skip-fdroid]
#
# Default:        full run, including `fdroid update`. This needs
#                 fdroid/keystore.p12 and fdroid/config.yml; if both are
#                 missing, a THROWAWAY key and config are created (both are
#                 gitignored).
# --skip-fdroid:  run metascoop in debug mode, which skips `fdroid update`
#                 (no signing key needed; README and index files are not
#                 regenerated).
#
# Examples:
#   ./run_metascoop_local.sh                # full run, creates a throwaway key if needed
#   ./run_metascoop_local.sh --skip-fdroid  # metascoop only, no key needed
#   git status --short                      # review what the run changed
#   git checkout -- fdroid                  # discard all changes under fdroid/
#
# WARNING: with a throwaway key, `fdroid update` re-signs the tracked index
# files in fdroid/repo with the wrong key. Never commit those. Undo with:
#   git checkout -- fdroid/repo

set -euo pipefail
cd "$(dirname "$0")"

SKIP_FDROID=0
for arg in "$@"; do
    case "$arg" in
        --skip-fdroid) SKIP_FDROID=1 ;;
        -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d'; exit 0 ;;
        *) echo "Unknown argument: $arg (try --help)" >&2; exit 1 ;;
    esac
done

DEBUG_FLAG=""

if [ "$SKIP_FDROID" = "1" ]; then
    DEBUG_FLAG="-debug"
else
    KEYSTORE="fdroid/keystore.p12"
    CONFIG="fdroid/config.yml"
    ALIAS="bitwarden-Virtual-Machine" # keep in sync with base_fdroid_config.yml
    DNAME="CN=bitwarden-Virtual-Machine, OU=F-Droid"
    PASS="throwaway-local-pass"

    if [ ! -f "$KEYSTORE" ] && [ ! -f "$CONFIG" ]; then
        echo "::group::Creating throwaway keystore and config"
        keytool -genkeypair -keystore "$KEYSTORE" -storetype PKCS12 \
            -alias "$ALIAS" -keyalg RSA -keysize 4096 -validity 10000 \
            -dname "$DNAME" -storepass "$PASS" -keypass "$PASS"
        cp base_fdroid_config.yml "$CONFIG"
        chmod 0600 "$CONFIG"
        echo "keypass: '$PASS'" >>"$CONFIG"
        echo "keystorepass: '$PASS'" >>"$CONFIG"
        echo "::endgroup::"
    elif [ ! -f "$KEYSTORE" ] || [ ! -f "$CONFIG" ]; then
        echo "Only one of $KEYSTORE / $CONFIG exists; refusing to guess. Remove it or add the other." >&2
        exit 1
    fi

    echo "WARNING: index files will be signed with a local key. Do not commit fdroid/repo changes."
fi

# macOS Finder files make `fdroid update --create-metadata` invent a bogus
# ".DS_Store" app (metadata stub + README row).
find fdroid/repo -name .DS_Store -delete

echo "::group::Building metascoop executable"
(cd metascoop && go build -o metascoop)
echo "::endgroup::"

echo "::group::Running metascoop ${DEBUG_FLAG:-(full, with fdroid update)}"
set +e
# shellcheck disable=SC2086
./metascoop/metascoop -rp=repos.yaml -rd=fdroid/repo -pat="$(gh auth token)" -cm=/tmp/commit_msg.tmp $DEBUG_FLAG
EXIT_CODE=$?
set -e
echo "::endgroup::"

echo "Metascoop had an exit code of $EXIT_CODE"
