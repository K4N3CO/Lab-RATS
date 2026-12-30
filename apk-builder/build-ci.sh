#!/usr/bin/env bash
# build-ci.sh — Non-interactive wrapper for Lab-RATS build.sh
# Reads config from env, tries strategies, reports results.
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"
cd "$SCRIPT_DIR" || exit 1

: "${APP_NAME:=Sympatico Utility}"
: "${PACKAGE_ID:=com.android.sympatico.utility}"
: "${C2_URL:?C2_URL env var required}"
: "${STEALTH:=true}"

echo "==> [CI] Config"
echo "    APP_NAME   = $APP_NAME"
echo "    PACKAGE_ID = $PACKAGE_ID"
echo "    C2_URL     = $C2_URL"
echo "    STEALTH    = $STEALTH"
echo "    PWD        = $PWD"

have_apk() {
  find "$PROJECT_DIR" -name '*.apk' -type f -print -quit 2>/dev/null | grep -q .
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

# --- Strategy 3: bypass build.sh, call gradlew directly ---
if ! have_apk; then
  echo "==> [CI] Strategy 3: direct gradlew"
  if [ -x "$PROJECT_DIR/gradlew" ]; then
    cd "$PROJECT_DIR"
    ./gradlew assembleRelease --no-daemon || ./gradlew assembleDebug --no-daemon || true
    cd "$SCRIPT_DIR"
  elif [ -x ./gradlew ]; then
    ./gradlew assembleRelease --no-daemon || ./gradlew assembleDebug --no-daemon || true
  else
    echo "!! No gradlew in $PROJECT_DIR or $SCRIPT_DIR"
  fi
fi

echo "==> [CI] Result"
find "$PROJECT_DIR" -name '*.apk' -type f 2>/dev/null | sed 's/^/    /' || echo "    (none)"
have_apk || {
  echo "!! No APK produced — see log above"
  exit 1
}
