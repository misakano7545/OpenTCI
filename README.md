# OpenTCI

OpenTCI 是一套面向机房 / 教室云桌面的 TCI（Transparent Computing Infrastructure）管理平台实现，以 Alpine Linux 为服务器系统与云桌面系统的底层，提供控制台、GuestTool、镜像服务、升级服务、网络配置工具及可引导系统镜像。

所有代码为独立实现，不包含任何第三方厂商的二进制、密钥、证书或品牌标识。

## 交付物

| 交付物 | 可执行文件 | 默认端口 | 职责 |
|---|---|---|---|
| 控制台 | `otci-console` | HTTP 33633 | 设备/分组/镜像/任务/用户/策略/审计/看板与 Web UI，共 199 条 API 路由 |
| GuestTool | `otci-guesttool` | 信令 WS 12377、本地 API 39601、Ability 39602 | 终端侧代理：硬件/镜像枚举、还原/切换镜像、文件传输、软件活动采集 |
| 服务器系统 | `opentci-server-2.6.1-x86_64.iso` | 33633 / 60088 / 60180 | Alpine Live ISO，OpenRC 启动控制台、镜像服务、升级服务、配网工具 |
| 客户端（云桌面）系统 | `opentci-desktop-2.6.1-x86_64.iso` | 12377 / 39601 / 39602 | Alpine Live ISO，启动 GuestTool、X11 桌面组件与引导模式解析 |

辅助组件：

- `otci-imgservice`：镜像仓库与虚拟机管理服务（60088，58 条 API 路由）。
- `otci-upgrader`：服务器系统升级 / 回滚服务（60180，TLS，11 条 API 路由）。
- `otci-network`：服务器配网工具（静态 / DHCP，Alpine `/etc/network/interfaces`）。

## 目录结构

```
OpenTCI/
├─ cmd/                    各组件入口
│  ├─ otci-console/
│  ├─ otci-imgservice/
│  ├─ otci-upgrader/
│  ├─ otci-guesttool/
│  └─ otci-network/
├─ internal/
│  ├─ common/              响应封套、SQLite、签名、原子写文件等公共工具
│  ├─ console/             控制台实现（199 路由、Web UI、30 表 SQLite）
│  ├─ imgservice/          镜像服务实现（58 路由、目录/镜像/版本/镜像组/VM/VNC）
│  ├─ upgrader/            升级服务实现（11 路由、任务/事件/日志/回滚/签名校验）
│  ├─ guesttool/           GuestTool 代理、Ability、引导模式判定
│  ├─ network/             配网校验与配置生成
│  └─ routes/              由 API 清单生成的 199 + 58 + 11 条路由表
├─ build/
│  ├─ alpine/              共享 Alpine rootfs/initramfs/ISO 构建脚本
│  ├─ server-system/       服务器系统 OpenRC 服务与 first-boot 脚本
│  ├─ desktop-system/      云桌面系统 OpenRC 服务与 boot-prepare 脚本
│  └─ guesttool/           GuestTool 安装脚本与 OpenRC 单元
├─ docs/                   架构、兼容性、构建与限制说明
├─ .github/workflows/      四类交付物的 GitHub Actions 构建
├─ go.mod / go.sum
└─ Makefile
```

## 快速开始（本地开发）

要求 Go 1.24+（开发使用 Go 1.27）。纯 Go SQLite 驱动（`modernc.org/sqlite`），`CGO_ENABLED=0` 即可编译。

```bash
make test          # go test ./...
make build         # 编译到 dist/bin/
```

分别启动（以 Linux/macOS 为例，Windows 使用对应 exe 与反斜杠路径）：

