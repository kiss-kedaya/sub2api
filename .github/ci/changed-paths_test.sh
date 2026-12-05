#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CLASSIFIER="${SCRIPT_DIR}/changed-paths.sh"

assert_classify() {
  local name=$1
  local input=$2
  local want_backend=$3
  local want_frontend=$4
  local want_deploy=$5
  local actual expected

  actual="$(printf '%s' "$input" | bash "$CLASSIFIER")"
  expected="$(printf 'backend=%s\nfrontend=%s\ndeploy=%s' "$want_backend" "$want_frontend" "$want_deploy")"
  if [ "$actual" != "$expected" ]; then
    printf 'FAIL [%s]:\nexpected:\n%s\nactual:\n%s\n' "$name" "$expected" "$actual" >&2
    exit 1
  fi
}

assert_classify "empty input fails safe" "" true true true
assert_classify "pure backend go file" $'backend/internal/service/billing.go\n' true false false
assert_classify "subsite_admin route triggers frontend stepup contract" $'backend/internal/server/routes/subsite_admin.go\n' true true false
assert_classify "pure frontend file" $'frontend/src/views/user/CustomPageView.vue\n' false true false
assert_classify "legal doc triggers frontend only" $'docs/legal/privacy.zh.md\n' false true false
assert_classify "non-legal docs skip all heavy suites" $'docs/README.md\nREADME.md\n' false false false
assert_classify "deploy script triggers backend and deploy" $'deploy/apple-container.sh\n' true false true
assert_classify "deploy spa contract triggers frontend and deploy" $'deploy/spa/verify-spa-bundle.mjs\n' true true true
assert_classify "backend resources trigger deploy check" $'backend/resources/model-pricing/model_prices_and_context_window.json\n' true false true
assert_classify "ci workflow triggers all" $'.github/workflows/backend-ci.yml\n' true true true
assert_classify "ci helper triggers all" $'.github/ci/changed-paths.sh\n' true true true

# Regression test through the real Git diff -z boundary with non-ASCII Unicode paths
tmp_repo="$(mktemp -d)"
trap 'rm -rf "$tmp_repo"' EXIT
git -C "$tmp_repo" init -q
git -C "$tmp_repo" config user.email "ci-test@example.invalid"
git -C "$tmp_repo" config user.name "CI Test"
touch "$tmp_repo/README.md"
git -C "$tmp_repo" add README.md
git -C "$tmp_repo" commit -q -m "base"
mkdir -p "$tmp_repo/frontend/src/__tests__"
printf 'test\n' > "$tmp_repo/frontend/src/__tests__/中文.spec.ts"
git -C "$tmp_repo" add .
git -C "$tmp_repo" commit -q -m "add unicode spec"
actual_unicode="$(git -C "$tmp_repo" -c core.quotePath=false diff --name-only --no-renames -z HEAD^1 HEAD | bash "$CLASSIFIER" -z)"
expected_unicode="$(printf 'backend=false\nfrontend=true\ndeploy=false')"
if [ "$actual_unicode" != "$expected_unicode" ]; then
  printf 'FAIL [unicode git diff -z boundary]:\nexpected:\n%s\nactual:\n%s\n' "$expected_unicode" "$actual_unicode" >&2
  exit 1
fi

printf 'changed-paths classifier tests passed.\n'
