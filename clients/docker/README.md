# Egresscope Docker / Web Gateway Client

Self-hosted multi-user Web control plane and persistent SQLite traffic audit gateway for [mihomo](https://github.com/MetaCubeX/mihomo).

> **License**: Licensed under [GNU Affero General Public License v3.0 or later](../../LICENSE).

## Quick Deploy (Docker Compose)

```sh
cd clients/docker
cp .env.example .env
mkdir -p runtime/mihomo runtime/panel
cp deploy/mihomo.example.yaml runtime/mihomo/config.yaml

# Generate independent random secrets and fill them into .env
openssl rand -hex 32
openssl rand -base64 24

# Ensure MIHOMO_CONTROLLER_SECRET matches runtime/mihomo/config.yaml
docker compose pull
docker compose up -d
docker compose ps
```

Default ports:

- `2086`: Web control panel (place behind HTTPS reverse proxy in production)
- `9999`: Mixed HTTP/SOCKS5 proxy
- `127.0.0.1:9090`: mihomo controller (localhost only)

Device alias configuration example: [`devices.example.json`](devices.example.json).

## Local Development & Verification

```sh
cd clients/docker
npm ci
npm run dev
npm run test:proxy
npm run build
python3 -m unittest discover -s tests -v
docker compose --env-file .env.example config
```

See the root [`README.md`](../../README.md) and [`docs/architecture.md`](../../docs/architecture.md) for full deployment, security, and architectural details.
