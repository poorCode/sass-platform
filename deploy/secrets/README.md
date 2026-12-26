# Secrets — SOPS + age (`deploy/secrets/`)

`docs/operations/deployment.md` §3: secrets are encrypted into the repository
per environment (`<env>.enc.yaml`), decrypted in CI and written to Kubernetes
Secrets by Helm (`helm upgrade ... -f <(sops -d ...)`). Images contain no
credentials: `etc/*.yaml` uses `${ENV}` placeholders expanded at startup
(`conf.MustLoad(..., conf.UseEnv())`).

This environment has no `sops`/`age` binaries, so the committed
`staging.enc.yaml` and `prod.enc.yaml` are **plaintext templates** holding
obvious placeholders (`REPLACE_ME_*`). They contain no real secrets and MUST
be encrypted (and the placeholders replaced) by an operator with the age
private keys before the first deployment.

## 1. One-time setup (operator, with `sops` + `age` installed)

1. Generate an age key pair per environment holder:
   `age-keygen -o ~/.config/sops/age/keys.txt` (public key `age1...`).
2. Put the public recipient(s) into `deploy/secrets/.sops.yaml`
   (`creation_rules` for `staging.enc.yaml` / `prod.enc.yaml`, replacing the
   `age1*placeholder*` values). Multiple recipients are comma-separated.
3. Store the private key in the GitHub Environment secrets:
   `STAGING_AGE_KEY` (environment `staging`) and `PROD_AGE_KEY` (environment
   `prod`, with required reviewers). Never commit private keys.
4. Fill the real values in `deploy/secrets/<env>.enc.yaml`, then encrypt:
   `sops -e -i deploy/secrets/staging.enc.yaml` and
   `sops -e -i deploy/secrets/prod.enc.yaml`.
   `.sops.yaml` sets `encrypted_regex: ^(secrets|monitoring|tls|infra)\.data\..+$`,
   so every value under those sections becomes ciphertext while the structure
   stays reviewable.
5. Commit the encrypted files via a PR. Verify with
   `sops -d deploy/secrets/<env>.enc.yaml` (must print plaintext only locally).

## 2. Key inventory (`docs/operations/deployment.md` §3.2)

| Section.key | Used by | Notes |
|---|---|---|
| `secrets.data.DATABASE_URL` | gateway, console-api, usage, ops-api, migrate/seed-catalog Job, opsctl | PG DSN; dedicated instance per env |
| `secrets.data.REDIS_ADDR` | four Go services, opsctl | host:port; dedicated instance per env |
| `secrets.data.REDIS_PASSWORD` | four Go services, opsctl | empty when Redis auth is disabled |
| `secrets.data.X-Platform-Service-Token` | gateway (`Router.ServiceToken`), usage (probe token) | gateway→Router credential; rotate with a dual-value window (Router accepts old+new, platform switches first, Router drops old after observation) |
| `secrets.data.SESSION_SECRET` | console-api (`console-api/etc/console-api.yaml`) | session/CSRF HMAC derivation key (`DeriveCSRF`); distinct from ops |
| `secrets.data.OPS_SESSION_SECRET` | ops-api (`ops-api/etc/ops-api.yaml`) | ops session/CSRF derivation key; must differ from `SESSION_SECRET` |
| `monitoring.data.ALERTMANAGER_WEBHOOK` | Alertmanager (`deploy/monitoring/alertmanager.yaml`) | on-call IM group generic webhook (WeCom/DingTalk/Feishu) |
| `tls.data.TLS_CERT`, `tls.data.TLS_KEY` | TLS Secret `tls.secretName` | only when cert-manager is disabled (manual cert; renew 30 days before expiry) |
| `infra.data.BACKUP_LOCATION`, `BACKUP_ACCESS_KEY`, `BACKUP_SECRET_KEY` | infrastructure backup CronJob (out of chart scope) | PG `pg_dump` / Redis AOF destination |

Non-sensitive configuration lives in `deploy/helm/sass-platform/values-<env>.yaml`
(code-reviewed in the open): `ROUTER_ENDPOINTS`, `CANARY_GATEWAY_ENDPOINTS`,
`CANARY_PROJECTS` (initial `canary:projects` Set name, list is empty),
`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SAMPLING_RATIO` (prod 0.1, staging 1.0),
`PROM_METRICS_PORT=6060`, `DEV_SERVER_PPROF=false`, `COOKIE_DOMAIN`/`SITE_ORIGIN`,
`CONSOLE_API_URL`, `OPS_API_URL`, `RETIRE_NOTICE_DAYS`, support email/link,
domains and TLS secret name.

## 3. Deployment use

```bash
# staging (auto-deploy in .github/workflows/release.yml)
sops -d deploy/secrets/staging.enc.yaml > /tmp/staging.values.yaml
helm upgrade --install sass-platform deploy/helm/sass-platform \
  -n sass-platform-staging -f deploy/helm/sass-platform/values-staging.yaml \
  -f /tmp/staging.values.yaml --set image.tag=<short-sha>
rm -f /tmp/staging.values.yaml

# prod (manual workflow_dispatch + GitHub Environment prod approval, same SHA)
sops -d deploy/secrets/prod.enc.yaml > /tmp/prod.values.yaml
helm upgrade --install sass-platform deploy/helm/sass-platform \
  -n sass-platform -f deploy/helm/sass-platform/values-prod.yaml \
  -f /tmp/prod.values.yaml --set image.tag=<short-sha>
rm -f /tmp/prod.values.yaml
```

Prefer `secrets.existingSecret=<name>` with a pre-created Kubernetes Secret
when the cluster has an external secret store; then the chart's Secret
template is skipped.

The Alertmanager webhook is rendered into the monitoring namespace as a
Kubernetes Secret (`alertmanager-webhook`), see `deploy/monitoring/README.md`;
the manual TLS Secret (when `tls.certManager.enabled=false`) is created with
`kubectl create secret tls <tls.secretName> --cert=... --key=...`.

## 4. Rotation (`docs/operations/deployment.md` §3.3)

- Regular secrets (PG/Redis password, `SESSION_SECRET`, `OPS_SESSION_SECRET`):
  update the value, `sops -e -i` (or `sops -i` for an editable buffer), PR
  review, merge, redeploy → rolling restart reads the new env. Change the
  server side to accept old+new first or schedule a maintenance window.
- `X-Platform-Service-Token`: agree a dual-value window with the Router team,
  switch the platform first, observe, then the Router removes the old value.
- Certificates: cert-manager renews automatically; manual certs are renewed
  ≥30 days before expiry and the Gateway is reloaded (runbook「证书过期」).
- Each rotation is recorded in the release/change ticket.
