#!/usr/bin/env bash
# Run after building the WebUI and the embedded worker (make test-cores).
set -euo pipefail
cd "$(dirname "$0")/.."

fail() {
    printf 'Core checks incomplete. %s\n' "$*" >&2
    exit 1
}

input=${SING_BOX_TEST_BINARIES:-}
[[ $input =~ ^([^:]+:)+[^:]+$ ]] || fail 'Set SING_BOX_TEST_BINARIES to absolute paths for at least two versions, separated by colons.'
IFS=: read -r -a cores <<< "$input"
declare -A versions=()
for core in "${cores[@]}"; do
    [[ $core = /* && -f $core && -x $core ]] || fail "Expected an executable absolute path ($core)."
    version=$("$core" version)
    line=${version%%$'\n'*}
    [[ $line == 'sing-box version '* ]] || fail "Unrecognized version ($core)."
    printf '%s (%s)\n' "$line" "$core"
    versions["$line"]=1
done
(( ${#versions[@]} >= 2 )) || fail 'Two distinct sing-box versions are required.'
[[ -f frontend/dist/taskworker/generation.mjs ]] || fail 'Run make test-cores to rebuild the worker first.'

# A skipped test (e.g. via GOFLAGS=-short) is not evidence of a successful run.
run_go_checks() {
    go test -count=1 -v -run "$1" ./bridge | awk '
        { print }
        /--- SKIP:/ { skipped++ }
        /^--- PASS:/ { passed++ }
        END {
            if (skipped || passed != target) {
                print "Expected", target, "Go tests. Passed", passed+0, "skipped", skipped+0
                exit 1
            }
        }
    ' target="$2"
}

run_go_checks '^(TestSubscriptionSelectorContinuity|TestSRSWithRealCores|TestSRSLargeRealFile|TestSelectionControllerBatchesReads|TestSRSValidationDoesNotHoldWriterLock|TestSRSLocalPathAliases)$' 6
for core in "${cores[@]}"; do
    printf 'DNS direct and proxy probes (%s)\n' "$core"
    SING_BOX_DNS_TEST_BINARY="$core" run_go_checks '^TestDNSProbeWithInstalledCore$' 1
done

cd frontend
./node_modules/.bin/vitest run src/utils/__tests__/{logicalTraffic,rulesetReferences,tunMode}.spec.ts
printf 'Core checks passed for %d versions.\n' "${#versions[@]}"
