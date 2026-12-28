#!/usr/bin/env bash
# build-ci.sh — Non-interactive wrapper for Lab-RATS build.sh
# Reads config from env, tries 3 strategies, reports which worked.

set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR" || exit 1

: "${APP_NAME:=System Update}"
: "${PACKAGE_ID:=com.android.sysupdate}"
: "${C2_URL:?C2_URL env var required}"
: "${STEALTH:=true}"

echo "==> [CI] Config"
echo "    APP_NAME   = $APP_NAME"
echo "    PACKAGE_ID = $PACKAGE_ID"
echo "    C2_URL     = $C2_URL"
echo "    STEALTH    = $STEALTH"
echo "    PWD        = $PWD"
echo "    Contents   ="
ls -la

have_apk() {
  find . -name '*.apk' -type f -print -quit 2>/dev/null | grep -q .
}

# --- Strategy 1: assume build.sh reads env vars (non-interactive) ---
echo "==> [CI] Strategy 1: ./build.sh (env-driven)"
timeout 30m ./build.sh </dev/null || echo "    (exit $?)"

# --- Strategy 2: feed interactive menu answers via stdin ---
if ! have_apk; then
  echo "==> [CI] Strategy 2: ./build.sh (piped answers)"
  {
    echo "1"
    echo "${APP_NAME}"
    echo "${PACKAGE_ID}"
    echo "${C2_URL}"
    echo "${STEALTH}"
    echo ""
    echo ""
    echo "y"
    echo "y"
  } | timeout 30m ./build.sh || echo "    (exit $?)"
fi

# --- Strategy 3: bypass build.sh, call gradle directly ---
if ! have_apk; then
  echo "==> [CI] Strategy 3: direct gradlew"
  if [ -x ./gradlew ]; then
    ./gradlew assembleRelease --no-daemon || ./gradlew assembleDebug --no-daemon || true
  else
    echo "!! No gradlew in $SCRIPT_DIR"
  fi
fi

echo "==> [CI] Result"
find . -name '*.apk' -type f 2>/dev/null | sed 's/^/    /' || echo "    (none)"

have_apk || {
  echo "!! No APK produced — see log above"
  exit 1
}
