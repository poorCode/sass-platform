# sass-platform Helm chart

Single chart for the sass-platform deployment set (`docs/operations/deployment.md`,
ADR-0021): five Deployments (`gateway`, `console-api`, `usage`, `ops-api`,
`web`), the `migrate` pre-upgrade hook Job, the `seed-catalog` post-upgrade
hook Job, and the Higress Gateway API entry layer.

## Layout

- `values.yaml` — defaults + full secret inventory documentation.
- `values-staging.yaml` — namespace `sass-platform-staging`, 1 replica each,
  HPA/PDB off, 100% trace sampling, cert-manager staging issuer, placeholder
  domains.
- `values-prod.yaml` — namespace `sass-platform`, 2 replicas for
  gateway/console-api/web, HPA (gateway 2–6, console-api 2–4, web 2–4, CPU
  70%), PDB `minAvailable: 1`, 10% trace sampling, placeholder domains.
- `templates/gateway/` — `deployment.yaml` (stable gateway), `service.yaml`
  (`gateway`, `gateway-metrics`), `canary.yaml` (`gateway-canary` Deployment +
  Services, rendered when `canary.enabled`), `gateway-api.yaml` (public
  Gateway `sass-platform-gw`: `api.<domain>` path allowlist with
  `timeouts.request: 35m` and no retry, `console.<domain>` → `web`, HTTP 80 →
  301; internal Gateway `sass-platform-internal-gw`: `ops.<domain>` → `web`
  `/ops`; **no `ops.<domain>` listener on the public Gateway**), and
  `certificate.yaml` (cert-manager `Certificate`, rendered when
  `tls.certManager.enabled`).
- `templates/console-api/`, `templates/usage/`, `templates/ops-api/`,
  `templates/web/` — Deployments with probes, `terminationGracePeriodSeconds:
  75`, rolling 25%/25%, §5 resources, env from Secret + values.
- `templates/services.yaml` — cluster-internal Services + `*-metrics:6060`
  Services (only the monitoring namespace is allowed to scrape them).
- `templates/hpa.yaml`, `templates/pdb.yaml`, `templates/networkpolicy.yaml`.
- `templates/jobs.yaml` — `migrate` (pre-install/pre-upgrade, advisory lock via
  golang-migrate, `/app/migrate migrate` from the console-api image) and
  `seed-catalog` (post-install/post-upgrade, `/app/migrate seed-catalog`).
- `templates/secret-secrets.yaml` — renders the K8s Secret from
  `secrets.data` (the SOPS-decrypted fragment); skipped when
  `secrets.existingSecret` is set.

## Validate / render locally

```bash
helm lint deploy/helm/sass-platform -f deploy/helm/sass-platform/values-staging.yaml
helm lint deploy/helm/sass-platform -f deploy/helm/sass-platform/values-prod.yaml
helm template sass-platform deploy/helm/sass-platform -n sass-platform-staging \
  -f deploy/helm/sass-platform/values-staging.yaml
helm template sass-platform deploy/helm/sass-platform -n sass-platform \
  -f deploy/helm/sass-platform/values-prod.yaml
# canary rollout variant
helm template sass-platform deploy/helm/sass-platform -n sass-platform \
  -f deploy/helm/sass-platform/values-prod.yaml \
  --set canary.enabled=true --set canary.image.tag=<new-short-sha>
```

`make helm-lint` wraps lint + template for both environments. The Go test
`backend/deploy/deploy_test.go` runs `helm lint`/`helm template` and asserts
the manifest invariants (CI installs Helm v4.3.3).

## Deploy

Secrets are decrypted from `deploy/secrets/<env>.enc.yaml` (SOPS + age, see
`deploy/secrets/README.md`):

```bash
sops -d deploy/secrets/prod.enc.yaml > /tmp/prod.values.yaml
helm upgrade --install sass-platform deploy/helm/sass-platform \
  -n sass-platform -f deploy/helm/sass-platform/values-prod.yaml \
  -f /tmp/prod.values.yaml --set image.tag=<short-sha>
rm -f /tmp/prod.values.yaml
```

`.github/workflows/release.yml` runs exactly this for staging (auto) and prod
(`workflow_dispatch` through the `prod` GitHub Environment required reviewers;
same SHA, no rebuild; rollback = rerun the previous SHA or `helm rollback`).

## Canary (`deployment.md` §6.2)

1. `helm upgrade ... --set canary.enabled=true --set canary.image.tag=<new-sha>`
   creates `gateway-canary` (same config, `CANARY_MODE=true`) and points the
   stable gateway's `CANARY_GATEWAY_ENDPOINTS` at `http://gateway-canary:8080`.
2. `opsctl canary add <project_id>` (Redis Set `canary:projects`) routes that
   Project's requests from the stable gateway to the canary with
   `X-Canary-Hop: 1`; the canary runs the full pipeline and never forwards.
3. Observe 15–30 min (error rate, P95, TTFT, upstream errors, metering backlog)
   via the data-plane / metering dashboards.
4. Promote: `helm upgrade` the main gateway to the same SHA, then
   `--set canary.enabled=false` and clear the set
   (`opsctl canary remove <id>` / `DEL canary:projects`).
5. Rollback: clear the set and/or redeploy the canary with the previous SHA;
   the stable gateway is unaffected.

## Prerequisites (cluster-wide, not created by this chart)

Higress with the Gateway API CRDs (`gateway.networking.k8s.io/v1`) and
GatewayClass `higress-gateway`; cert-manager or manual TLS Secret; the
`monitoring` namespace (Prometheus/Grafana/Alertmanager/Tempo/OTel Collector,
see `deploy/monitoring/`); an ingress namespace for Higress (NetworkPolicy
`networkPolicy.ingressNamespace`); GHCR pull access for the private images
(`image.pullSecrets`); the SOPS age key in the GitHub Environment secrets.

## NetworkPolicy egress

`templates/networkpolicy.yaml` selects every workload pod (`gateway`,
`console-api`, `usage`, `ops-api`, `web`, and `gateway-canary` when
`canary.enabled` — ingress from the stable gateway pods only). The Go services
reach PG / Redis / Router through `networkPolicy.egress.allowedCIDRs`; the
default `values.yaml` allows `0.0.0.0/0`, while `values-staging.yaml` and
`values-prod.yaml` narrow it to private ranges (`10.0.0.0/8`, `172.16.0.0/12`,
`192.168.0.0/16`) as placeholders — replace them with the environment's actual
managed PG/Redis/Router CIDRs before the first deploy (never `0.0.0.0/0` in
staging/prod).
