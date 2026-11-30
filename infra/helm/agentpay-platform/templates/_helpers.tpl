{{- define "agentpay-platform.name" -}}
{{- printf "agentpay-%s" . -}}
{{- end -}}

{{- define "agentpay-platform.selectorLabels" -}}
app.kubernetes.io/name: {{ include "agentpay-platform.name" .component }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
{{- end -}}

{{- define "agentpay-platform.labels" -}}
{{ include "agentpay-platform.selectorLabels" . }}
app.kubernetes.io/component: {{ .component }}
app.kubernetes.io/part-of: agentpay
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
{{- end -}}

{{- define "agentpay-platform.image" -}}
image: {{ printf "%s:%s" .repository .tag | quote }}
imagePullPolicy: {{ .pullPolicy }}
{{- end -}}

{{- define "agentpay-platform.podSpec" -}}
automountServiceAccountToken: false
terminationGracePeriodSeconds: 32
securityContext:
  runAsNonRoot: true
  runAsUser: {{ . }}
  runAsGroup: {{ . }}
  fsGroup: {{ . }}
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{- define "agentpay-platform.containerSpec" -}}
{{ include "agentpay-platform.image" .image }}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: [ALL]
resources:
  {{- toYaml .resources | nindent 2 }}
{{- end -}}

{{- define "agentpay-platform.execProbe" -}}
exec:
  command:
    {{- toYaml .command | nindent 4 }}
periodSeconds: {{ .period }}
timeoutSeconds: 2
failureThreshold: {{ .failures }}
{{- end -}}

{{- define "agentpay-platform.postgresPassword" -}}
secretKeyRef:
  name: {{ .Values.secrets.name }}
  key: POSTGRES_PASSWORD
{{- end -}}
