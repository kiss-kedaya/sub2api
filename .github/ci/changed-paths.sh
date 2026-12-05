#!/usr/bin/env bash
# Classify a pull request by its changed paths (one per line on stdin).
# Prints:
#   backend=true|false
#   frontend=true|false
#   deploy=true|false
#
# - "backend=false" only when every path is under frontend/, docs/ or
#   openspec/, or is a Markdown file. Anything else, or no paths at all, prints
#   "backend=true", so the Go test jobs run whenever there is doubt.
# - "frontend=true" whenever any path can affect the Vite SPA build, frontend
#   lint/typecheck/tests, or cross-language frontend contract checks (including
#   docs/legal/*.md imported at build time and subsite_admin.go step-up route
#   coverage), or when no paths are given.
# - "deploy=true" whenever deployment/packaging scripts or CI workflow files
#   change, or when no paths are given (gates the macOS shell job).
set -euo pipefail
null_delim=false
if [ "${1:-}" = "-z" ] || [ "${1:-}" = "--null" ]; then
  null_delim=true
fi
backend=false
frontend=false
deploy=false
seen=false
classify_path() {
  local path=$1
  [ -n "$path" ] || return 0
  seen=true
  case "$path" in
    frontend/*|docs/*|openspec/*|*.md) ;;
    *) backend=true ;;
  esac
  case "$path" in
    frontend/*|docs/legal/*|deploy/spa/*|Makefile|.github/workflows/backend-ci.yml|.github/ci/*|backend/internal/server/routes/subsite_admin.go)
      frontend=true
      ;;
  esac
  case "$path" in
    deploy/*|Dockerfile*|.goreleaser*|backend/resources/*|.github/workflows/backend-ci.yml|.github/ci/*)
      deploy=true
      ;;
  esac
}
if [ "$null_delim" = true ]; then
  while IFS= read -r -d '' path; do
    classify_path "$path"
  done
else
  while IFS= read -r path; do
    classify_path "$path"
  done
fi
if [ "$seen" != true ]; then
  backend=true
  frontend=true
  deploy=true
fi
echo "backend=$backend"
echo "frontend=$frontend"
echo "deploy=$deploy"
