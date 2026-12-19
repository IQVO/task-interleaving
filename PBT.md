# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzSkillArguments` | `internal/adapters/inbound/a2a` | FuzzSkillArguments: the raw `arguments` of a skill request never panic a skill. With healthy repositories the outcome is an answer or a 400 / 404 problem, never the 500 internal-error one. |
| `FuzzReadToolArguments` | `internal/adapters/inbound/mcp` | FuzzReadToolArguments: whatever a model sends as tool arguments, no read tool panics and no failure is the generic internal error: with healthy repositories every failure is a typed rejection (invalid id / cursor / limit / state,  |
| `FuzzParsePolicyURI` | `internal/adapters/inbound/mcp` | FuzzParsePolicyURI: any string either parses to the single non-empty siteId after the warehouse://task-interleaving/policies/ prefix, or is rejected; a well-formed URI round-trips. |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzParseIfMatch` | `internal/adapters/inbound/http` | FuzzParseIfMatch: any header value is classified without a panic. A version always parses back from its own ETag, and a header that parses to a version is that version in digits (quoted or not); everything else is the stale marker |
| `FuzzValidLocationRef` | `internal/adapters/inbound/http` | FuzzValidLocationRef: a location reference is valid exactly when it is at most 128 characters and holds a non-space character; it never panics on invalid UTF-8. |
| `FuzzIntParam` | `internal/adapters/inbound/http` | FuzzIntParam: a query parameter is absent (0), or a positive integer exactly once; nothing else is accepted and nothing panics. |
| `FuzzDeclarePolicyRequest` | `internal/adapters/inbound/http` | FuzzDeclarePolicyRequest: PUT /sites/{siteId}/policy with any site, If-Match and body never answers 5xx; a 200 carries the new version as its ETag. |
| `FuzzReadRequests` | `internal/adapters/inbound/http` | FuzzReadRequests: the read endpoints with any path ids and query parameters never answer 5xx. |
| `FuzzRecommendationRequest` | `internal/adapters/inbound/http` | FuzzRecommendationRequest: POST /recommendations with any Idempotency-Key and body never answers 5xx. |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleEventData: a well-formed CloudEvents 1.0 envelope around ANY data payload never panics a consumer and never makes it return a retryable error. |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleRawMessage: any bytes at all on the topic never panic a consumer and never make it return a retryable error (a non-CloudEvent is logged and skipped). |
| `FuzzDecodeCursor` | `internal/application/usecases` | FuzzDecodeCursor: any string either is rejected with ErrInvalidCursor or decodes to a key that re-encodes to a cursor decoding to the same key; it never panics. |
| `FuzzRecommendedCandidatesAreIssuable` | `internal/domain/stationtrip` | FuzzRecommendedCandidatesAreIssuable: whatever the geometry (finite coordinates of any magnitude), every non-empty answer of the recommender is accepted by StationTrip.IssueHint under the same policy, and what the hint lists is wh |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestListHintsPaginationProp` | `internal/application/usecases` | TestListHintsPaginationProp: walking the pages of any filter and page size yields exactly the matching hints, newest first (issued-at then id, descending), each once; no page is longer than the limit; a next cursor is returned exa |
| `TestCursorRoundTripProp` | `internal/application/usecases` | TestCursorRoundTripProp: a key survives EncodeCursor/DecodeCursor, the cursor is URL-safe, and DecodeCursor never accepts a cursor that decodes to nothing. |
| `TestStationTripModelProp` (+ `...Coverage`) | `internal/domain/stationtrip` | Model-based (wave 2): completion, hint issue (valid, on the policy's bounds, or broken in exactly one of 15 ways), claim, expiry, event clearing and reads against an independent model; every return value, `errors.Is` refusal and emitted event (all fields, header included) is the predicted one; a refused or ignored command changes neither state nor pending events; getters hand out copies; `Restore(Snapshot())` is the same aggregate. |
| `TestPolicyChainModelProp` (+ `...Coverage`) | `internal/domain/policy` | Model-based (wave 2): the declaration chain as DeclarePolicy runs it (New, WithChanges against the current version, Restore of what is stored, redeclaring on another site); each refusal answers the broken rule's error and keeps the current version; an earlier version never changes; types read back sorted and de-duplicated by a hand-written order. |
| `TestServiceModelProp` (+ `...Coverage`) | `internal/application/usecases` | Model-based (wave 2): TaskAvailable / TaskClaimed / TaskCompleted messages, redeliveries of the same CloudEvents id, invalid messages, ExpireHints runs, DeclarePolicy (If-Match absent / current / stale / invalid settings) and clock moves through the real use cases, in-memory adapters and the real CloudEvents encoder; outcomes, hint candidates (an independent |dx| oracle on a hand-drawn floor), published CloudEvents (type, subject, topic, count, HintIssued data) and the stored tasks, trips and policy match the model; a redelivered id is a duplicate that changes and publishes nothing. |
| `TestStationIDAndHintIDProp` | `internal/domain/stationtrip` | TestStationIDAndHintIDProp: a valid id round-trips unchanged; an id is valid exactly when it is 1..64 characters with no whitespace, control character or '/'; a hint id also needs the "hint-" prefix and a non-empty suffix. Neither |
| `TestRecommendMatchesOracleProp` | `internal/domain/recommend` | TestRecommendMatchesOracleProp: the ranked candidates are exactly the eligible, same-site, geometry-known, within-detour tasks other than the completed one, one per task id, ordered by detour then id, cut to MaxCandidates, ranked  |
| `TestRecommendIgnoresPoolOrderProp` | `internal/domain/recommend` | TestRecommendIgnoresPoolOrderProp: the pool order never changes the answer (task ids are unique in the real pool, so the drawn pool has unique ids). |
| `TestRecommendCandidateLimitIsAPrefixProp` | `internal/domain/recommend` | TestRecommendCandidateLimitIsAPrefixProp: raising MaxCandidates only appends: the shorter list is a prefix of the longer one. |
| `TestRecommendPreconditionsProp` | `internal/domain/recommend` | TestRecommendPreconditionsProp: no model and an origin without geometry are refused with their own error, whatever the pool. |
| `TestRectilinearProp` | `internal/domain/travel` | TestRectilinearProp: over known places the distance is a non-negative multiple of 0.1 m, zero from a place to itself, symmetric, equal to the formula |dx|+|dy|+w|dz| (to the rounding), and never decreases when the vertical weight  |
| `TestNewRectilinearWeightProp` | `internal/domain/travel` | TestNewRectilinearWeightProp: a weight is accepted exactly when it is finite and >= 0. |
| `TestRoundProp` | `internal/domain/travel` | TestRoundProp: Round is idempotent, within 0.05 of its input and lands on a tenth. |
| `TestPolicySettingsProp` | `internal/domain/policy` | TestPolicySettingsProp: a policy is built exactly when the settings meet every invariant, and then it reads back the same settings (types sorted and de-duplicated); it is immutable (WithChanges returns the next version and never a |
| `TestPolicyDoesNotAliasInputProp` | `internal/domain/policy` | TestPolicyDoesNotAliasInputProp: mutating the caller's slice or the one returned by an accessor never changes the policy. |

## Model-based coverage

Wave 2 (fleet rule section 2). Every package under `internal/domain/` and the use-case service,
by class:

| Package | Class | Test | Notes |
|---|---|---|---|
| `internal/domain/stationtrip` | A (aggregate: RecordCompletion, IssueHint, RecordClaim, Expire, ClearDomainEvents, Snapshot/Restore) | `TestStationTripModelProp` + `TestStationTripModelPropCoverage` | Upgraded from wave 1: added the full event postconditions (whole `HintIssued`/`HintConsumed`/`HintExpired` incl. header, was: names and a few fields), boundary instants (completion at / 1ns after the last one, claim at the edges of `[issuedAt, expiresAt)`, expiry at / 1ns before), boundary candidate sets (1 and MaxCandidates, detour 0 and exactly MaxDetourM, detour ties ordered by id), six more refusal kinds (tie order, blank task, NaN / just-over / just-negative detour, empty slice vs nil), a policy version above 1, an `observe` action that scribbles over every returned slice/point, and the coverage twin. |
| `internal/domain/policy` | A (versioned aggregate: New, WithChanges, Restore) | `TestPolicyChainModelProp` + `TestPolicyChainModelPropCoverage` | New. Immutable value per version, so "unchanged" means the current and the previous version still read as the model says. Wave-1 `TestPolicySettingsProp` stays (single-step oracle over noisy settings). |
| `internal/domain/recommend` | B (pure ranking) | `TestRecommendMatchesOracleProp`, `...IgnoresPoolOrderProp`, `...CandidateLimitIsAPrefixProp`, `...PreconditionsProp` (wave 1) | Reference oracle, metamorphic (pool order, limit prefix) and precondition properties already cover it; nothing added. |
| `internal/domain/travel` | B (distance model) | `TestRectilinearProp`, `TestNewRectilinearWeightProp`, `TestRoundProp` (wave 1) | Formula oracle, symmetry/identity/monotonicity, idempotent rounding; nothing added. |
| `internal/application/usecases` | service (consumers + DeclarePolicy + ExpireHints) | `TestServiceModelProp` + `TestServiceModelPropCoverage` | New. Idempotency here is the consumers' CloudEvents id (`ProcessedEvents`); `Recommend` is a read-only simulation and the HTTP Idempotency-Key replay stays covered by the adapter tests and `FuzzRecommendationRequest`. |

Coverage twins run at rapid's default 100 checks (gremlins runs the tests without
`-rapid.checks`) and were run 300-500 times each with no miss: `TestStationTripModelPropCoverage`
pools two `rapid.Check` runs into one counter (one single run in ~600 missed a rare refusal kind);
`TestServiceModelPropCoverage` reaches the deep states through a `warmUp` (declare + make tasks
available in 3 of 4 runs) and a `journey` action (claim, complete, then claim a hinted task) that
run through the same checked commands. Every new property was checked against hand mutations
(16 mutants applied with `go test -overlay`, all killed: completion `<=`, claim window, superseded
id, event header site, point aliasing, consumed instant, type de-duplication, version step, TTL
ceiling `>=`, Restore version guard, duplicate-id guard, ClaimedBy, If-Match `<`, stale completion,
analytics-only routing of HintConsumed, candidate start location).

## Not covered, and why

- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.
- The use-case model runs over the in-memory adapters, which never fail; a rolled-back unit of work
  is covered by `faults_test.go`.

## Findings

- **Fixed (own commit, seed committed):** `recommend.Recommend` could rank a NaN detour. An infinite vertical gap (finite coordinates of ±1e308 m) at vertical weight 0 makes rectilinear-v1 answer 0 × +Inf = NaN; NaN compares false with `MaxDetourM`, so the task passed the bound and was ranked first, `StationTrip.IssueHint` then refused it (ErrCandidateDetour) and the TaskCompleted consumer failed as a transient error (retried, then dead-lettered). Found by `FuzzRecommendedCandidatesAreIssuable`; the recommender now drops NaN detours (regression test + seed `testdata/fuzz/FuzzRecommendedCandidatesAreIssuable/`).
- **Fixed (kit):** `decodeStrict` (a2a) and `decodeJSON` (http) accepted a stray closing bracket (`{}}`): `dec.More()` is false before `}`/`]`; the second token must now be EOF.
- **Observation (not changed):** `recommend.Recommend` documents 'same input, any pool order, same output', but two pool entries with the SAME task id and the same detour yet different type/location are ordered by an unstable sort, so the kept entry can depend on pool order. Unreachable today: the pool is keyed by task id. The order-independence property therefore draws unique ids; the oracle property draws duplicate ids and compares only (id, detour).
- **Observation:** the Kafka consumer fuzz runs over the in-memory adapters (they never fail), so the asserted outcome is nil, or the dead-letter classification (`errPoison`) for a consumer configured with DeadLetterInvalid + DLQ; a retryable error from a real Postgres/Kafka failure is out of scope here (integration tests cover it).

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
