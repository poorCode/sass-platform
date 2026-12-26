# Monitoring (`deploy/monitoring/`)

Configuration-as-code for the monitoring stack in the `monitoring` namespace
(`docs/operations/deployment.md` §4, `docs/operations/observability.md` §3–§5):

| File | Purpose |
|---|---|
| `prometheus-rules.yaml` | Prometheus alerting rules (observability.md §4 thresholds); every alert carries a `runbook_url` annotation into `docs/operations/runbook.md` |
| `prometheus-scrape.yaml` | Prometheus scrape job for the `*-metrics:6060` Services in `sass-platform` / `sass-platform-staging` |
| `alertmanager.yaml` | Alertmanager routing: critical + warning → on-call IM group webhook (placeholder substituted from the SOPS secret at deploy time) |
| `grafana/data-plane.json` | 数据面 dashboard (gateway: rate, errors, P95, TTFT, streams, Router pool, auth fallbacks) |
| `grafana/metering.json` | 计量 dashboard (stream length, lag, dead letters, XADD failures, spool, reconcile diff) |
| `grafana/control-plane.json` | 控制面 dashboard (console-api/ops-api requests, login failures, session fallbacks, client errors) |
| `grafana/infrastructure.json` | 基础设施 dashboard (PG/Redis availability, pool, Pod readiness, HPA) |
| `otel-collector.yaml` | OTel Collector config: OTLP/gRPC :4317 → Tempo |
| `tempo.yaml` | Grafana Tempo monolithic config (14-day retention) |

## Apply (operator with cluster access)

The monitoring stack itself (Prometheus, Grafana, Alertmanager, Tempo, OTel
Collector) is a cluster prerequisite (ADR-0021); this directory carries only
sass-platform's config.

```bash
# Rules + scrape config
kubectl apply -f deploy/monitoring/prometheus-rules.yaml
kubectl -n monitoring create configmap sass-platform-prometheus-scrape \
  --from-file=sass-platform.yaml=deploy/monitoring/prometheus-scrape.yaml \
  --dry-run=client -o yaml | kubectl apply -f -

# Alertmanager config: the webhook lives in the SOPS secret and is substituted
# at deploy time (Alertmanager does not expand env vars itself).
ALERTMANAGER_WEBHOOK="$(sops -d deploy/secrets/prod.enc.yaml | yq -r '.monitoring.data.ALERTMANAGER_WEBHOOK')" \
  envsubst '${ALERTMANAGER_WEBHOOK}' < deploy/monitoring/alertmanager.yaml \
  | kubectl -n monitoring create secret generic alertmanager-config \
      --from-file=alertmanager.yaml=/dev/stdin --dry-run=client -o yaml \
  | kubectl apply -f -
# Then reload: curl -X POST http://alertmanager.monitoring.svc.cluster.local:9093/-/reload

# OTel Collector + Tempo configs
kubectl -n monitoring create configmap otel-collector-config \
  --from-file=config.yaml=deploy/monitoring/otel-collector.yaml --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring create configmap tempo-config \
  --from-file=tempo.yaml=deploy/monitoring/tempo.yaml --dry-run=client -o yaml | kubectl apply -f -

# Dashboards (Grafana sidecar provisioning reads ConfigMaps labelled grafana_dashboard)
for f in deploy/monitoring/grafana/*.json; do
  name="sass-platform-$(basename "$f" .json)"
  kubectl -n monitoring create configmap "$name" --from-file="$f" \
    --dry-run=client -o yaml \
    | kubectl label --local -f - grafana_dashboard=1 -o yaml \
    | kubectl apply -f -
done
```

The dashboards reference a Prometheus datasource with uid
`sass-platform-prometheus`; create/rename that datasource in Grafana (or
update the `datasource.uid` in the JSON) during provisioning.

## Verification

- `prometheus-rules.yaml`: `promtool check rules` on the extracted
  `sass-platform.rules.yaml` content (the file embeds the rules as a ConfigMap
  string so it can be applied with `kubectl apply -f`).
- Every alert has `runbook_url`; the repo test
  `backend/deploy/deploy_test.go` asserts this and the dashboard JSON validity.
- After deploy: fire a test alert (`amtool alert add ...`) and confirm it
  reaches the on-call IM group (deployment.md §9).
