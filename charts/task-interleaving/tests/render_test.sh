#!/usr/bin/env bash
# Chart render assertions: the chart deploys the REAL runtime of this context
# (ADR 0006: Postgres and Kafka are the only runtime, no in-memory mode), so
# the mandatory configuration has no silent default, no *_MODE variable is
# ever rendered, and the env the binary reads is the env the chart renders.
# Run: bash charts/task-interleaving/tests/render_test.sh   (needs helm)
set -euo pipefail

chart_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo_dir="$(cd "$chart_dir/../.." && pwd)"
release=task-interleaving
# Dummy values, no password: the chart refuses to render without a database
# source and without Kafka brokers.
base=(--set database.url=postgres://u@example.invalid:5432/db --set kafka.brokers=kafka.example.invalid:9092)
# Every optional value set (ct lint's values file), so every env var the
# binary can read is rendered.
everything=(-f "$chart_dir/ci/all-components-values.yaml")

fail() { echo "FAIL: $*" >&2; exit 1; }

render() { helm template "$release" "$chart_dir" "$@"; }
# render_only <template> <helm args...>
render_only() { local t="$1"; shift; render "$@" --show-only "templates/$t"; }

configmap="$(render_only configmap.yaml "${base[@]}")"
deployment="$(render_only deployment.yaml "${base[@]}")"
configmap_name="$(awk '/^  name:/ {print $2; exit}' <<<"$configmap")"
[[ -n "$configmap_name" ]] || fail "could not read the ConfigMap name"

# --- the ConfigMap is mounted (gap fix D14) ---------------------------------
grep -A3 'envFrom:' <<<"$deployment" | grep -q 'configMapRef:' \
  || fail "Deployment does not mount the ConfigMap via envFrom"
grep -A3 'envFrom:' <<<"$deployment" | grep -q "name: $configmap_name" \
  || fail "Deployment envFrom does not reference ConfigMap $configmap_name"

# --- mandatory configuration is rendered from values -------------------------
env_value() { # env_value <rendered> <NAME>
  grep -A1 "name: $2\$" <<<"$1" | grep -m1 'value:' | sed -E 's/.*value: "?//; s/"$//'
}
[[ "$(env_value "$deployment" KAFKA_BROKERS)" == "kafka.example.invalid:9092" ]] || fail "KAFKA_BROKERS is not rendered from kafka.brokers"
[[ "$(env_value "$deployment" FULFILLMENT_CONSUMER_GROUP)" == "task-interleaving-fulfillment" ]] || fail "FULFILLMENT_CONSUMER_GROUP is not rendered from config.fulfillmentConsumerGroup"
[[ "$(env_value "$deployment" LAYOUT_CONSUMER_GROUP)" == "task-interleaving-layout" ]] || fail "LAYOUT_CONSUMER_GROUP is not rendered from config.layoutConsumerGroup"
grep -A4 'name: DATABASE_URL$' <<<"$deployment" | grep -q 'secretKeyRef:' || fail "DATABASE_URL must come from a Secret (secretKeyRef)"
grep -A6 'name: MIGRATIONS_DATABASE_URL$' <<<"$deployment" | grep -q 'optional: true' || fail "MIGRATIONS_DATABASE_URL must be an optional secretKeyRef"
for var in KAFKA_BROKERS FULFILLMENT_CONSUMER_GROUP LAYOUT_CONSUMER_GROUP; do
  grep -q "^  $var: " <<<"$configmap" || fail "the ConfigMap does not carry $var"
done
if grep -qE '^  (MIGRATIONS_)?DATABASE_URL:' <<<"$configmap"; then fail "a DSN must never land in the ConfigMap"; fi

# The consumer group ids come from values: overriding them changes the env.
renamed="$(render_only deployment.yaml "${base[@]}" --set config.fulfillmentConsumerGroup=g-ful --set config.layoutConsumerGroup=g-lay)"
[[ "$(env_value "$renamed" FULFILLMENT_CONSUMER_GROUP)" == "g-ful" ]] || fail "config.fulfillmentConsumerGroup does not reach FULFILLMENT_CONSUMER_GROUP"
[[ "$(env_value "$renamed" LAYOUT_CONSUMER_GROUP)" == "g-lay" ]] || fail "config.layoutConsumerGroup does not reach LAYOUT_CONSUMER_GROUP"

# --- no in-memory / permissive mode, ever (ADR 0006) -------------------------
no_mode() { # no_mode <label> <rendered>
  if grep -qE '(name: |^  )[A-Z_]+_MODE:?$|^  [A-Z_]+_MODE: ' <<<"$2"; then fail "$1 renders a *_MODE variable; they default to kafka and must never be set"; fi
  if grep -qiE 'value: "?permissive' <<<"$2"; then fail "$1 renders permissive, which the binary rejects at boot"; fi
}
no_mode "ConfigMap" "$configmap"
no_mode "Deployment" "$deployment"
all_docs="$(render "${base[@]}" "${everything[@]}")"
no_mode "the full render" "$all_docs"
if grep -q 'DATABASE_URL: ""' <<<"$all_docs"; then fail "an empty DATABASE_URL must never be rendered"; fi

# --- probes: /healthz liveness (and startup), /readyz readiness --------------
probe_block() { # probe_block <probeName> <rendered deployment>
  awk -v p="$1:" '$1 == p {f=1; next} f && /^          [a-zA-Z]/ {exit} f {print}' <<<"$2"
}
grep -q 'path: /healthz' <<<"$(probe_block livenessProbe "$deployment")" || fail "livenessProbe must hit /healthz"
grep -q 'path: /healthz' <<<"$(probe_block startupProbe "$deployment")" || fail "startupProbe must hit /healthz"
readiness="$(probe_block readinessProbe "$deployment")"
grep -q 'path: /readyz' <<<"$readiness" || fail "readinessProbe must hit /readyz"
# /readyz checks Postgres AND that a Kafka broker answers (cached 3 s, bounded 2 s): give it a sane
# delay, period, timeout and failure budget so a broker blip does not flap.
grep -q 'initialDelaySeconds: [1-9]' <<<"$readiness" || fail "readinessProbe needs an initialDelaySeconds"
grep -q 'periodSeconds: [1-9]' <<<"$readiness" || fail "readinessProbe needs a periodSeconds"
grep -q 'timeoutSeconds: [3-9]' <<<"$readiness" || fail "readinessProbe timeoutSeconds must exceed the 2 s dependency check bound"
grep -q 'failureThreshold: [3-9]' <<<"$readiness" || fail "readinessProbe needs a failureThreshold of at least 3"
probe_block livenessProbe "$deployment" | grep -q 'failureThreshold: [3-9]' || fail "livenessProbe needs a failureThreshold of at least 3"

# --- container hardening ------------------------------------------------------
grep -q 'runAsNonRoot: true' <<<"$deployment" || fail "the pod must run as non-root"
grep -q 'readOnlyRootFilesystem: true' <<<"$deployment" || fail "the root filesystem must be read-only"
grep -q 'allowPrivilegeEscalation: false' <<<"$deployment" || fail "privilege escalation must be disabled"
grep -A2 'capabilities:' <<<"$deployment" | grep -q 'ALL' || fail "capabilities must drop ALL"

# --- graceful shutdown room ----------------------------------------------------
# cmd/api stops and awaits its workers one by one, each bounded by 10 s:
# SHUTDOWN_DRAIN_DELAY (5s) + HTTP drain 10s + 2 consumers 2 x 10s + hint-expiry
# worker 10s + relay 10s = 55s in the worst case.
grace="$(awk '/terminationGracePeriodSeconds:/ {print $2; exit}' <<<"$deployment")"
(( grace > 55 )) || fail "terminationGracePeriodSeconds is $grace; want more than 55 (drain delay + HTTP + 2 consumers + expiry worker + relay)"

# --- optional values reach the ConfigMap and the Deployment -------------------
tuned_args=("${base[@]}" --set config.outboxRelayInterval=7s --set config.outboxMaxAttempts=5 \
  --set config.shutdownDrainDelay=3s --set config.hintExpiryInterval=2s \
  --set config.httpAddr=:9090 --set config.logLevel=debug)
tuned_cm="$(render_only configmap.yaml "${tuned_args[@]}")"
tuned_dep="$(render_only deployment.yaml "${tuned_args[@]}")"
for kv in 'OUTBOX_RELAY_INTERVAL: "7s"' 'OUTBOX_MAX_ATTEMPTS: "5"' 'SHUTDOWN_DRAIN_DELAY: "3s"' \
  'HINT_EXPIRY_INTERVAL: "2s"' 'HTTP_ADDR: ":9090"' 'LOG_LEVEL: "debug"'; do
  grep -q "$kv" <<<"$tuned_cm" || fail "the ConfigMap does not render $kv"
done
for pair in OUTBOX_RELAY_INTERVAL=7s OUTBOX_MAX_ATTEMPTS=5 SHUTDOWN_DRAIN_DELAY=3s HINT_EXPIRY_INTERVAL=2s \
  HTTP_ADDR=:9090 LOG_LEVEL=debug; do
  [[ "$(env_value "$tuned_dep" "${pair%%=*}")" == "${pair#*=}" ]] || fail "the Deployment does not render ${pair%%=*}=${pair#*=}"
done
# Unset optional values are not rendered at all, so the binary's defaults apply.
for var in OUTBOX_RELAY_INTERVAL SHUTDOWN_DRAIN_DELAY HINT_EXPIRY_INTERVAL; do
  if grep -q "$var" <<<"$deployment"; then fail "$var must not be rendered while its value is empty"; fi
done
# The relay attempt cap defaults to 20 and 0 (unlimited) is rendered as is.
grep -q 'OUTBOX_MAX_ATTEMPTS: "20"' <<<"$configmap" || fail "OUTBOX_MAX_ATTEMPTS must default to 20"
unlimited="$(render_only configmap.yaml "${base[@]}" --set config.outboxMaxAttempts=0)"
grep -q 'OUTBOX_MAX_ATTEMPTS: "0"' <<<"$unlimited" || fail "config.outboxMaxAttempts=0 is not rendered"

# --- chart vs binary ------------------------------------------------------------
# Every env var cmd/api reads must be rendered into the Deployment when every
# optional value is set. The names come from the binary's own os.Getenv /
# getenv("...") literals and its *_CONSUMER_GROUP specs, so a new variable in
# cmd/api fails this test until the chart renders it. MIGRATIONS_DATABASE_URL
# is read by internal/adapters/outbound/postgres/migrate.go.
binary_env() {
  local f
  for f in "$repo_dir"/cmd/api/*.go; do
    case "$f" in *_test.go) continue ;; esac
    grep -hoE '[Gg]etenv\("[A-Z][A-Z0-9_]*"' "$f" || true
    grep -hoE '"[A-Z]+_CONSUMER_GROUP"' "$f" || true
  done | sed -E 's/.*"([A-Z0-9_]+)".*/\1/' | sort -u
}
# Word splitting is safe: the names are [A-Z0-9_] only (bash 3.2 has no mapfile).
# shellcheck disable=SC2207
api_vars=($(binary_env))
(( ${#api_vars[@]} >= 10 )) || fail "found only ${#api_vars[@]} env literals in cmd/api; the scan is looking in the wrong place"
full_deployment="$(render_only deployment.yaml "${everything[@]}")"
for var in "${api_vars[@]}" MIGRATIONS_DATABASE_URL; do
  grep -q "name: $var\$" <<<"$full_deployment" || fail "the Deployment does not render $var, which the binary reads"
done
# Every key the ConfigMap renders is a variable cmd/api reads (no dead keys).
full_configmap="$(render_only configmap.yaml "${everything[@]}")"
known=" ${api_vars[*]} "
while read -r key; do
  [[ "$known" == *" $key "* ]] || fail "ConfigMap key $key is read by no binary"
done < <(awk '/^data:/ {d=1; next} d && /^  [A-Z]/ {sub(/:.*/, ""); sub(/^  /, ""); print}' <<<"$full_configmap")

# --- the Secret ----------------------------------------------------------------
secret="$(render_only secret.yaml "${base[@]}")"
grep -q 'DATABASE_URL: "postgres://u@example.invalid:5432/db"' <<<"$secret" || fail "database.url does not land in the chart Secret"
existing="$(render --set database.existingSecret=my-db --set kafka.brokers=k:9092)"
if grep -q 'kind: Secret' <<<"$existing"; then fail "an existingSecret must suppress the chart Secret"; fi
grep -A4 'name: DATABASE_URL$' <<<"$existing" | grep -q 'name: my-db' || fail "an existingSecret is not referenced by DATABASE_URL"

# --- refusals: the mandatory values name themselves -------------------------------
expect_refusal() { # expect_refusal <why> <needle> <helm args...>
  local why="$1" needle="$2" err; shift 2
  if err="$(helm template "$release" "$chart_dir" "$@" 2>&1)"; then
    fail "the chart must refuse to render: $why"
  fi
  grep -qF -- "$needle" <<<"$err" || fail "the refusal for '$why' does not name '$needle':
$err"
}
expect_refusal "no database source and no brokers" "database.url or database.existingSecret"
expect_refusal "no database source" "database.url or database.existingSecret" --set kafka.brokers=k:9092
expect_refusal "no brokers" "kafka.brokers" --set database.url=postgres://u@h/db
expect_refusal "an empty fulfillment group" "config.fulfillmentConsumerGroup" "${base[@]}" --set config.fulfillmentConsumerGroup=
expect_refusal "an empty layout group" "config.layoutConsumerGroup" "${base[@]}" --set config.layoutConsumerGroup=
expect_refusal "a short grace period" "terminationGracePeriodSeconds" "${base[@]}" --set terminationGracePeriodSeconds=20
expect_refusal "a grace period just under the worst case" "terminationGracePeriodSeconds" "${base[@]}" --set terminationGracePeriodSeconds=54
expect_refusal "FULFILLMENT_MODE through extraEnv" "*_MODE" "${base[@]}" --set 'extraEnv[0].name=FULFILLMENT_MODE' --set 'extraEnv[0].value=permissive'
expect_refusal "LAYOUT_MODE through extraEnv" "ADR 0006" "${base[@]}" --set 'extraEnv[0].name=LAYOUT_MODE' --set 'extraEnv[0].value=kafka'

# --- OpenTelemetry (ADR 0014 api, ADR 0015 every binary): the api Deployment ---
# The four variables cmd/*/telemetry.go and internal/telemetry read. Every
# component Deployment renders them (asserted per component further down, once
# each one is rendered).
otel_vars=(OTEL_EXPORTER_OTLP_ENDPOINT OTEL_SERVICE_NAME SERVICE_VERSION ENVIRONMENT)
for var in "${otel_vars[@]}"; do
  grep -q "name: $var\$" <<<"$deployment" || fail "the api Deployment does not render $var"
done
[[ "$(env_value "$deployment" OTEL_EXPORTER_OTLP_ENDPOINT)" == "otel-collector.observability.svc.cluster.local:4317" ]] || fail "the api OTEL_EXPORTER_OTLP_ENDPOINT is not the in-cluster Collector"
[[ "$(env_value "$deployment" OTEL_SERVICE_NAME)" == "task-interleaving" ]] || fail "the api OTEL_SERVICE_NAME is not task-interleaving"
[[ "$(env_value "$deployment" ENVIRONMENT)" == "local" ]] || fail "the api ENVIRONMENT is not local"
# serviceVersion is empty by default and falls back to image.tag (values.yaml
# sets "local"), then to the chart appVersion when the tag is empty.
[[ "$(env_value "$deployment" SERVICE_VERSION)" == "local" ]] || fail "the api SERVICE_VERSION is not the image.tag fallback"
untagged="$(render_only deployment.yaml "${base[@]}" --set image.tag=)"
[[ "$(env_value "$untagged" SERVICE_VERSION)" == "0.1.0" ]] || fail "SERVICE_VERSION must fall back to the chart appVersion when image.tag is empty"
pinned="$(render_only deployment.yaml "${base[@]}" --set otel.serviceVersion=9.9.9 --set environment=staging --set otel.endpoint=collector:4317 --set otel.serviceName=ti)"
[[ "$(env_value "$pinned" SERVICE_VERSION)" == "9.9.9" ]] || fail "otel.serviceVersion does not reach SERVICE_VERSION"
[[ "$(env_value "$pinned" ENVIRONMENT)" == "staging" ]] || fail "environment does not reach ENVIRONMENT"
[[ "$(env_value "$pinned" OTEL_EXPORTER_OTLP_ENDPOINT)" == "collector:4317" ]] || fail "otel.endpoint does not reach OTEL_EXPORTER_OTLP_ENDPOINT"
[[ "$(env_value "$pinned" OTEL_SERVICE_NAME)" == "ti" ]] || fail "otel.serviceName does not reach OTEL_SERVICE_NAME"
# otel.enabled=false renders none of the four anywhere (the binaries then run
# on their own defaults: localhost:4317, version dev, environment local).
no_otel="$(render "${base[@]}" "${everything[@]}" --set otel.enabled=false)"
if grep -Eq 'name: (OTEL_[A-Z_]+|SERVICE_VERSION|ENVIRONMENT)$' <<<"$no_otel"; then fail "otel.enabled=false must render no OTEL/SERVICE_VERSION/ENVIRONMENT env"; fi
# The chart owns those names: no extraEnv list may override them.
for var in "${otel_vars[@]}"; do
  expect_refusal "$var through extraEnv" "$var" "${base[@]}" --set "extraEnv[0].name=$var" --set 'extraEnv[0].value=x'
done

# --- optional components (ADR 0007 mcp, ADR 0009 a2a, ADR 0008 analytics, web remote) ---
# Every optional component is OFF by default: a default render is the api alone.
default_render="$(render "${base[@]}")"
for c in mcp a2a analytics-projector analytics-reports frontend; do
  if grep -q "app.kubernetes.io/component: $c\$" <<<"$default_render"; then
    fail "the $c component must not render while its enabled flag is false"
  fi
done

# binary_env_of <main.go...>: the env literals one binary reads.
binary_env_of() {
  local f
  for f in "$@"; do
    grep -hoE '[Gg]etenv\("[A-Z][A-Z0-9_]*"' "$f" || true
  done | sed -E 's/.*"([A-Z0-9_]+)".*/\1/' | sort -u
}
# assert_env_rendered <rendered> <label> <vars...>
assert_env_rendered() {
  local rendered="$1" label="$2"; shift 2
  local var
  for var in "$@"; do
    grep -q "name: $var\$" <<<"$rendered" || fail "$label does not render $var, which its binary reads"
  done
}

# mcp: its own env, never the api ConfigMap, never Kafka (ADR 0007).
mcp_dep="$(render_only mcp-deployment.yaml "${base[@]}" --set mcp.enabled=true)"
grep -q 'app.kubernetes.io/component: mcp' <<<"$mcp_dep" || fail "the mcp Deployment was not rendered with mcp.enabled=true"
grep -q 'command: \["/app/mcp"\]' <<<"$mcp_dep" || fail "the mcp Deployment must run /app/mcp"
if grep -q 'configMapRef:' <<<"$mcp_dep"; then fail "mcp-deployment.yaml must not mount the api ConfigMap"; fi
if grep -Eq 'name: (KAFKA_BROKERS|OUTBOX_[A-Z_]+|[A-Z]+_CONSUMER_GROUP)$' <<<"$mcp_dep"; then
  fail "the mcp Deployment must not get Kafka/relay/consumer env (read-only, never dials Kafka)"
fi
# shellcheck disable=SC2207
mcp_vars=($(binary_env_of "$repo_dir/cmd/mcp/main.go"))
(( ${#mcp_vars[@]} >= 3 )) || fail "found only ${#mcp_vars[@]} env literals in cmd/mcp/main.go; the scan is looking in the wrong place"
assert_env_rendered "$mcp_dep" "the mcp Deployment" "${mcp_vars[@]}" DATABASE_URL MIGRATIONS_DATABASE_URL

# a2a: its own env, never the api ConfigMap, never Kafka (ADR 0009, read-only).
a2a_dep="$(render_only a2a-deployment.yaml "${base[@]}" --set a2a.enabled=true --namespace warehouse-systems)"
grep -q 'app.kubernetes.io/component: a2a' <<<"$a2a_dep" || fail "the a2a Deployment was not rendered with a2a.enabled=true"
grep -q 'command: \["/app/a2a"\]' <<<"$a2a_dep" || fail "the a2a Deployment must run /app/a2a"
if grep -q 'configMapRef:' <<<"$a2a_dep"; then fail "a2a-deployment.yaml must not mount the api ConfigMap"; fi
if grep -Eq 'name: (KAFKA_BROKERS|OUTBOX_[A-Z_]+|[A-Z]+_CONSUMER_GROUP)$' <<<"$a2a_dep"; then
  fail "the a2a Deployment must not get Kafka/relay/consumer env (read-only, never dials Kafka)"
fi
# shellcheck disable=SC2207
a2a_vars=($(binary_env_of "$repo_dir"/cmd/a2a/main.go))
(( ${#a2a_vars[@]} >= 4 )) || fail "found only ${#a2a_vars[@]} env literals in cmd/a2a/main.go; the scan is looking in the wrong place"
assert_env_rendered "$a2a_dep" "the a2a Deployment" "${a2a_vars[@]}" DATABASE_URL MIGRATIONS_DATABASE_URL
# Every "<VAR> is required" boot error of cmd/a2a names a variable the Deployment MUST render
# (regex with digits: A2A_AGENT_URL is not A_AGENT_URL). `|| true`: under set -e a failing
# substitution would abort silently; let the explicit fail below speak.
# shellcheck disable=SC2207
a2a_required=($(grep -hoE '"[A-Z][A-Z0-9_]+ is required' "$repo_dir"/cmd/a2a/*.go --exclude='*_test.go' | sed -E 's/^"([A-Z0-9_]+) is required/\1/' | sort -u || true))
[[ " ${a2a_required[*]} " == *" A2A_AGENT_URL "* ]] || fail "the mandatory-env scan of cmd/a2a did not find A2A_AGENT_URL (found: ${a2a_required[*]:-nothing})"
assert_env_rendered "$a2a_dep" "the a2a Deployment" "${a2a_required[@]}"
# A2A_AGENT_URL defaults to this release's own Service DNS and is overridable.
agent_url="$(env_value "$a2a_dep" A2A_AGENT_URL || true)"
[[ "$agent_url" == "http://$release-a2a.warehouse-systems.svc.cluster.local:8093/" ]] || fail "A2A_AGENT_URL must default to the in-cluster Service DNS on :8093, got '${agent_url:-nothing}'"
overridden="$(render_only a2a-deployment.yaml "${base[@]}" --set a2a.enabled=true --set a2a.agentUrl=http://agents.example.invalid/ti/)"
[[ "$(env_value "$overridden" A2A_AGENT_URL || true)" == "http://agents.example.invalid/ti/" ]] || fail "a2a.agentUrl does not reach A2A_AGENT_URL"
[[ "$(env_value "$a2a_dep" A2A_ADDR || true)" == ":8093" ]] || fail "A2A_ADDR must default to :8093"

# analytics: the projector (writer) and reports (reader) over the analytical DB.
analytics=(--set analytics.enabled=true --set analytics.url=postgres://u@example.invalid:5432/analytics)
projector_dep="$(render_only projector-deployment.yaml "${base[@]}" "${analytics[@]}")"
reports_all="$(render_only reports-deployment.yaml "${base[@]}" "${analytics[@]}")"
grep -q 'command: \["/app/ti-projector"\]' <<<"$projector_dep" || fail "the projector Deployment must run /app/ti-projector"
grep -q 'command: \["/app/ti-reports"\]' <<<"$reports_all" || fail "the reports Deployment must run /app/ti-reports"
grep -q 'kind: Service' <<<"$reports_all" || fail "the reports Service was not rendered with analytics.enabled=true"
if grep -q 'kind: Service' <<<"$projector_dep"; then fail "the projector must not render a Service"; fi
# shellcheck disable=SC2207
projector_vars=($(binary_env_of "$repo_dir"/cmd/ti-projector/main.go))
# shellcheck disable=SC2207
reports_vars=($(binary_env_of "$repo_dir"/cmd/ti-reports/main.go))
assert_env_rendered "$projector_dep" "the projector Deployment" "${projector_vars[@]}" ANALYTICS_DATABASE_URL KAFKA_BROKERS ANALYTICS_CONSUMER_GROUP ADMIN_ADDR
assert_env_rendered "$reports_all" "the reports Deployment" "${reports_vars[@]}" ANALYTICS_DATABASE_URL HTTP_ADDR
[[ "$(env_value "$projector_dep" ANALYTICS_CONSUMER_GROUP)" == "task-interleaving-analytics" ]] || fail "ANALYTICS_CONSUMER_GROUP must be the stable task-interleaving-analytics"
for rendered in "$projector_dep" "$reports_all"; do
  if grep -Eq 'name: (DATABASE_URL|MIGRATIONS_DATABASE_URL)$' <<<"$rendered"; then
    fail "an analytics Deployment must never open the OLTP database"
  fi
done
if grep -q 'name: KAFKA_BROKERS$' <<<"$reports_all"; then fail "the reports Deployment must never dial Kafka"; fi
# The analytical DSN lives in a Secret, never a ConfigMap, and an existingSecret suppresses the chart's own.
analytics_secret="$(render_only analytics-secret.yaml "${base[@]}" "${analytics[@]}")"
grep -q 'ANALYTICS_DATABASE_URL: "postgres://u@example.invalid:5432/analytics"' <<<"$analytics_secret" || fail "analytics.url does not land in the analytics Secret"
if render "${base[@]}" --set analytics.enabled=true --set analytics.existingSecret=an-db | grep -q 'ANALYTICS_DATABASE_URL: "'; then
  fail "an analytics.existingSecret must suppress the chart's analytics Secret"
fi
expect_refusal "analytics without a DSN source" "neither analytics.url nor analytics.existingSecret" "${base[@]}" --set analytics.enabled=true
expect_refusal "analytics without a consumer group" "analytics.consumerGroup" "${base[@]}" "${analytics[@]}" --set analytics.consumerGroup=

# The reports Kong route: /api/task-interleaving/reports -> the reports
# Service, prefix rewritten to /reports, and regex-priority 10 so it outranks
# the api route's /api/task-interleaving prefix (Kong 3.9 answers
# equal-priority regex routes in no fixed order; without the priority the api
# Service answers the console's report calls with 404).
reports_route="$(render_only reports-route.yaml "${base[@]}" "${analytics[@]}" \
  --set analytics.reports.route.enabled=true \
  --set analytics.reports.route.parentRefs[0].name=warehouse-gateway \
  --set analytics.reports.route.parentRefs[0].namespace=kong)"
grep -q "name: $release-analytics-reports$" <<<"$(awk '/^  name:/{print}' <<<"$reports_route")" || fail "the reports HTTPRoute must be named $release-analytics-reports"
grep -q 'value: /api/task-interleaving/reports' <<<"$reports_route" || fail "the reports route must match /api/task-interleaving/reports"
grep -q 'replacePrefixMatch: /reports' <<<"$reports_route" || fail "the reports route must rewrite its prefix to /reports (ti-reports serves /reports/<name>)"
grep -q 'konghq.com/regex-priority: "10"' <<<"$reports_route" || fail 'the reports route must carry konghq.com/regex-priority: "10" to outrank the api prefix'
grep -A3 'backendRefs:' <<<"$reports_route" | grep -q "name: $release-analytics-reports" || fail "the reports route must target the $release-analytics-reports Service"
# Disabled or analytics off: nothing renders at all.
if render "${base[@]}" "${analytics[@]}" | grep -q 'konghq.com/regex-priority'; then
  fail "analytics.reports.route.enabled=false (the default) must render no reports route"
fi
if render "${base[@]}" --set analytics.reports.route.enabled=true | grep -q 'kind: HTTPRoute'; then
  fail "the reports route must not render while analytics.enabled is false"
fi

# The web remote: its own nginx Deployment + ClusterIP Service, no DB/Kafka env,
# and no route in this chart (the Nginx web gateway owns /mfes/task-interleaving/).
frontend_dep="$(render_only frontend-deployment.yaml "${base[@]}" --set frontend.enabled=true)"
frontend_svc="$(render_only frontend-service.yaml "${base[@]}" --set frontend.enabled=true)"
grep -q 'app.kubernetes.io/component: frontend' <<<"$frontend_dep" || fail "the frontend Deployment was not rendered with frontend.enabled=true"
grep -q 'type: ClusterIP' <<<"$frontend_svc" || fail "the frontend Service must stay ClusterIP"
if grep -Eq 'name: (DATABASE_URL|KAFKA_BROKERS)$' <<<"$frontend_dep"; then fail "the frontend Deployment must not get database/Kafka env"; fi

# OpenTelemetry on every component (ADR 0015): each Deployment renders the four
# chart-owned variables, OTEL_SERVICE_NAME is <otel.serviceName>-<component>
# (the default of each binary's own cmd/*/telemetry.go), and the component's
# extraEnv refuses those names.
check_component_otel() {
  local label="$1" rendered="$2" want_name="$3" ext="$4"; shift 4
  local var
  for var in "${otel_vars[@]}"; do
    grep -q "name: $var\$" <<<"$rendered" || fail "the $label Deployment does not render $var"
  done
  [[ "$(env_value "$rendered" OTEL_SERVICE_NAME)" == "$want_name" ]] || fail "the $label OTEL_SERVICE_NAME is not $want_name"
  [[ "$(env_value "$rendered" OTEL_EXPORTER_OTLP_ENDPOINT)" == "otel-collector.observability.svc.cluster.local:4317" ]] || fail "the $label OTEL_EXPORTER_OTLP_ENDPOINT is not the in-cluster Collector"
  [[ "$(env_value "$rendered" ENVIRONMENT)" == "local" ]] || fail "the $label ENVIRONMENT is not local"
  [[ "$(env_value "$rendered" SERVICE_VERSION)" == "local" ]] || fail "the $label SERVICE_VERSION is not the image.tag fallback"
  for var in "${otel_vars[@]}"; do
    expect_refusal "$label $var through extraEnv" "$var" "$@" --set "$ext[0].name=$var" --set "$ext[0].value=x"
  done
}
check_component_otel mcp "$mcp_dep" task-interleaving-mcp mcp.extraEnv "${base[@]}" --set mcp.enabled=true
check_component_otel a2a "$a2a_dep" task-interleaving-a2a a2a.extraEnv "${base[@]}" --set a2a.enabled=true
check_component_otel projector "$projector_dep" task-interleaving-projector analytics.projector.extraEnv "${base[@]}" "${analytics[@]}"
check_component_otel reports "$reports_all" task-interleaving-reports analytics.reports.extraEnv "${base[@]}" "${analytics[@]}"
# The colocated agents pod inherits both binaries' env (it is built from the mcp and a2a Deployments).
agents_dep="$(render_only agents-deployment.yaml "${base[@]}" --set mcp.enabled=true --set a2a.enabled=true --set agents.colocate=true)"
for name in task-interleaving-mcp task-interleaving-a2a; do
  grep -Eq "value: \"?$name\"?\$" <<<"$agents_dep" || fail "the colocated agents Deployment lost OTEL_SERVICE_NAME=$name"
done

# ALL optional components render TOGETHER (ct lint's values file).
together="$(render "${everything[@]}")"
for component in api mcp a2a analytics-projector analytics-reports frontend; do
  grep -q "app.kubernetes.io/component: $component\$" <<<"$together" || fail "the full render lacks the $component component"
done
grep -q 'value: /api/task-interleaving/reports' <<<"$together" || fail "the full render lacks the reports HTTPRoute (ci/all-components-values.yaml enables it)"
if grep -E 'kind: (Ingress|HTTPRoute)' <<<"$together" | grep -q frontend; then
  fail "frontend routing must not live in this chart"
fi

echo "PASS: task-interleaving chart render assertions"
