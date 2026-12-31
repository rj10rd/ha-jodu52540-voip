#!/usr/bin/env bash
set -euo pipefail

OPTIONS="/data/options.json"
PASS_FILE="/data/sip-password"
DB_FILE="/data/gateway.db"

ODU_TELNET_ADDR=$(jq -r '.odu_telnet_addr // "192.168.225.1:2323"' "$OPTIONS")
SIP_IP=$(jq -r '.sip_ip // "auto"' "$OPTIONS")
SIP_PORT=$(jq -r '.sip_port // 5065' "$OPTIONS")
API_ADDR=$(jq -r '.api_addr // "127.0.0.1:18088"' "$OPTIONS")
SIP_PASSWORD=$(jq -r '.sip_password // ""' "$OPTIONS")
VERBOSE=$(jq -r '.verbose // false' "$OPTIONS")

if [ "$SIP_IP" = "auto" ] || [ -z "$SIP_IP" ]; then
    SIP_IP=$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") {print $(i+1); exit}}' || true)
    if [ -z "$SIP_IP" ]; then
        SIP_IP="127.0.0.1"
    fi
fi

if [ -n "$SIP_PASSWORD" ]; then
    if [ "${#SIP_PASSWORD}" -lt 24 ] || [ "${#SIP_PASSWORD}" -gt 128 ]; then
        echo "[ERROR] sip_password must be 24 to 128 characters (got ${#SIP_PASSWORD})." >&2
        exit 1
    fi
    printf '%s\n' "$SIP_PASSWORD" > "$PASS_FILE"
    chmod 600 "$PASS_FILE"
elif [ ! -s "$PASS_FILE" ]; then
    od -An -tx1 -N18 /dev/urandom | tr -d ' \n' > "$PASS_FILE"
    printf '\n' >> "$PASS_FILE"
    chmod 600 "$PASS_FILE"
    echo "[INFO] Generated new 36-char SIP password and saved to $PASS_FILE"
fi

ACTIVE_PASS=$(head -n 1 "$PASS_FILE" | tr -d '\r\n')

echo "============================================================"
echo " JODU52540 Jio VoIP & SMS Gateway (HAOS amd64)"
echo "============================================================"
echo " ODU Telnet : ${ODU_TELNET_ADDR}"
echo " SIP Server : ${SIP_IP}:${SIP_PORT} (UDP, user: phone)"
echo " SIP Pass   : ${ACTIVE_PASS}"
echo " HTTP API   : http://${API_ADDR} (/status, /messages, /calls, /sms)"
echo " Database   : ${DB_FILE}"
echo "============================================================"

EXTRA_ARGS=()
if [ "$VERBOSE" = "true" ]; then
    EXTRA_ARGS+=("-v")
fi

exec /usr/local/bin/jodu-gateway \
    -mode serve \
    -telnet-addr "$ODU_TELNET_ADDR" \
    -sip-ip "$SIP_IP" \
    -sip-port "$SIP_PORT" \
    -api-addr "$API_ADDR" \
    -db "$DB_FILE" \
    "${EXTRA_ARGS[@]}" < "$PASS_FILE"
