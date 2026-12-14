{{/* Chart name, truncated to fit Kubernetes name limits. */}}
{{- define "eval-operator.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Full name: release name plus chart name, unless the release name already contains it. */}}
{{- define "eval-operator.fullname" -}}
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

{{- define "eval-operator.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "eval-operator.labels" -}}
helm.sh/chart: {{ include "eval-operator.chart" . }}
{{ include "eval-operator.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "eval-operator.selectorLabels" -}}
app.kubernetes.io/name: {{ include "eval-operator.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "eval-operator.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "eval-operator.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "eval-operator.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}

{{- define "eval-operator.workerImage" -}}
{{- printf "%s:%s" .Values.worker.image.repository (default .Chart.AppVersion .Values.worker.image.tag) }}
{{- end }}

{{- define "eval-operator.fakeModelName" -}}
{{- printf "%s-fake-model" (include "eval-operator.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "eval-operator.apiKeySecretName" -}}
{{- default (printf "%s-model-api-key" (include "eval-operator.fullname" .)) .Values.evalRun.model.apiKey.existingSecret }}
{{- end }}
