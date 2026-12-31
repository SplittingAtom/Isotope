{{/* The labels every object carries. */}}
{{- define "isotope.labels" -}}
app.kubernetes.io/part-of: isotope
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}

{{/* A certificate that signs itself, as the data of a Secret. Takes the namespace, the Secret's
name and the names it is for. The one that is there is kept, or each upgrade would replace it. */}}
{{- define "isotope.certificate" -}}
{{- $is := lookup "v1" "Secret" .namespace .name -}}
{{- if and $is (index (default dict $is.data) "tls.crt") (index (default dict $is.data) "tls.key") -}}
tls.crt: {{ index $is.data "tls.crt" }}
tls.key: {{ index $is.data "tls.key" }}
{{- else -}}
{{- $new := genSelfSignedCert (first .hosts) nil .hosts 3650 -}}
tls.crt: {{ $new.Cert | b64enc }}
tls.key: {{ $new.Key | b64enc }}
{{- end -}}
{{- end }}

{{/* What the Deployments have in common. Takes root, name, values, args, env, ports, mounts, volumes. */}}
{{- define "isotope.deployment" -}}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: isotope-{{ .name }}
  namespace: {{ .root.Release.Namespace }}
  labels:
    app.kubernetes.io/name: isotope-{{ .name }}
    {{- include "isotope.labels" .root | nindent 4 }}
spec:
  replicas: {{ .values.replicas }}
  selector:
    matchLabels: {app.kubernetes.io/name: isotope-{{ .name }}}
  strategy:
    rollingUpdate: {maxUnavailable: 0, maxSurge: 1}
  template:
    metadata:
      labels:
        app.kubernetes.io/name: isotope-{{ .name }}
        {{- include "isotope.labels" .root | nindent 8 }}
      {{- with .annotations }}
      annotations: {{- toYaml . | nindent 8 }}
      {{- end }}
    spec:
      serviceAccountName: isotope-{{ .name }}
      automountServiceAccountToken: {{ not (has .name (list "mcp" "console")) }}
      {{- with .root.Values.imagePullSecrets }}
      imagePullSecrets: {{- toYaml . | nindent 8 }}
      {{- end }}
      securityContext:
        runAsNonRoot: true
        seccompProfile: {type: RuntimeDefault}
      topologySpreadConstraints:
        - maxSkew: 1
          topologyKey: kubernetes.io/hostname
          whenUnsatisfiable: ScheduleAnyway
          labelSelector:
            matchLabels: {app.kubernetes.io/name: isotope-{{ .name }}}
      containers:
        - name: {{ .name }}
          image: {{ .root.Values.image.registry }}/isotope-{{ .name }}:{{ .root.Values.image.tag | default .root.Chart.AppVersion }}
          imagePullPolicy: {{ .root.Values.image.pullPolicy }}
          {{- with .args }}
          args: {{- toYaml . | nindent 12 }}
          {{- end }}
          env:
            - name: POD_NAMESPACE
              valueFrom: {fieldRef: {fieldPath: metadata.namespace}}
            {{- with .env }}
            {{- toYaml . | nindent 12 }}
            {{- end }}
          ports: {{- toYaml .ports | nindent 12 }}
          # The controller serves nothing until the operator has made the history database.
          startupProbe:
            httpGet: {path: /healthz, port: http}
            periodSeconds: 3
            failureThreshold: 200
          livenessProbe:
            httpGet: {path: /healthz, port: http}
          readinessProbe:
            httpGet: {path: /readyz, port: http}
            periodSeconds: 5
          # Requests still arrive for a moment after a pod is told to stop, until every node and the
          # ingress know. Without this wait they fail, on every upgrade.
          lifecycle:
            preStop:
              sleep: {seconds: 5}
          resources: {{- toYaml .values.resources | nindent 12 }}
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
          {{- with .mounts }}
          volumeMounts: {{- toYaml . | nindent 12 }}
          {{- end }}
      {{- with .volumes }}
      volumes: {{- toYaml . | nindent 8 }}
      {{- end }}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: isotope-{{ .name }}
  namespace: {{ .root.Release.Namespace }}
  labels: {{- include "isotope.labels" .root | nindent 4 }}
{{- if gt (int .values.replicas) 1 }}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: isotope-{{ .name }}
  namespace: {{ .root.Release.Namespace }}
  labels: {{- include "isotope.labels" .root | nindent 4 }}
spec:
  maxUnavailable: 1
  selector:
    matchLabels: {app.kubernetes.io/name: isotope-{{ .name }}}
{{- end }}
{{- end }}

{{- define "isotope.service" -}}
apiVersion: v1
kind: Service
metadata:
  name: isotope-{{ .name }}
  namespace: {{ .root.Release.Namespace }}
  labels: {{- include "isotope.labels" .root | nindent 4 }}
spec:
  selector: {app.kubernetes.io/name: isotope-{{ .name }}}
  ports: [{name: {{ .port }}, port: {{ .number }}, targetPort: {{ .port }}}]
{{- end }}

{{/* The namespace and version of a CloudNativePG that is not from this release, or nothing. */}}
{{- define "isotope.operator" -}}
{{- $found := dict }}
{{- range (lookup "apps/v1" "Deployment" "" "").items }}
{{- $ours := eq (index (default dict .metadata.annotations) "meta.helm.sh/release-name" | default "") $.Release.Name }}
{{- $ours = and $ours (eq (index .metadata.annotations "meta.helm.sh/release-namespace" | default "") $.Release.Namespace) }}
{{- $deployment := . }}
{{- if eq (index (default dict .metadata.labels) "app.kubernetes.io/name" | default "") "cloudnative-pg" }}
{{- range .spec.template.spec.containers }}
{{- if and (not $ours) (regexMatch "/cloudnative-pg(@|:|$)" .image) }}
{{- $_ := set $found "namespace" $deployment.metadata.namespace }}
{{- $_ := set $found "version" (regexFind "[0-9]+\\.[0-9]+\\.[0-9]+" (last (splitList "/" .image))) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- toYaml $found }}
{{- end }}

{{/* Where the CloudNativePG that runs the databases is. */}}
{{- define "isotope.operatorNamespace" -}}
{{- $found := include "isotope.operator" . | fromYaml -}}
{{- $given := (index .Values "cloudnative-pg").namespaceOverride -}}
{{- $found.namespace | default $given | default (index .Values "plugin-barman-cloud").namespaceOverride | default .Release.Namespace -}}
{{- end }}
