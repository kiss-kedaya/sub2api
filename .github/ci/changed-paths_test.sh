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

printf 'changed-paths classifier tests passed.\n'
