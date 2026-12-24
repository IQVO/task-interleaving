# Mutation testing: known equivalent / uncoverable mutants

Gate: `.gremlins.yaml` (`efficacy: 99`, `mutant-coverage: 93`, plain numbers), run per
domain package by `make mutation` (CI `mutation-fast` runs exactly that target, under
`ulimit -v 4000000`, timeout 30 min) and on `./internal/domain` by `make mutation-full`
(CI `mutation`). gremlins v0.6.0. `MUTATION_FAST_PKGS` in the Makefile is the one list: both
class-A aggregates (`stationtrip`, `policy`) and the two pure packages (`recommend`, `travel`).

## Per package, before and after the model-based wave (2026-12-19)

Measured with a private GOCACHE after `go clean -testcache`, `gremlins unleash <pkg>` with this
repo's `.gremlins.yaml`; "before" on an export of origin/develop, "after" on the PR branch.

| Package | Class | Before (killed / lived / not covered, efficacy, mutator coverage) | After | In the PR loop |
|---|---|---|---|---|
| `internal/domain/stationtrip` | A | 76 / 0 / 0, 100%, 100% | 76 / 0 / 0, 100%, 100% | yes |
| `internal/domain/policy` | A | 29 / 0 / 2, 100%, 93.55% | 29 / 0 / 2, 100%, 93.55% | yes |
| `internal/domain/recommend` | B | 7 / 0 / 0, 100%, 100% | 7 / 0 / 0, 100%, 100% | yes |
| `internal/domain/travel` | B | 14 / 0 / 0, 100%, 100% | 14 / 0 / 0, 100%, 100% | yes |

Every package already passed the gate and already ran on PRs; the wave changed the CI job to
call `make mutation` (one list instead of a hand-copied loop), raised its timeout from 15 to 30
minutes and added the address-space cap. No threshold changed. The scores did not move because
there were no lived mutants to kill; the new model tests add oracle strength (events, boundaries,
illegal commands) that gremlins' operator set does not reach, which the 16 hand mutants in PBT.md
show.

Measured 2026-11-15: 0 lived mutants in every package; the only non-killed
mutants are the two below.

| Package | File:line | Mutators | Why it is not killable |
|---|---|---|---|
| `internal/domain/policy` | `policy.go:34` | `INVERT_NEGATIVES`, `ARITHMETIC_BASE` (both NOT COVERED) | `const MaxHintTTLSeconds int64 = 1<<31 - 1`. Go's cover tool instruments statements, not constant declarations, so the line never appears in the coverage profile and gremlins reports NOT COVERED. Behaviour is asserted by the policy tests (the TTL ceiling boundary), but the profile cannot show it. |

Effect on the gate: policy measures 100% efficacy and 93.55% mutator coverage
(29 killed, 2 not covered), so `mutant-coverage` is 93, strictly below 93.55.
The other packages measure 100% / 100%. Raising `mutant-coverage` to 99 needs
the constant to become a statement-level expression (a production change, kept
out of this test-only ratchet) or the two mutants to be excluded.