```bash
# 控制台（Web UI：http://127.0.0.1:33633，默认账号 admin / admin，可用 OTCI_ADMIN_PASSWORD 覆盖）
OTCI_DATA_DIR=/tmp/otci-console ./dist/bin/otci-console

# 镜像服务
OTCI_IMG_DATA_DIR=/tmp/otci-img OTCI_IMG_LISTEN=0.0.0.0:60088 ./dist/bin/otci-imgservice

# 升级服务（默认自签 TLS；本地调试可设置 OTCI_UPG_NO_TLS=1）
OTCI_UPG_DATA_DIR=/tmp/otci-upg OTCI_UPG_CLIENT_TOKEN_FILE=/tmp/otci-token ./dist/bin/otci-upgrader

# 需要托管模式时，控制台设置：
# OTCI_HOSTED_MODE=1 OTCI_IMAGE_SERVICE_URL=http://127.0.0.1:60088 \
# OTCI_UPGRADER_URL=https://127.0.0.1:60180 OTCI_UPGRADER_TOKEN_FILE=/tmp/otci-token

# GuestTool（Linux 终端）
OTCI_GT_DATA_DIR=/tmp/otci-gt OTCI_GT_DISK_DIR=/tmp/otci-disk OTCI_GT_CONFIG_DIR=/tmp/otci-disk/config \
OTCI_GT_COW_DIR=/tmp/otci-cow OTCI_GT_CONSOLE_URL=http://127.0.0.1:33633 ./dist/bin/otci-guesttool serve
```

### 控制台配置与默认值

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `OTCI_DATA_DIR` | `~/.local/share/opentci-console` | 数据目录（`local.db`、`images/`、`uploads/`、`tls/`） |
| `OTCI_HOST` / `OTCI_PORT` | `0.0.0.0` / `33633` | 控制台监听地址与端口 |
| `OTCI_HOSTED_MODE` | 未设置时由 `OTCI_IMAGE_SERVICE_URL` 推断 | 服务器版（托管）模式 |
| `OTCI_IMAGE_SERVICE_URL` | 空 | 镜像服务地址（如 `http://127.0.0.1:60088`） |
| `OTCI_UPGRADER_URL` | `https://<第一网卡IP>:60180` | 升级服务地址 |
| `OTCI_UPGRADER_TOKEN_FILE` | `<dataDir>/upgrader-auth/client-token` | 控制台与升级服务共享令牌文件 |
| `OTCI_ADMIN_PASSWORD` | `admin` | 首次初始化管理员账号时的密码 |
| `OTCI_TLS=1` | 关 | 控制台启用 HTTPS（自签证书写入 `<dataDir>/tls/`） |
| `OTCI_SIGN_KEY` | `opentci-console` | 终端指令签名密钥 |

控制台 API 使用 `{code:"000000",message:"ok",data:...}` 响应封套；登录后通过 `Cookie: otci-token` 或 `token` 请求头鉴权。`/api/runmode`、`/open/*`、`/device/register` 等公开路由与其余 `/api/*` 的鉴权边界与原始行为一致。

### GuestTool 命令

```bash
otci-guesttool serve                               # 启动信令 WS、本地 API、Ability
otci-guesttool info                                # 输出设备信息 JSON
otci-guesttool restore                             # 写 /cow/.tci_pending_reset 与 BootHostForceOnce=1
otci-guesttool reset                               # 仅写 pending reset 标志
otci-guesttool switch-image --version-id v1 --alias win11
otci-guesttool bootmode --bootenv 1 --guest-status 0 --pending-reset
```

终端真实开关机、清理分区等动作默认是 dry-run（记录状态并返回 accepted）；只有显式设置 `OTCI_GT_ALLOW_SYSTEM_ACTIONS=1` 才会执行宿主命令。

## 服务器系统与云桌面系统（Alpine Linux）

构建产物：

- `dist/server/opentci-server-<version>-x86_64.iso`、`opentci-server-rootfs-<version>-x86_64.tar.gz`
- `dist/desktop/opentci-desktop-<version>-x86_64.iso`、`opentci-desktop-rootfs-<version>-x86_64.tar.gz`

镜像组成：

