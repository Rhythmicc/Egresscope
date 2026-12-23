#!/bin/sh
# Egresscope mihomo entrypoint: boots our embedded Smart Routing binary
# using the panel-rendered managed config when present, falling back to /etc/mihomo/config.yaml.
set -eu

config=/etc/mihomo/config.yaml
if [ -s /managed/mihomo-managed.yaml ]; then
  config=/managed/mihomo-managed.yaml
fi

exec /usr/local/bin/egresscope-mihomo \
  -d /etc/mihomo \
  -f "$config" \
  -smart-listen "${EGRESSCOPE_SMART_LISTEN:-127.0.0.1:9091}" \
  -smart-state "${EGRESSCOPE_SMART_STATE:-/var/lib/egresscope-smart/smart_state.json}"
