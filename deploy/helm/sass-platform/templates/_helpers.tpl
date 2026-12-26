{{/* Common helpers for the sass-platform chart. */}}

{{- define "sass-platform.name" -}}
{{- .Chart.Name -}}
{{- end -}}

{{- define "sass-platform.fullname" -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "sass-platform.labels" -}}
app.kubernetes.io/name: {{ include "sass-platform.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: sass-platform
{{- end -}}

{{- define "sass-platform.selectorLabels" -}}
app.kubernetes.io/name: {{ .root.Chart.Name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* Image reference: ghcr.io/poorcode/sass-platform/<component>:<tag>. */}}
{{- define "sass-platform.image" -}}
{{- $tag := .root.Values.image.tag | default .root.Chart.AppVersion -}}
{{- if .tag -}}{{- $tag = .tag -}}{{- end -}}
{{ .root.Values.image.registry }}/{{ .root.Values.image.repository }}/{{ .component }}:{{ $tag }}
{{- end -}}

{{/* Secret name holding app secrets (created by the chart or pre-existing). */}}
{{- define "sass-platform.secretName" -}}
{{- if .Values.secrets.existingSecret -}}
{{- .Values.secrets.existingSecret -}}
{{- else -}}
{{- printf "%s-secrets" (include "sass-platform.fullname" .) -}}
{{- end -}}
{{- end -}}

{{/* Common env for the four Go services (deployment.md §3.2). */}}
{{- define "sass-platform.goCommonEnv" -}}
- name: DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ include "sass-platform.secretName" . }}
      key: DATABASE_URL
- name: REDIS_ADDR
  valueFrom:
    secretKeyRef:
      name: {{ include "sass-platform.secretName" . }}
      key: REDIS_ADDR
- name: REDIS_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "sass-platform.secretName" . }}
      key: REDIS_PASSWORD
      optional: true
- name: X_PLATFORM_SERVICE_TOKEN
  valueFrom:
    secretKeyRef:
      name: {{ include "sass-platform.secretName" . }}
      key: X-Platform-Service-Token
      optional: true
- name: OTEL_EXPORTER_OTLP_ENDPOINT
  value: {{ .Values.config.otelEndpoint | quote }}
- name: OTEL_SAMPLING_RATIO
  value: {{ .Values.config.otelSamplingRatio | quote }}
- name: PROM_METRICS_PORT
  value: {{ .Values.config.metricsPort | quote }}
- name: DEV_SERVER_PPROF
  value: {{ .Values.config.enablePprof | quote }}
{{- end -}}

{{/* Pod-level settings shared by all deployments: non-root, 75s grace. */}}
{{- define "sass-platform.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}

{{- define "sass-platform.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end -}}

{{/* Standard rolling strategy: 25% maxUnavailable / 25% maxSurge (deployment.md §5). */}}
{{- define "sass-platform.rollingUpdate" -}}
type: RollingUpdate
rollingUpdate:
  maxUnavailable: 25%
  maxSurge: 25%
{{- end -}}

{{/* Standard probes for Go services on the main business port. */}}
{{- define "sass-platform.goProbes" -}}
livenessProbe:
  httpGet:
    path: /healthz
    port: http
  initialDelaySeconds: 5
  periodSeconds: 10
  timeoutSeconds: 2
  failureThreshold: 3
readinessProbe:
  httpGet:
    path: /readyz
    port: http
  initialDelaySeconds: 3
  periodSeconds: 5
  timeoutSeconds: 2
  failureThreshold: 3
{{- end -}}
