#!/usr/bin/env bash
# Diagnóstico da telemetria OTLP (Grafana Cloud): confere o endpoint e o
# header do .env e envia um span de teste, mostrando o que o servidor responde.
#
#   ./scripts/check-telemetry.sh
#
# Sai com código 0 só quando o endpoint aceita o span (HTTP 2xx).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_FILE="${ENV_FILE:-$ROOT/.env}"

read_var() {
	local value
	value=$(grep -E "^$1=" "$ENV_FILE" | tail -1 | cut -d= -f2- || true)
	value="${value%\"}"
	value="${value#\"}"
	printf '%s' "$value"
}

endpoint=$(read_var OTEL_EXPORTER_OTLP_ENDPOINT)
traces_endpoint=$(read_var OTEL_EXPORTER_OTLP_TRACES_ENDPOINT)
headers=$(read_var OTEL_EXPORTER_OTLP_HEADERS)

fail=0

echo "== .env: $ENV_FILE"

if [[ -z "$endpoint" && -z "$traces_endpoint" ]]; then
	echo "ERRO  OTEL_EXPORTER_OTLP_ENDPOINT vazio: a telemetria está desligada."
	exit 1
fi

# O endpoint base recebe /v1/<sinal>; o signal-specific já vem completo.
url="${traces_endpoint:-${endpoint%/}/v1/traces}"
host=$(printf '%s' "$url" | sed -E 's#^https?://([^/]+)/.*#\1#')
echo "== endpoint: $url"

if ! getent hosts "$host" >/dev/null 2>&1; then
	echo "ERRO  o host '$host' não resolve no DNS."
	echo "      Use o endpoint da sua stack (tile OpenTelemetry -> Configure),"
	echo "      no formato https://otlp-gateway-<região>.grafana.net/otlp"
	fail=1
fi

if [[ "$headers" != Authorization=Basic\ * ]]; then
	echo "ERRO  OTEL_EXPORTER_OTLP_HEADERS deve começar com 'Authorization=Basic '."
	fail=1
fi

basic="${headers#Authorization=Basic }"
basic="${basic%% *}"
if [[ -n "$basic" ]]; then
	# base64 padding
	case $((${#basic} % 4)) in
	2) basic_padded="$basic==" ;;
	3) basic_padded="$basic=" ;;
	*) basic_padded="$basic" ;;
	esac
	decoded=$(printf '%s' "$basic_padded" | base64 -d 2>/dev/null || true)
	if [[ "$decoded" == *SECRET* ]]; then
		echo "ERRO  'Basic SECRET' é placeholder da página; copie o header com o botão de copiar (ou gere um token novo)."
		fail=1
	elif [[ "$decoded" =~ ^([0-9]+):(glc_.+)$ ]]; then
		echo "== Instance ID: ${BASH_REMATCH[1]} | token: ${#BASH_REMATCH[2]} caracteres"
	elif [[ "$decoded" =~ ^glc_ ]]; then
		echo "ERRO  falta o Instance ID antes do token; o base64 deve ser de '<Instance ID>:<token>'."
		fail=1
	else
		echo "ERRO  o header não é o base64 de '<Instance ID>:<token>' (parece o token cru)."
		fail=1
	fi
fi

if [[ "$fail" -ne 0 ]]; then
	echo
	echo "Corrija o .env antes de testar. Copie OTEL_EXPORTER_OTLP_ENDPOINT e"
	echo "OTEL_EXPORTER_OTLP_HEADERS prontos do tile OpenTelemetry da stack."
	exit 1
fi

now=$(date +%s%N)
start=$((now - 1000000))
body=$(cat <<EOF
{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"back-prices-oteltest"}}]},"scopeSpans":[{"scope":{"name":"check"},"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"check","kind":1,"startTimeUnixNano":"$start","endTimeUnixNano":"$now"}]}]}]}
EOF
)

echo "== enviando span de teste..."
response=$(curl -sS -w '\n%{http_code}' -X POST "$url" \
	-H "Authorization: Basic $basic" \
	-H "Content-Type: application/json" \
	--data "$body")

status=$(printf '%s' "$response" | tail -1)
echo "== HTTP $status"
if [[ "$status" != 2* ]]; then
	printf '%s\n' "$response" | sed '$d'
	exit 1
fi

echo "OK    span aceito. Confira em Explore -> Tempo pelo serviço 'back-prices-oteltest'."
