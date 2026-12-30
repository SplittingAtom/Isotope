{{/* The labels every object carries. */}}
{{- define "isotope.labels" -}}
app.kubernetes.io/part-of: isotope
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
