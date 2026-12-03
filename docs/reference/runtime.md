# 运行参考

本页面汇总 MSF Lite 的常见数据目录、主要文件结构和默认端口。具体安装步骤请先看对应平台文档：

- [Linux tarball/systemd](../install/linux.md)
- [Unraid PLG](../install/unraid-plg.md)
- [Docker TUN 部署](../docker.md)

## 数据目录

| 部署方式 | 默认数据目录 |
|---|---|
| Linux tarball/systemd | `/opt/msf` |
| Unraid PLG | `/mnt/user/appdata/msf` |
| Docker Compose / `docker-run.sh` 宿主机 | 默认当前目录的 `./msf-data` |
| Docker 容器内 | `/opt/msf` |
| 源码本地非 root 运行 | 通常是 `./data`，取决于 `-c` / `--config` |

主要目录结构：

- `configs/mosdns`
- `configs/mihomo`
- `configs/singbox`
- `configs/network`
- `configs/cloudflare-redirect`
- `data/binaries`
- `logs`
- `database`
- `backups`

## 服务端口分配

下表为本项目实际监听的端口（以 `internal/server` 中的诊断/健康检查清单为准）。

| 服务 | 端口 | 描述 |
|---|---|---|
| msf | `7777` | Web 管理界面（默认 `-p 7777`）；mosdns 亦复用它解析节点域名 |
| mosdns | `53` | DNS 服务入口 |
| mosdns | `2222` | 内部的国内 DNS 服务器 |
| mosdns | `3333` | 转发国外请求到内部带过期缓存的服务 |
| mosdns | `4444` | 带过期缓存的内部使用/外部使用的国外 DNS 服务器 |
| mosdns | `6666` | 与 Mihomo / Sing-Box 的 DNS 对接 |
| mosdns | `8888` | 内部 DNS（代理核心的默认上游） |
| mosdns | `9099` | MosDNS 统计 / API 接口 |
| Mihomo / Sing-Box | `7890` | HTTP 代理 |
| Mihomo / Sing-Box | `7891` | SOCKS5 代理 |
| Mihomo / Sing-Box | `7892` | 混合端口（Mixed） |
| Mihomo / Sing-Box | `7896` | TProxy 透明代理（nftables 策略使用；Linux TUN 模式默认不启用） |
| Mihomo / Sing-Box | `7877` | Redirect 代理（nftables 策略使用；Linux TUN 模式默认不启用） |
| Mihomo / Sing-Box | `9090` | 外部控制器 / Web 界面（Zashboard，默认启用随机 secret 保护） |

host 网络模式下没有端口映射隔离，因此 Docker host TUN 宿主机上也不能已有进程占用启用中的端口。Linux TUN 模式默认不启用 `7877` / `7896`。

统一 Network Runtime API 为：

- `GET /api/v1/network/runtime`
- `POST /api/v1/network/runtime/enable`
- `POST /api/v1/network/runtime/disable`
- `POST /api/v1/network/runtime/restart`
- `POST /api/v1/network/runtime/stop`

其中 `disable` 表示 TUN/DNS 保活的直连状态（同步切换 Mihomo / Sing-Box 为 `direct` 模式），`stop` 才会拆除系统网络接管并停止组件。

## 初始化后的运行状态

首次进入 WebUI 会显示初始化向导。初始化会写入系统配置、生成 MosDNS 与所选代理核心（Mihomo 或 Sing-Box）配置，并保存到数据库。

几个关键点：

- **Mihomo 核心**：
  - 机场订阅保存为 `名称|URL` 换行格式，最终进入 Mihomo `proxy-providers`。
  - 手动节点保存到 `mihomo_proxies`，生成 `configs/mihomo/proxy_providers/msf_manual.yaml`。
  - 自定义 Mihomo 配置保存在 `configs/mihomo/user_configs`，应用时会覆盖运行入口 `configs/mihomo/config.yaml` 并重启 Mihomo。
- **Sing-Box 核心**：
  - 节点订阅与手动链接独立保存在 `configs/singbox/singbox_nodes.json`，规则与规则集保存在 `configs/singbox/singbox_rules.json`，运行入口为 `configs/singbox/config.json`。
  - 支持从 Mihomo 一键同步节点与规则、自定义保护模式（编辑 `config.json` 后系统设置不再覆盖），以及在概览页一键打开 Zashboard、复制/自定义控制器密码、查看当前连接链路与手动切换节点。
  - 测速同时支持真连接 URL Test 与 TCP Ping（自动兼容 AnyTLS 等不支持 ICMP 的节点协议）。
- **通用机制**：
  - GitHub 下载代理只影响组件下载过程，不会修改代理服务本身的运行配置。
  - 本地上传组件可在系统设置 / 系统更新 / 组件更新中使用，用于离线安装 MosDNS、Mihomo、Sing-Box 或 Zashboard。
  - 系统采用单管理员账号模型；自动化脚本可使用具备独立作用域（`admin` / `operate` / `read`）的 API Token 调用 `/api/v1/*`。
