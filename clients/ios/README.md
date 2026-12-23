# Egresscope for iOS

原生 SwiftUI + `NEPacketTunnelProvider` iOS 客户端（最低 **iOS 16.0**），内嵌与 macOS / Android / Docker 同源的 Go 核心（Mihomo v1.19.34 + gVisor 用户态 TUN + Egresscope 智能选路与同城锚定 + v3 `.mrs` 规则引擎 + 懒加载内置 Tailscale / Headscale 组网）。

## 核心特性

- **零外部依赖单隧道**：基于 `NEPacketTunnelProvider` + `sing-tun` gVisor 栈，单 VPN 隧道同时承载代理分流与内置 Tailscale / Headscale 私有内网。
- **针对 iOS 50 MiB Jetsam 内存上限优化**：`PacketTunnel` 扩展启动时自动设置 `debug.SetMemoryLimit(36 MiB)`、`GOGC=20`、`MTU=4096`，且内置 Tailscale 默认懒加载（仅开启时运行）。
- **在线智能选路 & 同城出口锚定**：完整的 100% 智能流量 + 影子基线对照（URLTest / ConsistentHash）、同城锚定城市显示、站点学习记忆与单组/全局重置。
- **自签友好（动态 Bundle ID / App Group）**：运行时自动读取 `Info.plist` 中的 `EgresscopeAppGroup` 与当前 `Bundle.main.bundleIdentifier`，使用自签工具重签改包名时无需重新编译源码。

## 安装方式（IPA 签名）

> [!IMPORTANT]
> 由于本应用包含 **Network Extension (`NEPacketTunnelProvider`)** 与 **App Groups** 权限，**Apple 免费个人 Apple ID（7 天签名）不支持签发 `com.apple.developer.networking.networkextension` 权限**。安装需满足以下条件之一：
> 1. 拥有付费 Apple Developer 账号 / 个人 P12 证书（带 Network Extension + App Group 能力），使用 **ESign（轻松签）/ Feather / SideStore / zsign / Xcode** 重签安装 `Egresscope-v*-ios-unsigned.ipa`；
> 2. 设备支持 **TrollStore（巨魔商店）**，可直接安装未签名 IPA（自动保留完整 entitlements）；
> 3. Fork 仓库并在 GitHub Secrets 中配置证书后，自动构建并发布已签名的 `Egresscope-v*-ios-signed.ipa`。

### 方式一：使用 GitHub Release 未签名 IPA 自签安装

1. 从 [Releases](https://github.com/Rhythmicc/Egresscope/releases) 下载 `Egresscope-v*-ios-unsigned.ipa`。
2. 在 **TrollStore** 中直接导入安装；或在 **ESign / Feather / SideStore** 中使用具备 `Network Extension (packet-tunnel-provider)` 和 `App Groups` 权限的证书与描述文件，同时为主 App（`Egresscope`）与扩展（`PacketTunnel.appex`）配置对应的描述文件并签名安装。

### 方式二：配置 GitHub Actions 自动签名发布

在仓库 `Settings → Secrets and variables → Actions` 中添加以下 4 个 Secret 后，每次推送 `app-v*` Tag 或手动触发 `Build & Release Egresscope Clients` 工作流时，CI 会**同时产出未签名 IPA 与已签名 IPA**：

| Secret 名称 | 说明 |
| --- | --- |
| `IOS_P12_BASE64` | 导出的 `.p12` 签名证书（`base64 -i cert.p12 \| tr -d '\n'`） |
| `IOS_P12_PASSWORD` | `.p12` 证书导出密码 |
| `IOS_APP_PROVISION_BASE64` | 主 App（含 App Group + Network Extension）的 `.mobileprovision`（base64） |
| `IOS_TUNNEL_PROVISION_BASE64` | `PacketTunnel` 扩展（含相同 App Group + Network Extension）的 `.mobileprovision`（base64） |

可选仓库变量 / 环境变量：
- `IOS_BUNDLE_ID`（默认 `com.egresscope.app`）
- `IOS_APP_GROUP`（默认 `group.com.egresscope.app`）

## 本地构建

环境要求：macOS + Xcode 16+ + Go 1.25+ + `xcodegen`（`brew install xcodegen`）。

```bash
cd clients/ios

# 仅编译 Go 内核 XCFramework（ios/arm64）
./scripts/build-core.sh

# 一键编译内核 + XcodeGen 生成工程 + 打包未签名 IPA
./scripts/build-ipa.sh

# 产出路径
ls -lh dist/Egresscope-v*-ios-unsigned.ipa
```

如需在本地用 Xcode 真机调试：
```bash
cd clients/ios
INCLUDE_SIMULATOR=1 ./scripts/build-core.sh
xcodegen generate --spec project.yml
open Egresscope.xcodeproj
```
在 Xcode 中分别为 `Egresscope` 与 `PacketTunnel` 选择你的 Development Team，开启 **Personal VPN / Network Extensions (Packet Tunnel)** 与相同的 **App Group** 即可直接运行到真机。