- 基础：Alpine minirootfs（`latest-stable`）+ `linux-virt` 内核 + OpenRC。
- 服务器系统必需包：`alpine-base openrc busybox-extras ca-certificates curl iproute2 linux-virt qemu-system-x86_64 qemu-img util-linux e2fsprogs dosfstools parted shadow openssh openssl`；可选 `ovmf samba nbd`。
- 云桌面系统必需包：`alpine-base openrc busybox-extras ca-certificates curl iproute2 linux-virt qemu-system-x86_64 qemu-img e2fsprogs dosfstools parted ntfs-3g shadow xorg-server xinit x11vnc openbox xterm`；可选 `nbd ovmf xf86-video-* dbus`。
- 引导方式：完整 rootfs 打包进 initramfs（`rdinit=/sbin/init`），GRUB 生成可引导 ISO；桌面 ISO 内核参数带 `bootenv=1`，可通过 GRUB 菜单改为 `2`（升级）/`3`（安装）/`7`（还原）。
- 服务器系统 OpenRC 服务：`otci-firstboot`（创建 `/data/*`、生成共享 token、挂载 efivarfs）、`otci-imgservice`、`otci-upgrader`、`otci-console`。
- 云桌面系统 OpenRC 服务：`otci-bootmode`（解析 `bootenv` 与 pending reset，输出 `/run/otci/boot-decision.json`）、`otci-guesttool`。
- 默认网络：`eth0` DHCP；静态/DHCP 配网使用 `otci-network`：

```bash
otci-network detect
otci-network apply --method static --nic eth0 --address 192.168.10.20 --prefix 24 --gateway 192.168.10.1 --dns "223.5.5.5,1.1.1.1"
otci-network status
```

本地校验（需安装 Docker 并启动）：

```bash
docker run --rm --privileged -v "$PWD:/work" -w /work alpine:3.22 \
  /bin/sh -c "apk add --no-cache bash && bash build/server-system/build.sh"
```

## GitHub Actions

四个工作流分别构建四类交付物，均在 `push main`、`v*` 标签、PR 与 `workflow_dispatch` 时触发，并上传制品：

- `.github/workflows/build-console.yml` → `otci-console`（linux/amd64、linux/arm64、windows/amd64）
- `.github/workflows/build-guesttool.yml` → `otci-guesttool`（linux/amd64、linux/arm64、windows/amd64）
- `.github/workflows/build-server-system.yml` → 服务器系统 ISO 与 rootfs 压缩包
- `.github/workflows/build-desktop-system.yml` → 云桌面系统 ISO 与 rootfs 压缩包

系统镜像工作流先运行 Go 测试，再在 `alpine:3.22` 容器（`--privileged`）内下载 rootfs、安装软件包、打包 initramfs 并用 `grub-mkrescue` 生成 ISO。

## 路由与功能覆盖

| 组件 | 路由数 | 验证方式 |
|---|---|---|
| 控制台 | 199 | `internal/console` 测试逐条校验注册数 = 路由表条目数，并覆盖登录、配置、设备、分组、策略、镜像上传、任务、上传下载、日志导出 |
| 镜像服务 | 58 | `internal/imgservice` 测试逐条校验路由可解析，并覆盖目录/文件/镜像/版本/镜像组版本链/克隆/回滚/VM 生命周期 |
| 升级服务 | 11 | `internal/upgrader` 测试逐条校验路由，并覆盖鉴权、ZIP 上传校验、任务阶段/日志/SSE、二次升级与回滚 |
| GuestTool | 信令 WS + 本地 API + Ability | 测试覆盖引导模式表、设备/还原/切换镜像/镜像枚举、HTTP/RPC、WebSocket 命令与 Ability 软件活动接口 |

更细的模块与行为说明见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)，兼容性与边界见 [docs/COMPATIBILITY.md](docs/COMPATIBILITY.md)。

## 安全说明

- 控制台默认账号 `admin / admin` 仅用于初始部署，请通过 `OTCI_ADMIN_PASSWORD` 或登录后修改密码。
- 控制台与升级服务共享令牌位于 `<dataDir>/upgrader-auth/client-token`，升级服务首次启动自动生成自签 TLS 证书。
- 升级包签名校验使用 `OTCI_UPG_KEYS_DIR` 下的 Ed25519 公钥（`.pem`/`.pub`）；默认允许未签名包，设置 `OTCI_UPG_REQUIRE_SIGNATURE=1` 可强制验签。
- 本实现不包含任何原始厂商的激活码算法、硬编码密钥或证书；激活逻辑为本项目独立生成的校验码，可用 `OTCI_ACTIVATION_BYPASS=1` 跳过本地激活码校验。
