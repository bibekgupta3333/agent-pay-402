{{- define "agentpay.name" -}}
{{- if eq . "demo-merchant" -}}
demo-merchant
{{- else -}}
{{ printf "agentpay-%s" . }}
{{- end -}}
{{- end -}}

{{- define "agentpay.selectorLabels" -}}
app.kubernetes.io/name: agentpay
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{- define "agentpay.labels" -}}
{{ include "agentpay.selectorLabels" . }}
app.kubernetes.io/part-of: agentpay
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
{{- end -}}

{{- define "agentpay.image" -}}
{{- $prefix := "" -}}
{{- with .root.Values.image.registry -}}
{{- $prefix = printf "%s/" . -}}
{{- end -}}
{{- printf "%sagentpay-%s:%s" $prefix .binary (default .root.Chart.AppVersion .root.Values.image.tag) -}}
{{- end -}}

{{- define "agentpay.podSpec" -}}
automountServiceAccountToken: false
terminationGracePeriodSeconds: 32
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  fsGroup: 65532
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{- define "agentpay.containerSpec" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: [ALL]
resources:
  {{- toYaml . | nindent 2 }}
{{- end -}}

{{- define "agentpay.probes" -}}
livenessProbe:
  httpGet:
    path: {{ .live }}
    port: http
  periodSeconds: 10
  failureThreshold: 3
readinessProbe:
  httpGet:
    path: {{ .ready }}
    port: http
  periodSeconds: 5
  timeoutSeconds: 3
  failureThreshold: 2
{{- end -}}

{{- define "agentpay.secretEnv" -}}
{{- $name := .root.Values.secrets.name -}}
{{- range .keys }}
- name: {{ . }}
  valueFrom:
    secretKeyRef:
      name: {{ $name }}
      key: {{ . }}
{{- end }}
{{- end -}}

{{- define "agentpay.backendSecrets" -}}
{{- include "agentpay.secretEnv" (dict "root" . "keys" (list "DATABASE_URL" "AGENTPAY_ADMIN_TOKEN" "AGENTPAY_MASTER_KEY")) -}}
{{- end -}}

{{- define "agentpay.deployment" -}}
{{- $root := .root -}}
{{- $binary := ternary "agentpayd" .component (hasKey . "mode") -}}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ include "agentpay.name" .component }}
  labels:
    {{- include "agentpay.labels" . | nindent 4 }}
spec:
  replicas: {{ .settings.replicas }}
  strategy:
    {{- if eq .component "worker" }}
    type: Recreate
    {{- else }}
    type: RollingUpdate
    rollingUpdate:
      maxSurge: 1
      maxUnavailable: 0
    {{- end }}
  selector:
    matchLabels:
      {{- include "agentpay.selectorLabels" . | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "agentpay.labels" . | nindent 8 }}
      {{- if .mode }}
      annotations:
        checksum/config: {{ include (print $root.Template.BasePath "/configmap.yaml") $root | sha256sum }}
      {{- end }}
    spec:
      {{- include "agentpay.podSpec" . | nindent 6 }}
      containers:
        - name: {{ .component }}
          image: {{ include "agentpay.image" (dict "root" $root "binary" $binary) | quote }}
          imagePullPolicy: {{ $root.Values.image.pullPolicy }}
          {{- include "agentpay.containerSpec" .settings.resources | nindent 10 }}
          {{- if .mode }}
          args: [{{ .mode | quote }}]
          envFrom:
            - configMapRef:
                name: {{ include "agentpay.name" "config" }}
          env:
            {{- include "agentpay.backendSecrets" $root | nindent 12 }}
          {{- else if .env }}
          env:
            {{- range $name, $value := .env }}
            - name: {{ $name }}
              value: {{ $value | quote }}
            {{- end }}
          {{- end }}
          {{- with .port }}
          ports:
            - name: http
              containerPort: {{ . }}
          {{- end }}
          {{- with .probes }}
          {{- include "agentpay.probes" . | nindent 10 }}
          {{- end }}
          {{- if eq .component "web" }}
          volumeMounts:
            - {name: tmp, mountPath: /tmp}
            - name: next-cache
              mountPath: {{ .settings.cachePath | quote }}
      volumes:
        - {name: tmp, emptyDir: {}}
        - {name: next-cache, emptyDir: {}}
          {{- end }}
{{- end -}}

{{- define "agentpay.service" -}}
apiVersion: v1
kind: Service
metadata:
  name: {{ include "agentpay.name" .component }}
  labels:
    {{- include "agentpay.labels" . | nindent 4 }}
spec:
  type: ClusterIP
  selector:
    {{- include "agentpay.selectorLabels" . | nindent 4 }}
  ports:
    - name: http
      port: {{ .port }}
      targetPort: http
{{- end -}}
