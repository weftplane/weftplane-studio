{{/* Standard Helm helpers for the weftplane-studio chart. */}}

{{- define "weftplane-studio.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end }}

{{- define "weftplane-studio.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{ include "weftplane-studio.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "weftplane-studio.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
weftplane.io/studio: "true"
{{- end }}

{{- /* Validate a strict CIDR string: <ipv4|ipv6>/<prefix> with no
whitespace and no zone suffix. IPv4 octets are decimal 0-255 (no leading
zeros), prefix 0-32; IPv6 groups are 1-4 hex digits with at most one '::'
(8 groups without '::', fewer than 8 with '::'), prefix 0-128. Catch-all
(prefix length 0 for either family, e.g. 0.0.0.0/0, 10.0.0.0/0, ::/0) is
refused unless .allowCatchAll is true; .flag names the opt-in value.
Arguments: dict "cidr" "field" "allowCatchAll" "flag". Emits nothing. */}}
{{- define "weftplane-studio.validateCIDR" -}}
{{- $cidr := .cidr -}}
{{- $field := .field -}}
{{- if not (kindIs "string" $cidr) -}}
{{- fail (printf "%s must be a CIDR string (<ip>/<prefix>)" $field) -}}
{{- end -}}
{{- if or (ne (trim $cidr) $cidr) (regexMatch "\\s" $cidr) -}}
{{- fail (printf "%s must not contain whitespace: %q" $field $cidr) -}}
{{- end -}}
{{- $parts := splitList "/" $cidr -}}
{{- if ne (len $parts) 2 -}}
{{- fail (printf "%s must be a valid CIDR (<ip>/<prefix>): %q" $field $cidr) -}}
{{- end -}}
{{- $addr := index $parts 0 -}}
{{- $prefixStr := index $parts 1 -}}
{{- if not (regexMatch "^(0|[1-9][0-9]{0,2})$" $prefixStr) -}}
{{- fail (printf "%s has an invalid CIDR prefix %q (decimal prefix length, no leading zeros): %q" $field $prefixStr $cidr) -}}
{{- end -}}
{{- $prefix := atoi $prefixStr -}}
{{- if contains ":" $addr -}}
{{- /* IPv6: hex groups, at most one '::', no embedded IPv4, no zone. */ -}}
{{- if not (regexMatch "^[0-9a-fA-F:]+$" $addr) -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (hex groups, 1-4 digits): %q" $field $cidr) -}}
{{- end -}}
{{- if or (contains ":::" $addr) (gt (len (splitList "::" $addr)) 2) -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (at most one '::'): %q" $field $cidr) -}}
{{- end -}}
{{- $groups := 0 -}}
{{- if contains "::" $addr -}}
{{- $halves := splitList "::" $addr -}}
{{- $left := index $halves 0 -}}
{{- $right := index $halves 1 -}}
{{- if $left -}}
{{- range $g := splitList ":" $left -}}
{{- if not (regexMatch "^[0-9a-fA-F]{1,4}$" $g) -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (bad group %q): %q" $field $g $cidr) -}}
{{- end -}}
{{- $groups = add $groups 1 -}}
{{- end -}}
{{- end -}}
{{- if $right -}}
{{- range $g := splitList ":" $right -}}
{{- if not (regexMatch "^[0-9a-fA-F]{1,4}$" $g) -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (bad group %q): %q" $field $g $cidr) -}}
{{- end -}}
{{- $groups = add $groups 1 -}}
{{- end -}}
{{- end -}}
{{- if ge $groups 8 -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (with '::' fewer than 8 groups; got %d): %q" $field $groups $cidr) -}}
{{- end -}}
{{- else -}}
{{- $segs := splitList ":" $addr -}}
{{- if ne (len $segs) 8 -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (exactly 8 groups without '::'): %q" $field $cidr) -}}
{{- end -}}
{{- range $g := $segs -}}
{{- if not (regexMatch "^[0-9a-fA-F]{1,4}$" $g) -}}
{{- fail (printf "%s must be a valid IPv6 CIDR (bad group %q): %q" $field $g $cidr) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if gt $prefix 128 -}}
{{- fail (printf "%s IPv6 CIDR prefix must be 0-128: %q" $field $cidr) -}}
{{- end -}}
{{- else -}}
{{- /* IPv4: exactly four decimal octets 0-255, no leading zeros. */ -}}
{{- $octets := splitList "." $addr -}}
{{- if ne (len $octets) 4 -}}
{{- fail (printf "%s must be a valid IPv4 CIDR (four octets): %q" $field $cidr) -}}
{{- end -}}
{{- range $o := $octets -}}
{{- if not (regexMatch "^(0|[1-9][0-9]{0,2})$" $o) -}}
{{- fail (printf "%s must be a valid IPv4 CIDR (bad octet %q): %q" $field $o $cidr) -}}
{{- end -}}
{{- if gt (atoi $o) 255 -}}
{{- fail (printf "%s must be a valid IPv4 CIDR (octet out of range 0-255): %q" $field $cidr) -}}
{{- end -}}
{{- end -}}
{{- if gt $prefix 32 -}}
{{- fail (printf "%s IPv4 CIDR prefix must be 0-32: %q" $field $cidr) -}}
{{- end -}}
{{- end -}}
{{- if and (eq $prefix 0) (not .allowCatchAll) -}}
{{- fail (printf "%s is a catch-all CIDR (prefix length 0): %q; set %s=true to explicitly allow catch-all entries" $field $cidr .flag) -}}
{{- end -}}
{{- end }}
