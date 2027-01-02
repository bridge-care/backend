#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."
groups=(payment standalone core)

group_for() {
  case "$1" in
    TestPaymentService*|TestConsultationServiceFlow|TestAmbulanceServiceBills*|TestAmbulanceServiceSettled*|TestStandaloneBookingSeed) echo payment ;;
    *Standalone*|TestBookingService*|TestConsultationServiceImage|TestAmbulanceService*) echo standalone ;;
    *) echo core ;;
  esac
}

tests_in_group() {
  local group=$1 test
  for test in "${tests[@]}"; do
    if [[ $(group_for "$test") == "$group" ]]; then
      printf '%s\n' "$test"
    fi
  done
}

request=${1:-}
for group in check "${groups[@]}"; do
  if [[ $request == "$group" ]]; then
    break
  fi
done
if [[ $# != 1 || $request != "$group" ]]; then
  printf 'Unknown E2E test group: %s (expected %s or check)\n' "$request" "${groups[*]}" >&2
  exit 1
fi

test_names=$(sed -nE 's/^func[[:space:]]+(Test[[:alnum:]_]*)[[:space:]]*\(.*/\1/p' internal/e2e/*_test.go | sed '/^TestMain$/d')
tests=()
if [[ -n $test_names ]]; then
  mapfile -t tests <<< "$test_names"
fi

if [[ $request == check ]]; then
  expected=$(printf 'e2e-%s\n' "${groups[@]}" | sort)
  actual=$(sed -nE 's/^[[:space:]]*group:[[:space:]]*\[([^]]*)\][[:space:]]*$/\1/p' .github/workflows/ci.yml |
    tr ',' '\n' | awk '$1 ~ /^e2e-/ {print $1}' | sort)
  if [[ $actual != "$expected" ]]; then
    echo 'E2E matrix groups do not match e2e-tests.sh' >&2
    exit 1
  fi

  assigned=$(
    for group in "${groups[@]}"; do
      selected=$(tests_in_group "$group")
      if [[ -z $selected ]]; then
        printf 'E2E test group is empty: %s\n' "$group" >&2
        exit 1
      fi
      printf '%s\n' "$selected"
    done
  )
  if [[ $(sort <<< "$assigned") != "$(sort -u <<< "$test_names")" ]]; then
    echo 'E2E groups must cover every test exactly once' >&2
    exit 1
  fi
  exit 0
fi

selected=$(tests_in_group "$request")
if [[ -z $selected ]]; then
  printf 'E2E test group is empty: %s\n' "$request" >&2
  exit 1
fi
printf '^(%s)$\n' "$(paste -sd '|' <<< "$selected")"
