<p align="center">
  <img src="docs/assets/icon.png" width="96" height="96" alt="Egresscope" />
</p>

<h1 align="center">Egresscope</h1>

<p align="center">
  <a href="https://hub.docker.com/r/rhythmlian/egresscope"><img src="https://img.shields.io/docker/v/rhythmlian/egresscope?sort=semver&label=Docker" alt="Docker" /></a>
  <a href="https://hub.docker.com/r/rhythmlian/egresscope/tags"><img src="https://img.shields.io/badge/architectures-amd64%20%7C%20arm64%20%7C%20armv7-4c8bf5" alt="Architectures" /></a>
  <a href="https://github.com/Rhythmicc/Egresscope/releases"><img src="https://img.shields.io/github/v/release/Rhythmicc/Egresscope?label=Clients" alt="Clients Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0%20%2F%20GPL--3.0-blue.svg" alt="License" /></a>
</p>

Egresscope 是一套围绕 [mihomo](https://github.com/MetaCubeX/mihomo) 构建的跨平台网络代理与流量控制套件，包含**自托管 Docker Web 网关控制面**、**原生 macOS 客户端**与**原生 Android 客户端**。它将节点来源、分流规则和策略拓扑解耦，并在网关端持续记录设备、目标主机、命中规则与真实出口节点的累计流量。

> Egresscope is a multi-platform mihomo control suite spanning a self-hosted Docker Web gateway panel (`clients/docker`) and native macOS/Android clients (`clients/macos`, `clients/android`).

## 客户端与目录结构

所有端形态统一收拢在 [`clients/`](clients/README.md) 目录下，品牌图标与文档资产统一位于 [`docs/assets/`](docs/assets/)：

| 目录 | 形态 | 协议 | 说明 |
| --- | --- | --- | --- |
| [`clients/docker`](clients/docker/README.md) | Docker / Web 网关控制面 | [AGPL-3.0](LICENSE) | FastAPI + React/Vite 多用户面板、持久化流量审计与 Docker Compose 部署配置 |
| [`clients/macos`](clients/macos/README.md) | macOS 原生客户端 | [GPL-3.0](clients/LICENSE) | SwiftUI + `egresscoped` Go 守护进程（Apple Silicon `arm64` 专版 & `universal` 通用版） |
| [`clients/android`](clients/android) | Android 原生客户端 | [GPL-3.0](clients/LICENSE) | Kotlin + Jetpack Compose + 嵌入式 Go/Mihomo `VpnService`（`arm64-v8a` & `universal`） |
| [`clients/ios`](clients/ios/README.md) | iOS 原生客户端 | [GPL-3.0](clients/LICENSE) | SwiftUI + `NEPacketTunnelProvider` + 嵌入式 Go/Mihomo/智能选路/Tailscale（iOS 16+，IPA 签名分发） |
| [`clients/core`](clients/core) | 共享 Go 内核层 | [GPL-3.0](clients/LICENSE) | macOS、Android 与 iOS 共用的订阅解析、规范化路由模板、智能选路、规则热重载与 Tailscale/Headscale 组网模块 |

## 核心能力

- 状态概览、实时连接、最近 30 天历史会话和单连接终止
- 按设备、服务、目标、规则、策略与出口节点统计累计流量
- 持久化日/月/年流量汇总；服务重启不会清空统计
- 异常流量守卫，可按时间窗口识别并处置高消耗目标
- 策略切换、受影响连接重连、节点延迟测试和地区策略管理
- 有序规则集、自定义覆盖规则、校验后热重载，以及可选 GitHub 同步
- Surge 与 Clash/Mihomo 订阅解析、定时刷新、节点过滤/改名和独立交付链接
- 可选 DeepSeek / OpenRouter 辅助生成节点过滤建议
- 管理员与普通用户隔离；普通用户只读授权设备并管理自己的订阅
- 网关设置 → 代理接入：管理员可查看实时 HTTP/SOCKS5 地址、端口、认证账户和免认证来源，或一键复制含 `BASIC_PROXY` 及大小写代理环境变量的终端配置；密码默认隐藏，点击显示或复制时才读取
- **AI Agent 原生接入（`egressctl` CLI + `SKILL.md` + 精简版 stdio MCP）**：同一套无依赖 Go 工具链同时支持控制本机 macOS 客户端与远程 Docker 网关，内置敏感凭证脱敏、高危操作分级锁定与**写操作防断网自动回滚**
- 深浅色主题，以及桌面、平板和手机响应式布局

## AI Agent 接入（Claude Code / Codex / Antigravity / Cursor）

Egresscope 在 `egresscoped` 单二进制中直接内置了 **JSON CLI（`egressctl`）**、**Agent Skill（[`skills/egresscope/SKILL.md`](skills/egresscope/SKILL.md)）** 与 **6 工具高内聚 stdio MCP Server**，无需额外安装 Node.js 或 Python 运行时：

- **macOS 桌面端一键启用**：打开 Egresscope **设置 → AI Agent 接入**，点击 **「安装 CLI & Skill」** 即可自动创建 `~/.local/bin/egressctl` 并将 `SKILL.md` 同步至 `~/.agents/skills/egresscope/` 与 `~/.claude/skills/egresscope/`；对于不支持终端工具的桌面对话客户端，点击 **「复制 MCP 配置」** 即可接入。
- **Docker 网关端远程纳管**：打开 Web 面板 **网关设置 → AI Agent**，签发专用受限令牌（`ega_...`，仅保存 SHA-256 摘要且自动剥离订阅交付 Token 与代理账户密码），一键复制 `EGRESSCOPE_GATEWAY_URL` + `EGRESSCOPE_AGENT_TOKEN` 环境变量或远程 MCP 配置。
- **三大安全护栏**：
  1. **敏感凭证零泄露**：自动掩码上游订阅链接、剥离交付路径与 Tailscale `AuthKey`。
  2. **分级权限门禁**：日常排障（`egressctl diagnose --target codex --probe`）、分流规则增改、节点切换与测速开箱可用；删订阅、关代理、重置全部规则集与登出组网默认锁定，仅在用户手动开启「允许高危变更」时放行（且 Agent 无法篡改自身权限开关）。
  3. **防断网自动回滚**：规则或策略变更后自动校验外网（及可选 `--verify-url`）连通性，一旦破坏连通性立即在守护进程侧还原快照，防止云端 Agent 把自己改断网失联。

## 桌面与移动客户端（macOS / Android）

Egresscope 提供原生 **macOS**（SwiftUI + Go 守护进程，区分 Apple Silicon `arm64` 专版与 `universal` 通用版）及 **Android**（Kotlin + Jetpack Compose + 嵌入式 Go/Mihomo `VpnService`）客户端，支持订阅模板统一、自定义规则与规则集热重载、以及内置 Tailscale / Headscale 私有组网共存。

- 下载预构建安装包：前往 [GitHub Releases](https://github.com/Rhythmicc/Egresscope/releases) 获取：
  - `Egresscope-v*-macos-arm64.dmg`（Apple Silicon M 系列专用精简版）
  - `Egresscope-v*-macos-universal.dmg`（Apple Silicon + Intel 通用版）
  - `Egresscope-v*-android-arm64-v8a.apk`（Android ARM64 主流机型精简版）
  - `Egresscope-v*-android-universal.apk`（Android 通用版：ARM64 + x86_64）
  - `Egresscope-v*-ios-unsigned.ipa`（iOS 未签名安装包，支持 TrollStore / 轻松签 / Feather / SideStore 或配合 GitHub Secrets 自动产出 `signed.ipa`，详见 [`clients/ios/README.md`](clients/ios/README.md)）
- 源码结构、构建指南与 GPL-3.0 协议说明见 [`clients/README.md`](clients/README.md)。

### macOS 首次安装提示「已损坏」或「无法验证开发者」

预构建的 macOS `.dmg` 采用开源自签名（ad-hoc signing），未经 Apple Developer ID 公证，首次从浏览器下载并拖入「应用程序（`/Applications`）」后可能会被 macOS Gatekeeper 拦截，提示 **「"Egresscope" 已损坏，无法打开」** 或 **「无法验证开发者」**。可按以下任一方式修复：

1. **终端一键移除隔离属性（推荐）**：将 `Egresscope.app` 拖入 `/Applications` 后，打开「终端」执行（请保留完整路径 `/usr/bin/xattr`，避免被 Homebrew/Python 版 `xattr` 遮蔽导致 `-r` 报错）：

   ```bash
   /usr/bin/xattr -dr com.apple.quarantine /Applications/Egresscope.app
   ```

   如移除隔离属性后仍提示签名异常，可在本地补充执行一次 ad-hoc 重签：

   ```bash
   /usr/bin/codesign --force --deep --sign - /Applications/Egresscope.app
   ```

2. **通过系统设置放行**（仅提示「无法验证开发者」时适用）：
   - 先尝试双击打开一次，点击「完成」或「取消」；
   - 打开 **系统设置 → 隐私与安全性**，滑到「安全性」区域，点击 `Egresscope` 右侧的 **仍要打开**。

### Android 侧载安装提示 Google Play 保护机制

预构建的 Android `.apk` 通过 GitHub Releases 分发（未上架 Google Play），且包含系统 VPN 权限。如果安装时遇到 Google Play 保护机制拦截或风险提示，请先核对下载包与 Release 页 `SHA256SUMS.txt` 的校验值一致，再在弹窗中点击 **「更多详情」→「仍要安装」** 即可继续。

## 统计边界

Egresscope 从 mihomo 控制器读取连接累计计数器。采集器默认每 2 秒观察连接、每 10 秒将完整区间增量原子写入 SQLite；连接结束后仍可查询目标、规则、出口链路与累计字节。

Egresscope 不是 TLS 中间人或完整 DPI 系统。对加密连接通常可记录主机名或目标 IP、端口和 mihomo 元数据，但不会看到 HTTPS 请求路径、正文或凭据。采集器启用之前发生的流量也无法追溯。

## 快速部署（Docker 网关控制面）

要求：Linux、Docker Compose、`/dev/net/tun`，以及可用的 mihomo 节点与规则配置。部署文件位于 [`clients/docker/`](clients/docker/README.md)：

```sh
git clone https://github.com/Rhythmicc/Egresscope.git
cd Egresscope/clients/docker
cp .env.example .env
mkdir -p runtime/mihomo runtime/panel
cp deploy/mihomo.example.yaml runtime/mihomo/config.yaml

# 生成独立随机密钥；将结果分别写入 .env
openssl rand -hex 32
openssl rand -base64 24

# 编辑 .env 和 runtime/mihomo/config.yaml，使控制器密钥一致
docker compose pull
docker compose up -d
docker compose ps
```

默认服务：

| 服务 | 端口 | 说明 |
| --- | ---: | --- |
| Web 管理面板 | `2086` | 生产环境应置于 HTTPS 反向代理之后 |
| HTTP/SOCKS5 混合代理 | `9999` | 按需通过防火墙或端口映射开放 |
| mihomo 控制器 | `127.0.0.1:9090` | 只应在本机监听，不应暴露到局域网或公网 |

当前固定版本镜像：

```text
rhythmlian/egresscope:0.4.1
rhythmlian/egresscope:0.4
rhythmlian/egresscope:latest
rhythmlian/egresscope:mihomo-1.19.29
```

面板镜像发布 `linux/amd64`、`linux/arm64` 和 `linux/arm/v7`。Compose 默认固定到 `0.4.1`；如需跟随稳定最新版，可在 `.env` 中设置 `EGRESSCOPE_PANEL_IMAGE=rhythmlian/egresscope:latest`。

## 必需配置

| 变量 | 说明 |
| --- | --- |
| `MIHOMO_CONTROLLER_SECRET` | 与 mihomo `secret` 一致；必须使用高强度随机值 |
| `EGRESSCOPE_SESSION_SECRET` | 至少 32 字符的独立随机会话密钥 |
| `EGRESSCOPE_ADMIN_PASSWORD` | 首次启动创建管理员；数据库已有用户后不再读取 |

`EGRESSCOPE_SECURE_COOKIE` 默认 `true`，时区默认 `Asia/Shanghai`，连接明细默认保留 30 天，月度与年度汇总不会随明细清理。设备别名格式见 [`clients/docker/devices.example.json`](clients/docker/devices.example.json)。

已有 mihomo 实例时，可以只运行 `panel` 服务，并将控制器地址和只读配置挂载指向现有实例。`SSSLAB_*` 环境变量与旧数据库文件名仅作为升级兼容层保留；新部署应使用 `EGRESSCOPE_*`。

## 数据持久化与升级

持久化状态位于宿主机 `runtime/panel/`，容器内挂载为 `/data`。`/tmp` 仅是受限临时文件系统，不保存数据库。

升级前建议：

```sh
docker compose stop panel
cp -a runtime/panel "runtime/panel.backup.$(date +%Y%m%d-%H%M%S)"
docker compose pull
docker compose up -d
```

不要删除 `runtime/panel/`，除非明确希望清空用户、订阅、规则工作区和统计数据。

## ARM 与 OpenWrt

- 64 位 ARM 使用 `linux/arm64`；32 位 ARMv7 使用 `linux/arm/v7`。
- 网关模式依赖宿主机提供 TUN、host network、`NET_ADMIN`、策略路由和 nftables/iptables。容器能启动不代表透明代理链路一定完备。
- 对内存不足 1 GiB、闪存有限或 Docker 支持不完整的 OpenWrt，建议仅在路由器运行 mihomo，把 Egresscope 面板与数据库放在 NAS。

## 安全建议

- 只通过 HTTPS 访问管理面板，并阻止不受信任来源直连 `2086`。
- 不要暴露 mihomo 控制器；控制器密钥、会话密钥和管理员密码必须彼此独立。
- 订阅地址、交付链接、节点凭据和流量数据库都属于敏感信息；备份应加密并限制权限。
- 反向代理访问日志应排除 `/sub/` 交付路径，交付链接泄露后应立即轮换。
- AI 分析只发送节点名称与协议类型，不发送订阅 URL、服务器地址、端口、密码或流量明细。

安全策略和漏洞报告流程见 [`SECURITY.md`](SECURITY.md)。

## 开发

Docker / Web 控制面位于 `clients/docker`：

```sh
cd clients/docker
npm ci
npm run dev
.venv/bin/python -m unittest discover -s tests -v
npm run test:proxy
npm run build
npm audit --audit-level=high
docker compose config
```

原生客户端（macOS / Android / Go 共享内核）的本地编译与测试请见 [`clients/README.md`](clients/README.md)。

架构边界见 [`docs/architecture.md`](docs/architecture.md)，贡献说明见 [`CONTRIBUTING.md`](CONTRIBUTING.md)，版本变化见 [`CHANGELOG.md`](CHANGELOG.md)。

## License

- [`clients/docker/`](clients/docker)（Docker / Web 网关控制面）：[GNU Affero General Public License v3.0 or later](LICENSE)。通过网络向用户提供修改版本时，也必须向这些用户提供对应源代码。
- [`clients/core/`](clients/core)、[`clients/macos/`](clients/macos)、[`clients/android/`](clients/android)（原生客户端与共享 Go 内核）：[GNU General Public License v3.0](clients/LICENSE)。
