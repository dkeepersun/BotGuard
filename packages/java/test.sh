#!/bin/sh
# Compiles and executes the zero-dependency BotGuard Java 17+ SDK test suite.
# When no working JDK >= 17 is installed:
#   - exits 0 with a skip notice if BOTGUARD_REQUIRE_JAVA is unset or "0"
#   - exits 1 if BOTGUARD_REQUIRE_JAVA="1"

set -eu

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd)"

JAVAC_BIN=""
JAVA_BIN=""
JDK_MAJOR=""

check_jdk_bin() {
  cand_dir="$1"
  if [ -z "${cand_dir}" ] || [ ! -x "${cand_dir}/javac" ] || [ ! -x "${cand_dir}/java" ]; then
    return 1
  fi
  ver_out="$("${cand_dir}/javac" -version 2>&1)" || return 1
  major="$(printf '%s\n' "${ver_out}" | head -n 1 | sed -n 's/^javac 1\.\([0-9][0-9]*\).*/\1/p; s/^javac \([0-9][0-9]*\).*/\1/p')"
  case "${major}" in
    ''|*[!0-9]*)
      return 1
      ;;
  esac
  if [ "${major}" -lt 17 ]; then
    return 1
  fi
  "${cand_dir}/java" -version >/dev/null 2>&1 || return 1
  JAVAC_BIN="${cand_dir}/javac"
  JAVA_BIN="${cand_dir}/java"
  JDK_MAJOR="${major}"
  return 0
}

find_jdk() {
  if [ -n "${JAVA_HOME:-}" ] && check_jdk_bin "${JAVA_HOME}/bin"; then
    return 0
  fi

  for brew_dir in \
    /opt/homebrew/opt/openjdk/bin \
    /opt/homebrew/opt/openjdk@21/bin \
    /opt/homebrew/opt/openjdk@17/bin \
    /usr/local/opt/openjdk/bin \
    /usr/local/opt/openjdk@21/bin \
    /usr/local/opt/openjdk@17/bin
  do
    if check_jdk_bin "${brew_dir}"; then
      return 0
    fi
  done

  for brew_glob in /opt/homebrew/opt/openjdk@*/bin /usr/local/opt/openjdk@*/bin; do
    if [ -d "${brew_glob}" ] && check_jdk_bin "${brew_glob}"; then
      return 0
    fi
  done

  if [ -x /usr/libexec/java_home ]; then
    mac_jh="$(/usr/libexec/java_home -v 17+ 2>/dev/null || true)"
    if [ -n "${mac_jh}" ] && check_jdk_bin "${mac_jh}/bin"; then
      return 0
    fi
  fi

  for mac_vm in /Library/Java/JavaVirtualMachines/*/Contents/Home/bin; do
    if [ -d "${mac_vm}" ] && check_jdk_bin "${mac_vm}"; then
      return 0
    fi
  done

  path_javac="$(command -v javac 2>/dev/null || true)"
  if [ -n "${path_javac}" ]; then
    path_dir="$(dirname -- "${path_javac}")"
    if check_jdk_bin "${path_dir}"; then
      return 0
    fi
  fi

  return 1
}

if ! find_jdk; then
  if [ "${BOTGUARD_REQUIRE_JAVA:-0}" = "1" ]; then
    echo "ERROR: JDK 17+ is required (BOTGUARD_REQUIRE_JAVA=1), but no working JDK >= 17 was found." >&2
    exit 1
  fi
  echo "SKIP: No working JDK 17+ found; skipping packages/java tests (set BOTGUARD_REQUIRE_JAVA=1 to enforce)."
  exit 0
fi

BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/botguard-java-sdk.XXXXXX")"
trap 'rm -rf "${BUILD_DIR}"' EXIT INT TERM

mkdir -p "${BUILD_DIR}/classes"
find "${SCRIPT_DIR}/src/main/java" "${SCRIPT_DIR}/src/test/java" -name '*.java' | sort > "${BUILD_DIR}/sources.txt"

echo "Running Java SDK tests with JDK ${JDK_MAJOR} (${JAVAC_BIN})..."
"${JAVAC_BIN}" -encoding UTF-8 -Xlint:all -Werror --release 17 -d "${BUILD_DIR}/classes" "@${BUILD_DIR}/sources.txt"
"${JAVA_BIN}" -ea -Dbotguard.fixtures.dir="${REPO_ROOT}/api/fixtures" -cp "${BUILD_DIR}/classes" io.botguard.sdk.BotGuardSdkTest
