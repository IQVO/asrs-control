{{- define "asrs-control.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "asrs-control.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/* The read-only agent components (ADR 0005): <fullname>-mcp and <fullname>-a2a. */}}
{{- define "asrs-control.mcpFullname" -}}
{{- printf "%s-mcp" (include "asrs-control.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "asrs-control.a2aFullname" -}}
{{- printf "%s-a2a" (include "asrs-control.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* agents.colocate (warehouse-infra ADR 0012): "true" iff colocate, mcp and a2a are all on; else empty. */}}
{{- define "asrs-control.agentsColocated" -}}
{{- if and (.Values.agents | default dict).colocate .Values.mcp.enabled .Values.a2a.enabled }}true{{ end -}}
{{- end }}

{{- define "asrs-control.agentsFullname" -}}
{{- printf "%s-agents" (include "asrs-control.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
The KongPlugins this chart renders, comma-joined for the konghq.com/plugins annotation of every HTTPRoute; empty
while every kongPlugins block is off, and the routes then carry no annotation.
*/}}
{{- define "asrs-control.kongPluginNames" -}}
{{- $names := list -}}
{{- range $name, $cfg := .Values.kongPlugins -}}
{{- if $cfg.enabled -}}
{{- $names = append $names (printf "%s-%s" (include "asrs-control.fullname" $) $name) -}}
{{- end -}}
{{- end -}}
{{- join "," $names -}}
{{- end -}}

{{- define "asrs-control.selectorLabels" -}}
app.kubernetes.io/name: {{ include "asrs-control.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "asrs-control.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "asrs-control.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "asrs-control.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "asrs-control.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "asrs-control.image" -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) }}
{{- end }}

{{/* service.version: serviceVersion, else the image tag, else appVersion. */}}
{{- define "asrs-control.serviceVersion" -}}
{{- .Values.serviceVersion | default .Values.image.tag | default .Chart.AppVersion }}
{{- end }}

{{- define "asrs-control.databaseSecretName" -}}
{{- default (printf "%s-db" (include "asrs-control.fullname" .)) .Values.database.existingSecret }}
{{- end }}

{{/* Mandatory values: the service runs on real Postgres, Kafka and MQTT only, as one replica. */}}
{{- define "asrs-control.require" -}}
{{- if and (not .Values.database.url) (not .Values.database.existingSecret) }}
{{- fail "database.url or database.existingSecret is required: asrs-control runs on Postgres only" }}
{{- end }}
{{- if not .Values.kafka.brokers }}
{{- fail "kafka.brokers is required: the outbox relay publishes to Kafka" }}
{{- end }}
{{- if not .Values.mqtt.url }}
{{- fail "mqtt.url is required: the PLC link speaks MQTT" }}
{{- end }}
{{- if ne (int .Values.replicaCount) 1 }}
{{- fail "replicaCount must be 1: asrs-control is the single scheduler of each AS/RS (ADR 0002)" }}
{{- end }}
{{- range concat .Values.extraEnv .Values.mcp.extraEnv .Values.a2a.extraEnv }}
{{- if has .name (list "ENVIRONMENT" "SERVICE_VERSION" "OTEL_EXPORTER_OTLP_ENDPOINT" "OTEL_SERVICE_NAME") }}
{{- fail (printf "extraEnv (api, mcp or a2a) must not set %s: the chart renders it from otel.*, environment or serviceVersion" .name) }}
{{- end }}
{{- end }}
{{- if lt (int .Values.terminationGracePeriodSeconds) 15 }}
{{- fail "terminationGracePeriodSeconds must be at least 15 (10 s HTTP drain plus the relay and MQTT shutdown)" }}
{{- end }}
{{- end }}

{{/*
The analytics read side (ADR 0006). analytics.enabled renders it; analytics.colocate (the ADR 0012 pattern of
agents.colocate, warehouse-infra capacity step 3) puts the projector and the reports container in ONE
<release>-analytics pod instead of two Deployments, so the read side costs one pod, not two.
*/}}
{{- define "asrs-control.analyticsEnabled" -}}
{{- if (.Values.analytics | default dict).enabled }}true{{ end -}}
{{- end }}

{{/* "true" iff analytics is enabled AND colocated; else empty. */}}
{{- define "asrs-control.analyticsColocated" -}}
{{- if and (.Values.analytics | default dict).enabled (.Values.analytics | default dict).colocate }}true{{ end -}}
{{- end }}

{{- define "asrs-control.analyticsFullname" -}}
{{- printf "%s-analytics" (include "asrs-control.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "asrs-control.projectorFullname" -}}
{{- printf "%s-projector" (include "asrs-control.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "asrs-control.reportsFullname" -}}
{{- printf "%s-reports" (include "asrs-control.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "asrs-control.analyticsSecretName" -}}
{{- default (printf "%s-analytics-db" (include "asrs-control.fullname" .)) .Values.analytics.database.existingSecret }}
{{- end }}

{{/* The component label the reports Service selects: the shared pod when colocated, else the reports Deployment. */}}
{{- define "asrs-control.reportsComponent" -}}
{{- ternary "analytics" "analytics-reports" (eq (include "asrs-control.analyticsColocated" .) "true") }}
{{- end }}

{{/* Mandatory analytics values: the read side runs on a real analytical Postgres and Kafka only. */}}
{{- define "asrs-control.requireAnalytics" -}}
{{- if and (not .Values.analytics.database.existingSecret) (not .Values.analytics.database.projectorUrl) }}
{{- fail "analytics.database.existingSecret or analytics.database.projectorUrl is required: the projector writes the analytical Postgres" }}
{{- end }}
{{- if not .Values.kafka.brokers }}
{{- fail "kafka.brokers is required: the projector consumes warehouse.asrs-control.analytics" }}
{{- end }}
{{- if and (include "asrs-control.analyticsColocated" .) (or (ne (int .Values.analytics.projector.replicaCount) 1) (ne (int .Values.analytics.reports.replicaCount) 1)) }}
{{- fail "analytics.colocate runs one pod: analytics.projector.replicaCount and analytics.reports.replicaCount must both be 1" }}
{{- end }}
{{- range .Values.extraEnv }}
{{- if has .name (list "ENVIRONMENT" "SERVICE_VERSION" "OTEL_EXPORTER_OTLP_ENDPOINT" "OTEL_SERVICE_NAME") }}
{{- fail (printf "extraEnv must not set %s: the chart renders it from otel.*, environment or serviceVersion" .name) }}
{{- end }}
{{- end }}
{{- end }}
