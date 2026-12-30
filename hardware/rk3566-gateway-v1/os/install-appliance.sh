#!/usr/bin/env bash
# Egresscope-RK3566-Gateway-V1 Appliance Provisioner
# Turns a minimal Armbian / Debian Bookworm image on LCSC Taishan-Pi 1F (RK3566 2G+16G)
# into a dedicated, zero-Python single-binary transparent gateway with onboard ST7789V HUD.
set -euo pipefail

if [[ $EUID -ne 0 ]]; then
  echo "Run as root: sudo bash $0" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
ARCH="$(uname -m)"
if [[ "${ARCH}" != "aarch64" && "${ARCH}" != "arm64" ]]; then
  echo "Warning: detected ${ARCH}; this appliance kit targets RK3566 aarch64." >&2
fi

echo "[1/6] Installing runtime prerequisites (nftables, device-tree-compiler)..."
apt-get update -qq
apt-get install -y --no-install-recommends nftables device-tree-compiler ca-certificates curl

echo "[2/6] Compiling & installing RK3566 Device Tree Overlay (ST7789V SPI3 + PWM0 + RGB LED + SW4)..."
install -d /boot/overlay-user
if [[ -f "${ROOT_DIR}/dts/rk3566-egresscope-v1.dts" ]]; then
  dtc -@ -I dts -O dtb -o /boot/overlay-user/rk3566-egresscope-v1.dtbo "${ROOT_DIR}/dts/rk3566-egresscope-v1.dts" || true
  if [[ -f /boot/armbianEnv.txt ]] && ! grep -q "rk3566-egresscope-v1" /boot/armbianEnv.txt; then
    echo "user_overlays=rk3566-egresscope-v1" >> /boot/armbianEnv.txt
  fi
fi

echo "[3/6] Applying transparent router sysctls & nftables..."
install -m 0644 "${SCRIPT_DIR}/90-egresscope-sysctl.conf" /etc/sysctl.d/90-egresscope.conf
sysctl --system >/dev/null
install -m 0644 "${SCRIPT_DIR}/nftables-gateway.conf" /etc/nftables.d/egresscope-gateway.conf 2>/dev/null || \
  install -m 0644 "${SCRIPT_DIR}/nftables-gateway.conf" /etc/nftables.conf
systemctl enable --now nftables || true

echo "[4/6] Preparing directories & gateway environment..."
install -d -m 0750 /var/lib/egresscope /etc/egresscope /usr/share/egresscope/static
if [[ ! -f /etc/egresscope/gateway.env ]]; then
  SECRET="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  cat >/etc/egresscope/gateway.env <<ENVEOF
EGRESSCOPE_SESSION_SECRET=${SECRET}
EGRESSCOPE_LISTEN_ADDR=0.0.0.0:2086
EGRESSCOPE_LCD_ENABLE=true
EGRESSCOPE_LCD_DEV=/dev/fb0
EGRESSCOPE_LCD_SIZE=240x240
EGRESSCOPE_LCD_PWM=/sys/class/pwm/pwmchip0/pwm0
EGRESSCOPE_LCD_KEY=/dev/input/by-path/platform-egresscope-keys-event
ENVEOF
  chmod 0600 /etc/egresscope/gateway.env
fi

echo "[5/6] Installing systemd unit..."
install -m 0644 "${SCRIPT_DIR}/egresscope-gateway.service" /etc/systemd/system/egresscope-gateway.service
systemctl daemon-reload

echo "[6/6] Ready!"
echo "  1. Copy arm64 binary to /usr/local/bin/egresscope-gateway (+x) and static web UI to /usr/share/egresscope/static"
echo "  2. Run: systemctl enable --now egresscope-gateway"
echo "  3. Reboot once so /boot/overlay-user/rk3566-egresscope-v1.dtbo activates SPI3 ST7789V HUD & PWM0 backlight."
