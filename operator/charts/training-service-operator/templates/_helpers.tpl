{{- define "training-service-operator.labels" -}}
app.kubernetes.io/name: training-service-operator
app.kubernetes.io/managed-by: {{ .Release.Service }}
platform.opendatahub.io/part-of: training-service
{{- end -}}
{{- define "training-service-operator.rbacName" -}}
{{- printf "training-service-operator-%s" .Release.Namespace -}}
{{- end -}}
