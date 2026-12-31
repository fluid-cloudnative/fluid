{{/* vim: set filetype=mustache: */}}
{{/*
Expand the name of the chart.
*/}}
{{- define "fluid.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "fluid.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "fluid.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Common labels
*/}}
{{- define "fluid.labels" -}}
helm.sh/chart: {{ include "fluid.chart" . }}
{{ include "fluid.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Selector labels
*/}}
{{- define "fluid.selectorLabels" -}}
app.kubernetes.io/name: {{ include "fluid.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
Create the name of the service account to use
*/}}
{{- define "fluid.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
    {{ default (include "fluid.fullname" .) .Values.serviceAccount.name }}
{{- else -}}
    {{ default "default" .Values.serviceAccount.name }}
{{- end -}}
{{- end -}}

{{/* assemble images for fluid control-plane images */}}
{{- define "fluid.controlplane.imageTransform" -}}
  {{- $imagePrefix := index . 0 -}}
  {{- $imageName := index . 1 -}}
  {{- $imageTag := index . 2 -}}
  {{- $root := index . 3 -}}

  {{- /* If any value is empty, return an error message */ -}}
  {{- if or (empty $imagePrefix) (empty $imageName) (empty $imageTag) -}}
    {{- fail "Error: imagePrefix, imageName, and imageTag must all be defined and non-empty." -}}
  {{- end -}}

  {{- printf "%s/%s:%s" $imagePrefix $imageName $imageTag -}}
{{- end -}}

{{/* assemble images for runtime images */}}
{{- define "fluid.runtime.imageTransform" -}}
  {{- $imagePrefix := index . 0 -}}
  {{- $imageName := index . 1 -}}
  {{- $imageTag := index . 2 -}}
  {{- $root := index . 3 -}}

  {{- /* If any value is empty, return an error message */ -}}
  {{- if or (empty $imagePrefix) (empty $imageName) (empty $imageTag) -}}
    {{- fail "Error: imagePrefix, imageName, and imageTag must all be defined and non-empty." -}}
  {{- end -}}

  {{- printf "%s/%s:%s" $imagePrefix $imageName $imageTag -}}
{{- end -}}

{{- define "fluid.controlplane.resources" -}}
{{- $ := index . 0 -}}
{{- $resources := index . 1 -}}
{{- if $resources -}}
{{ toYaml $resources }}
{{- end -}}
{{- end -}}

{{- define "fluid.controlplane.affinity" -}}
affinity:
  nodeAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
      - matchExpressions:
        - key: type
          operator: NotIn
          values:
          - virtual-kubelet
{{- end -}}

{{- define "fluid.namespace" -}}
{{- if .Values.namespace -}}
    {{ .Values.namespace }}
{{- else -}}
    {{ .Release.Namespace }}
{{- end -}}
{{- end -}}

{{- define "fluid.helmDriver" -}}
{{- if or (eq .Values.helmDriver "configmap") (eq .Values.helmDriver "secret") -}}
{{ .Values.helmDriver | quote }}
{{- else -}}
{{ fail "helmDriver must be either configmap or secret" }}
{{- end -}}
{{- end -}}

{{- define "fluid.helmDriver.rbacs" -}}
{{- if eq .Values.helmDriver "secret" }}
  - apiGroups:
    - ""
    resources:
    - secrets
    verbs:
    - get
    - list
    - watch
    - create
    - update
    - delete
{{- end -}}
{{- end -}}


{{/*
Check if feature gate DataflowAffinity is enabled in the featureGates.
*/}}
{{- define "fluid.dataflowAffinity.enabled" -}}
{{- $featureGates := splitList "," .Values.fluidapp.featureGates }}
{{- $found := false -}}
{{- range $idx, $featureGate := $featureGates }}
    {{- $featureGateKV := splitList "=" $featureGate }}
    {{- $key :=  trim (index $featureGateKV 0) }}
    {{- $value := trim (index $featureGateKV 1) }}
    {{- if and (eq $key "DataflowAffinity") (eq $value "true") -}}
        {{- $found = true -}}
    {{- end -}}
{{- end -}}
{{- $found -}}
{{- end -}}

{{/* Common syncScheduleInfoNodeExcludeSelector env for all runtime controllers*/}}
{{- define "fluid.controllers.envs.syncScheduleInfoNodeExcludeSelector" -}}
{{- if .Values.runtime.syncScheduleInfoNodeExcludeSelector }}
- name: FLUID_SCHEDULE_INFO_EXCLUDE_NODE_SELECTOR
  value: {{ .Values.runtime.syncScheduleInfoNodeExcludeSelector | quote }}
{{- end }}
{{- end -}}


{{/* Shared security settings for webhook and controller Pods. */}}
{{- define "fluid.controlplane.podSecurityContext" -}}
securityContext:
  fsGroup: 65532
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{- define "fluid.controlplane.containerSecurityContext" -}}
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
{{- end -}}

{{/* Helm and generated values must use writable storage under a read-only root. */}}
{{- define "fluid.controllers.envs.writableDirectories" -}}
- name: TMPDIR
  value: /tmp
- name: HOME
  value: /tmp/fluid-home
- name: HELM_CACHE_HOME
  value: /tmp/fluid-home/.cache/helm
- name: HELM_CONFIG_HOME
  value: /tmp/fluid-home/.config/helm
- name: HELM_DATA_HOME
  value: /tmp/fluid-home/.local/share/helm
{{- end -}}

{{- define "fluid.controlplane.tmpVolumeMount" -}}
- name: tmp
  mountPath: /tmp
{{- end -}}

{{- define "fluid.controlplane.tmpVolume" -}}
- name: tmp
  emptyDir: {}
{{- end -}}

{{/*
Return a cluster-scoped RBAC name. Empty prefix preserves the chart's
historical names; setting a prefix opts into per-release names.
*/}}
{{- define "fluid.clusterRBACName" -}}
{{- $rbac := .root.Values.rbac | default dict -}}
{{- $prefix := default "" $rbac.clusterScopedNamePrefix -}}
{{- if $prefix -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $prefix) -}}
{{- fail (printf "rbac.clusterScopedNamePrefix %q must be a DNS-1123 label (lowercase letters, digits, and hyphens; start and end with an alphanumeric character)" $prefix) -}}
{{- end -}}
{{- $name := printf "%s-%s" $prefix .name -}}
{{- if gt (len $name) 253 -}}
{{- fail (printf "rbac.clusterScopedNamePrefix is too long: combined RBAC name %q exceeds the Kubernetes 253-character DNS subdomain limit" $name) -}}
{{- end -}}
{{- range $label := splitList "." $name -}}
{{- if gt (len $label) 63 -}}
{{- fail (printf "rbac.clusterScopedNamePrefix produces a combined RBAC name %q with a DNS label longer than 63 characters" $name) -}}
{{- end -}}
{{- end -}}
{{- $name -}}
{{- else -}}
{{- .name -}}
{{- end -}}
{{- end -}}
