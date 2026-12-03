{{/*
Expand the name of the chart.
*/}}
{{- define "citadel-stack.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name with a component suffix.
Use as: include "citadel-stack.componentName" (dict "root" . "component" "wiremock")
*/}}
{{- define "citadel-stack.componentName" -}}
{{- printf "%s-%s" .root.Release.Name .component | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels applied to every object.
*/}}
{{- define "citadel-stack.labels" -}}
app.kubernetes.io/part-of: citadel
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
citadel.io/owner: {{ .Values.owner | default "unknown" | quote }}
{{- end }}

{{/*
Selector labels for a component.
Use as: include "citadel-stack.selectorLabels" (dict "root" . "component" "wiremock")
*/}}
{{- define "citadel-stack.selectorLabels" -}}
app.kubernetes.io/name: {{ include "citadel-stack.componentName" . }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
{{- end }}

{{/*
Pod security context. The restricted Pod Security Admission profile needs
runAsNonRoot and the RuntimeDefault seccomp profile.
No image in this chart declares a numeric non-root USER, so every caller passes
the uid and the gid of the account that its image holds.
Use as: include "citadel-stack.podSecurityContext" .Values.wiremock.podSecurityContext
*/}}
{{- define "citadel-stack.podSecurityContext" -}}
runAsNonRoot: true
seccompProfile:
  type: RuntimeDefault
{{- with . }}
{{ toYaml . | trim }}
{{- end }}
{{- end }}

{{/*
Container security context. Requires readOnlyRootFilesystem and drops all capabilities.
*/}}
{{- define "citadel-stack.containerSecurityContext" -}}
readOnlyRootFilesystem: true
allowPrivilegeEscalation: false
capabilities:
  drop:
    - ALL
{{- end }}

{{/*
The capture exchange list, in the comma separated name:mode form that
EVENT_CAPTURE_EXCHANGES takes. SDD section 8.1 defaults the mode to own.
*/}}
{{- define "citadel-stack.captureExchanges" -}}
{{- $entries := list -}}
{{- range .Values.eventCapture.exchanges -}}
{{- $entries = append $entries (printf "%s:%s" .name (.declare | default "own")) -}}
{{- end -}}
{{- join "," $entries -}}
{{- end }}

{{/*
The broker vhost of SDD section 7.2. The chart escapes the vhost with
urlquery, which writes a space as a plus sign. A path keeps a plus sign as it
is, so the chart refuses both characters.
*/}}
{{- define "citadel-stack.vhost" -}}
{{- $vhost := required "rabbitmq.vhost must not be empty" .Values.rabbitmq.vhost -}}
{{- if regexMatch "[ +]" $vhost -}}
{{- fail (printf "rabbitmq.vhost %q must not contain a space or a plus sign" $vhost) -}}
{{- end -}}
{{- $vhost -}}
{{- end }}

{{/*
The prefix of the queue and exchange names that Citadel owns, per SDD
section 7.2. It must equal environment.namePrefix in citadel.yaml.
*/}}
{{- define "citadel-stack.namePrefix" -}}
{{- required "environment.namePrefix must not be empty" .Values.environment.namePrefix -}}
{{- end }}

{{/*
The environment name of the reset guard of SDD section 4.9. The broker marker
and the app-db marker carry it. It must equal environment.name in citadel.yaml.
The default is the release name.
*/}}
{{- define "citadel-stack.environmentName" -}}
{{- default .Release.Name .Values.environment.name -}}
{{- end }}

{{/*
The AMQP URL of the broker. The default vhost keeps the path "/", and any
other vhost travels escaped in the path.
*/}}
{{- define "citadel-stack.amqpURL" -}}
{{- $vhost := include "citadel-stack.vhost" . -}}
{{- $path := "" -}}
{{- if ne $vhost "/" -}}
{{- $path = urlquery $vhost -}}
{{- end -}}
{{- printf "amqp://%s:%s@%s:5672/%s" .Values.rabbitmq.auth.username .Values.rabbitmq.auth.password (include "citadel-stack.componentName" (dict "root" . "component" "rabbitmq")) $path -}}
{{- end }}

{{/*
The Secret and the key that hold the AMQP URL of the sidecars. The chart broker
writes its own Secret. An existing broker needs rabbitmq.existingSecret.
*/}}
{{- define "citadel-stack.amqpSecretName" -}}
{{- if .Values.rabbitmq.enabled -}}
{{- include "citadel-stack.componentName" (dict "root" . "component" "rabbitmq-auth") -}}
{{- else -}}
{{- .Values.rabbitmq.existingSecret | required "rabbitmq.existingSecret is required when rabbitmq.enabled is false" -}}
{{- end -}}
{{- end }}

{{- define "citadel-stack.amqpSecretKey" -}}
{{- if .Values.rabbitmq.enabled -}}
amqp-url
{{- else -}}
{{- .Values.rabbitmq.existingSecretKey | required "rabbitmq.existingSecretKey is required when rabbitmq.enabled is false" -}}
{{- end -}}
{{- end }}

{{/*
The management API root that the hook Job of SDD section 7.4 calls, without a
trailing slash.
*/}}
{{- define "citadel-stack.managementAPI" -}}
{{- if .Values.rabbitmq.enabled -}}
{{- printf "http://%s:15672/api" (include "citadel-stack.componentName" (dict "root" . "component" "rabbitmq")) -}}
{{- else -}}
{{- $url := .Values.rabbitmq.managementUrl | required "rabbitmq.managementUrl is required when rabbitmq.enabled is false and aePolicy.enabled is true" -}}
{{- printf "%s/api" (trimSuffix "/" $url) -}}
{{- end -}}
{{- end }}

{{/*
The Secret and the keys of the management credentials of the hook Job.
Use as: include "citadel-stack.managementSecretRef" (dict "root" . "field" "username")
*/}}
{{- define "citadel-stack.managementSecretRef" -}}
{{- $values := .root.Values.rabbitmq -}}
{{- if $values.enabled -}}
name: {{ include "citadel-stack.componentName" (dict "root" .root "component" "rabbitmq-auth") }}
key: {{ .field }}
{{- else -}}
name: {{ $values.managementSecret | default (include "citadel-stack.amqpSecretName" .root) }}
key: {{ ternary $values.managementUsernameKey $values.managementPasswordKey (eq .field "username") | required (printf "rabbitmq.management%sKey must not be empty" (title .field)) }}
{{- end -}}
{{- end }}

{{/*
Image pull secrets from global values.
*/}}
{{- define "citadel-stack.imagePullSecrets" -}}
{{- with .Values.global.imagePullSecrets -}}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{/*
The Secret name and key of the bearer token of a sidecar. The root, the
component and the auth values arrive in a dict. An existing Secret replaces the
chart Secret.
*/}}
{{- define "citadel-stack.tokenSecretRef" -}}
{{- if .auth.existingSecret -}}
name: {{ .auth.existingSecret }}
key: {{ .auth.existingSecretKey | required "existingSecretKey is required when auth.existingSecret is set" }}
{{- else -}}
name: {{ include "citadel-stack.componentName" (dict "root" .root "component" (printf "%s-token" .component)) }}
key: token
{{- end -}}
{{- end }}
