{{/*
The two containers of the analytics read side (ADR 0006), the single source of each: analytics-deployment.yaml
puts them in two Deployments, or in ONE pod when analytics.colocate is on (warehouse-infra ADR 0012 pattern).
The binaries, image, env, probes and resources are the same either way; container port names stay distinct
(`admin`, `http`), so a Service's named targetPort resolves in both modes.
*/}}

{{/* cmd/asrs-projector: the ONLY writer of the analytical database. Never the OLTP DATABASE_URL, never the api
ConfigMap; reads only warehouse.asrs-control.analytics (ADR 0006). */}}
{{- define "asrs-control.analytics.projectorContainer" -}}
- name: projector
  securityContext:
    {{- toYaml .Values.securityContext | nindent 4 }}
  image: {{ include "asrs-control.image" . | quote }}
  imagePullPolicy: {{ .Values.image.pullPolicy }}
  command: ["/app/asrs-projector"]
  ports:
    - name: admin
      containerPort: {{ .Values.analytics.projector.adminPort }}
      protocol: TCP
  env:
    - name: ADMIN_ADDR
      value: {{ .Values.analytics.projector.adminAddr | quote }}
    - name: KAFKA_BROKERS
      value: {{ .Values.kafka.brokers | quote }}
    # The FIXED consumer group: a stable id lets a rescheduled pod resume from its committed offsets; a
    # brand-new group rebuilds the model from the earliest retained offset.
    - name: ANALYTICS_CONSUMER_GROUP
      value: {{ .Values.analytics.projector.consumerGroup | quote }}
    - name: LOG_LEVEL
      value: {{ .Values.analytics.logLevel | quote }}
    - name: SERVICE_VERSION
      value: {{ include "asrs-control.serviceVersion" . | quote }}
    - name: ENVIRONMENT
      value: {{ .Values.environment | quote }}
    {{- if .Values.otel.enabled }}
    - name: OTEL_EXPORTER_OTLP_ENDPOINT
      value: {{ .Values.otel.endpoint | quote }}
    - name: OTEL_SERVICE_NAME
      value: {{ printf "%s-projector" .Values.otel.serviceName | quote }}
    {{- end }}
    - name: ANALYTICS_DATABASE_URL
      valueFrom:
        secretKeyRef:
          name: {{ include "asrs-control.analyticsSecretName" . }}
          key: ANALYTICS_DATABASE_URL
  startupProbe:
    httpGet:
      path: /healthz
      port: admin
    periodSeconds: 2
    failureThreshold: 30
  livenessProbe:
    httpGet:
      path: /healthz
      port: admin
    initialDelaySeconds: 5
    periodSeconds: 10
  readinessProbe:
    # /readyz flips to 503 as the first step of the shutdown and while the analytical database does not answer.
    httpGet:
      path: /readyz
      port: admin
    initialDelaySeconds: 3
    periodSeconds: 5
  resources:
    {{- toYaml .Values.analytics.projector.resources | nindent 4 }}
{{- end }}

{{/* cmd/asrs-reports: read-only GET /reports/... over the analytical database through the READER DSN (the
binary's ANALYTICS_DATABASE_URL fallback is for single-role local runs and is deliberately not rendered); no
Kafka, no OLTP DATABASE_URL. */}}
{{- define "asrs-control.analytics.reportsContainer" -}}
- name: reports
  securityContext:
    {{- toYaml .Values.securityContext | nindent 4 }}
  image: {{ include "asrs-control.image" . | quote }}
  imagePullPolicy: {{ .Values.image.pullPolicy }}
  command: ["/app/asrs-reports"]
  ports:
    - name: http
      containerPort: {{ .Values.analytics.reports.service.targetPort }}
      protocol: TCP
  env:
    - name: HTTP_ADDR
      value: {{ .Values.analytics.reports.httpAddr | quote }}
    - name: LOG_LEVEL
      value: {{ .Values.analytics.logLevel | quote }}
    - name: SERVICE_VERSION
      value: {{ include "asrs-control.serviceVersion" . | quote }}
    - name: ENVIRONMENT
      value: {{ .Values.environment | quote }}
    {{- if .Values.otel.enabled }}
    - name: OTEL_EXPORTER_OTLP_ENDPOINT
      value: {{ .Values.otel.endpoint | quote }}
    - name: OTEL_SERVICE_NAME
      value: {{ printf "%s-reports" .Values.otel.serviceName | quote }}
    {{- end }}
    - name: ANALYTICS_READER_DATABASE_URL
      valueFrom:
        secretKeyRef:
          name: {{ include "asrs-control.analyticsSecretName" . }}
          key: ANALYTICS_READER_DATABASE_URL
  startupProbe:
    httpGet:
      path: /healthz
      port: http
    periodSeconds: 2
    failureThreshold: 30
  livenessProbe:
    httpGet:
      path: /healthz
      port: http
    initialDelaySeconds: 5
    periodSeconds: 10
  readinessProbe:
    httpGet:
      path: /readyz
      port: http
    initialDelaySeconds: 3
    periodSeconds: 5
  resources:
    {{- toYaml .Values.analytics.reports.resources | nindent 4 }}
{{- end }}

{{/* The pod spec shared by both layouts; the caller supplies the list of containers (already indented). */}}
{{- define "asrs-control.analytics.podSpec" -}}
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
serviceAccountName: {{ include "asrs-control.serviceAccountName" . }}
securityContext:
  {{- toYaml .Values.podSecurityContext | nindent 2 }}
terminationGracePeriodSeconds: {{ .Values.terminationGracePeriodSeconds }}
{{- with .Values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.affinity }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.tolerations }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}
