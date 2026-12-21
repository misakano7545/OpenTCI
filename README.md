# OpenTCI

OpenTCI 是一套面向机房 / 教室云桌面的 TCI（Transparent Computing Infrastructure）管理平台实现，以 Alpine Linux 为服务器系统与云桌面系统的底层，提供控制台、GuestTool、镜像服务、升级服务、网络配置工具及可引导系统镜像。

所有代码为独立实现，不包含任何第三方厂商的二进制、密钥、证书或品牌标识。

## 交付物

| 交付物 | 可执行文件 | 默认端口 | 职责 |
|---|---|---|---|
| 控制台 | `otci-console` | HTTP 33633 | 设备/分组/镜像/任务/用户/策略/审计/看板与图形界面（登录/初始化向导/管理界面/安装界面），共 193 条 API 路由 |
| GuestTool | `otci-guesttool` | 信令 WS 12377、本地 API 39601、Ability 39602 | 终端侧代理：硬件/镜像枚举、还原/切换镜像、文件传输、软件活动采集 |
| 服务器系统 | `opentci-server-2.6.1-x86_64.iso` | 33633 / 60088 / 60180 | Alpine Live ISO，OpenRC 启动控制台、镜像服务、升级服务、配网工具 |
| 客户端（云桌面）系统 | `opentci-desktop-2.6.1-x86_64.iso` | 12377 / 39601 / 39602 | Alpine Live ISO，启动 GuestTool、X11 桌面组件与引导模式解析 |

辅助组件：

- `otci-imgservice`：镜像仓库与虚拟机管理服务（60088，58 条 API 路由）。
- `otci-upgrader`：服务器系统升级 / 回滚服务（60180，TLS，11 条 API 路由）。
- `otci-network`：服务器配网工具（静态 / DHCP，Alpine `/etc/network/interfaces`）。
- `otci-tci`：TCI 镜像管理（服务端 `create`/`diff`/`restore`，镜像目录 `/data/tci`）与终端虚拟盘驱动 + kexec 透明计算引导，术语见 [docs/TCI.md](docs/TCI.md)。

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
│  ├─ console/             控制台实现（193 路由、Web UI、30 表 SQLite）
│  ├─ imgservice/          镜像服务实现（58 路由、目录/镜像/版本/镜像组/VM/VNC）
│  ├─ upgrader/            升级服务实现（11 路由、任务/事件/日志/回滚/签名校验）
│  ├─ guesttool/           GuestTool 代理、Ability、引导模式判定
│  ├─ network/             配网校验与配置生成
│  └─ routes/              由 API 清单生成的 193 + 58 + 11 条路由表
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
| `OTCI_DHCP_LISTEN` | `0.0.0.0:67` | 内置 DHCP 服务监听地址（需要特权端口权限） |
| `OTCI_TFTP_LISTEN` | `0.0.0.0:69` | 内置 TFTP 服务监听地址 |
| `OTCI_PXE_HTTP_LISTEN` | `0.0.0.0:18923` | PXE HTTP 文件服务监听地址 |
| `OTCI_CLOUD_URL` | 空 | 反向隧道服务端地址（`ws://host/tunnel`） |
| `OTCI_CLOUD_TOKEN` / `OTCI_CLOUD_ID` | 空 / 主机名 | 隧道鉴权令牌 / 节点 ID |
| `OTCI_CLOUD_TUNNELS` | `console=127.0.0.1:33633` | 隧道映射 `name=host:port,...` |
| `OTCI_CLOUD_EVENT_URL` / `OTCI_CLOUD_SYNC_URL` | 空 | 云端 SSE 事件流 / 同步接口地址 |
| `OTCI_DISTRIBUTE_DIR` | `<dataDir>/distribute` | 镜像下发任务的本地目标根目录 |

控制台 API 使用 `{code:"000000",message:"ok",data:...}` 响应封套；登录后通过 `Cookie: otci-token` 或 `token` 请求头鉴权。`/api/runmode`、`/open/*`、`/device/register` 等公开路由与其余 `/api/*` 的鉴权边界与原始行为一致。

### GuestTool 命令

```bash
otci-guesttool serve                               # 启动信令 WS、本地 API、Ability
otci-guesttool info                                # 输出设备信息 JSON
otci-guesttool restore                             # 写 /cow/.tci_pending_reset、efivar BootHostForceOnce=1；开启真实动作时删除 *.diff
otci-guesttool restore-apply                       # 清理差分文件并清除 pending reset 标志（启动脚本用）
otci-guesttool reset                               # 仅写 pending reset 标志
otci-guesttool efivar list|get <name>|set <name> <value>  # 读写 efivarfs（不可用时回退 JSON 镜像）
otci-guesttool switch-image --version-id v1 --alias win11
otci-guesttool bootmode --bootenv 1 --guest-status 0 --pending-reset
otci-guesttool mode                                  # 查看当前运行模式（linked / standalone）
otci-guesttool mode standalone                       # 选择单机模式（写入 <配置目录>/mode）
otci-guesttool mode linked                           # 选择联动模式（需配置控制台地址）
```

终端真实开关机、差分清理等动作默认是 dry-run（记录状态并返回 accepted）；只有显式设置 `OTCI_GT_ALLOW_SYSTEM_ACTIONS=1` 才会执行宿主命令。EFI 变量默认写入 `/sys/firmware/efi/efivars`（可用 `OTCI_GT_EFIVARS_DIR` 覆盖），efivarfs 不可写时仍保留 `<dataDir>/state/efivars.json` 镜像。

### 双 OS 槽位（OS1 / OS2）

客户端与服务器都有两个 OS 槽位。客户端镜像放在 `/mnt/disk/os1.qcow2`、`/mnt/disk/os2.qcow2`（或任意 `*.qcow2`），活动槽位记录在 `/mnt/disk/config/active-slot`：

- `otci-guesttool slot` 查看槽位状态；`otci-guesttool slot os1|os2` 切换下一启动槽位。
- 启动时 `boot-prepare.sh` 按活动槽位优先挂载，实现“更新写入非活动槽、切换后下次启动生效”。
- GuestTool 方法 `method.device.get.slots` / `method.device.switchSlot`；控制台设备列表返回 `activeSlot`、`slots`（来自终端上报）。

### 云桌面运行模式：联动 / 单机

云桌面镜像启动时可选择两种模式，均可正常运行：

| 模式 | 行为 | 选择方式 |
|---|---|---|
| 联动（linked） | 向控制台注册并心跳（`/device/register`，60s）；信令 `:12377/signal` 监听 `0.0.0.0`，接受控制台下发的指令；跟随服务器下发的 `bootenv` 与镜像 | GRUB 首项 `MisakaOS Desktop … (linked)`（内核参数 `otci.mode=linked`） |
| 单机（standalone） | 不联系任何服务器；本地 API `:39601` 与 Ability `:39602` 照常工作；信令只监听 `127.0.0.1:12377`；`/mnt/disk` 存在本地 QCOW2 时直接挂载并 kexec 启动该镜像，否则停留在桌面系统 | GRUB 第二项 `MisakaOS Desktop … (standalone)`（`otci.mode=standalone`），或 `otci-guesttool mode standalone` |

模式优先级：环境变量 `OTCI_GT_MODE` > 内核参数 `otci.mode=` > 数据盘 `/mnt/disk/config/mode` > `/etc/otci/mode` > 默认值；联动模式缺少控制台地址时自动回退为单机，保证无服务器也能用。控制台地址优先级：`OTCI_GT_CONSOLE_URL` > 内核参数 `otci.console=` > `/mnt/disk/config/console.url` > `/etc/otci/console.url`（构建时可用 `OTCI_CONSOLE_URL=... bash build/desktop-system/build.sh` 预置）。

## 服务器系统与云桌面系统（Alpine Linux）

构建产物：

- `dist/server/opentci-server-<version>-x86_64.iso`、`opentci-server-rootfs-<version>-x86_64.tar.gz`
- `dist/desktop/opentci-desktop-<version>-x86_64.iso`、`opentci-desktop-rootfs-<version>-x86_64.tar.gz`

镜像组成：

- 基础：Alpine minirootfs（`latest-stable`）+ `linux-virt` 内核 + OpenRC。
- 系统名称：发行标识为 **MisakaOS**（`/etc/os-release` 中 `NAME="MisakaOS Server/Desktop"`、`ID=misakaos`/`misakaos-desktop`、`ID_LIKE=alpine`），默认主机名 `misakaos-server` / `misakaos-desktop`；底层仍是 Alpine Linux。
- 服务器系统必需包：`alpine-base openrc busybox-extras ca-certificates curl iproute2 linux-virt qemu-system-x86_64 qemu-img ovmf util-linux e2fsprogs dosfstools parted shadow openssh openssl iptables ip6tables ifupdown-ng kmod`；可选 `samba nbd`。另内置 `k3s` 二进制（`OTCI_K3S_VERSION` 默认 `v1.30.4+k3s1`，带 sha256 校验与 `kubectl`/`ctr`/`crictl` 软链）和 OpenRC 单元 `k3s`；PXE 引导文件（`vmlinuz`、`initrd.gz`、`grub.cfg`）预置在镜像的 `/data/console/pxe/tftp-root/`，控制台启动 PXE 后即可直接 TFTP 提供。
- 云桌面 GRUB 菜单项：`MisakaOS Desktop <版本> (linked)`（默认）与 `(standalone)`（GRUB 字体无中文字形，菜单项只用 ASCII），另含 `(TCI UEFI QCOW2)`。
- 云桌面系统必需包：`alpine-base openrc busybox-extras ca-certificates curl iproute2 linux-virt qemu-img device-mapper kexec-tools e2fsprogs dosfstools parted ntfs-3g shadow openbox xorg-server xinit x11vnc xterm openssh openssl ifupdown-ng kmod`；可选 `nbd xf86-video-* dbus`。**终端镜像不含 `qemu-system-x86_64`（无本地虚拟化层，见 [ADR-0001](docs/adr/0001-terminal-boot-and-virtualization-boundary.md)）**：`qemu-img`/`qemu-nbd` 只把 QCOW2 映射为块设备（`dmsetup`），`kexec` 或 `OTCIBOOT.EFI` 直接启动 Guest；`x11vnc` 不进入默认镜像，仅构建时设置 `OTCI_DESKTOP_DEBUG_VNC=1` 才安装供 CI 抓帧（ADR-0004）。
- 引导方式：完整 rootfs 打包进 initramfs（`rdinit=/sbin/init`），GRUB 生成可引导 ISO；桌面 ISO 内核参数带 `bootenv=1`、`kexec_load_disabled=0`、`lockdown=none`（Alpine 硬化内核默认禁用 kexec），可通过 GRUB 菜单改为 `2`（升级）/`3`（安装）/`7`（还原），另含 `TCI UEFI QCOW2` 菜单项链式加载 `OTCIBOOT.EFI`。
- 安装到本地磁盘：服务器与云桌面镜像都带 `otci-install`。从 ISO 启动后在终端执行 `otci-install /dev/sdX`（加 `--yes` 免确认）：自动 GPT 分区（1M BIOS 启动 + 256M ESP + 根 ext4）、拷入 rootfs、`mkinitfs` 生成 initramfs、安装 GRUB（UEFI `--removable` + BIOS 兜底），写入按 UUID 的 fstab 与本地磁盘 `grub.cfg`（桌面含联动/单机两个菜单项）。之后可从磁盘直接启动，不再需要 ISO。失败/中断时脚本用 trap 卸载已挂载分区。
- 多系统共存（2、3、…、n 个系统）：`otci-install --yes --root-part /dev/sdXn --esp-part /dev/sdXm` 只格式化指定根分区，不重建分区表、不写 MBR、不动 `\EFI\BOOT` 和其它系统的 loader。每个系统装自己的 loader 到 ESP `\EFI\misakaos\grubx64.efi`，并把一条按根分区 UUID 索引的菜单项追加到共享菜单 `\EFI\misakaos\menu.cfg`；各系统根分区自己的 `grub.cfg` 只是 `configfile` 指向该共享菜单，所以安装第 2…n 个系统后菜单里会累积所有条目标。再用 `efibootmgr -c` 添加一条 `MisakaOS` 固件启动项（不改动其它启动项与顺序）。无参数运行 `otci-install` 会列出磁盘与全部分区（名称/大小/文件系统/标签/UUID）供选择。
- 服务器系统 OpenRC 服务：`otci-firstboot`（创建 `/data/*`、生成共享 token、挂载 efivarfs）、`otci-imgservice`、`otci-upgrader`、`otci-console`。
- 云桌面系统 OpenRC 服务：`otci-bootmode`（解析 `bootenv` 与 pending reset，输出 `/run/otci/boot-decision.json`）、`otci-guesttool`。
- 终端主界面（kiosk）：tty7 上的 X 会话用 luakit 全屏显示 `http://127.0.0.1:39601/shell`（服务端渲染：品牌/设备信息面板/镜像卡片/底部 5 键），无激活横幅。
- 图形安装界面（Live 介质）：未安装（无 `/etc/otci/installed`）时 tty7 同一 kiosk 会话显示 `http://127.0.0.1:39601/install`（服务端渲染，风格同主界面：深蓝渐变/半透明圆角面板/底部圆形按钮）：列出可安装整盘（跳过 removable 介质）→ 确认清空 → 进度条 + `otci-install` 日志尾 → 完成/失败；`立即重启` 前用 `efibootmgr -n` 把下次 UEFI 启动指到已装的 `MisakaOS` 项（U 盘/光盘没拔也能进硬盘系统）。`/install/op?op=start|reboot|poweroff`。CLI `otci-install` 仍可用；不再有 TUI。
- 品牌客制化：`/etc/otci/branding.json`（或 `OTCI_BRANDING_FILE`）可选键 `product`、`title`、`edition`、`accent`（主色）、`logo`（内联 SVG 或 SVG 文件路径），`/shell` 与 `/install` 都读取；默认是中性的「OpenTCI 云桌面 / OpenTCI 云桌面系统 V<编译版本>」+ 立方体图标，不含任何厂商 Logo；`<编译版本>` 取 `internal/common.BuildVersion`（CI 由 tag `vX.Y.Z` 或默认 `2.6.1` 通过 `-ldflags -X` 注入，与镜像 `VERSION_ID` 同源），`branding.json` 的 `edition` 仍可显式覆盖。
- Windows 客机侧 GuestTool 属于 qcow2 里的 Windows 系统：用 `build/guesttool/inject-qcow2.sh <image.qcow2> <otci-guesttool.exe>` 离线注入（复制到 `C:\Program Files\OpenTCI\guesttool`、Startup 启动项、`HKLM\...\Run` 注册表项合并），不在 Linux 宿主镜像里。
- 默认网络：`eth0` DHCP；静态/DHCP 配网使用 `otci-network`：

```bash
otci-network detect
otci-network apply --method static --nic eth0 --address 192.168.10.20 --prefix 24 --gateway 192.168.10.1 --dns "223.5.5.5,1.1.1.1"
otci-network status
```

本地校验（Linux 主机、root、无需容器，直接在宿主 chroot 构建）：

```bash
sudo apt-get install -y grub-pc-bin grub-efi-amd64-bin xorriso mtools dosfstools cpio xz-utils
sudo -E env OTCI_VERSION=2.6.1 bash build/server-system/build.sh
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
| 控制台 | 193 | `internal/console` 测试逐条校验注册数 = 路由表条目数，并覆盖登录、配置、设备、分组、策略、镜像上传、任务、上传下载、日志导出 |
| 镜像服务 | 58 | `internal/imgservice` 测试逐条校验路由可解析，并覆盖目录/文件/镜像/版本/镜像组版本链/克隆/回滚/VM 生命周期 |
| 升级服务 | 11 | `internal/upgrader` 测试逐条校验路由，并覆盖鉴权、ZIP 上传校验、任务阶段/日志/SSE、二次升级与回滚 |
| GuestTool | 信令 WS + 本地 API + Ability | 测试覆盖引导模式表、设备/还原/切换镜像/镜像枚举、HTTP/RPC、WebSocket 命令与 Ability 软件活动接口 |

更细的模块与行为说明见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)，兼容性与边界见 [docs/COMPATIBILITY.md](docs/COMPATIBILITY.md)，架构决策见 [docs/adr/README.md](docs/adr/README.md)（终端不引入本地虚拟化层、下发链路、双模式语义、管理面/计算面分离、版本回滚、安全基线）。

## 系统级能力（真实服务）

- **DHCP / TFTP / PXE**：`internal/pxe` 实现 DHCPv4（DISCOVER/OFFER/REQUEST/ACK/NAK/RELEASE/INFORM，含 PXE 66/67/next-server 选项与租约表）与 TFTP（RRQ、blksize/tsize 协商、路径越界拒绝）。控制台 `POST /api/dhcp/start|end`、`/api/pxe/start|stop` 真实监听端口（默认 67 / 69 / 18923，可用 JSON 的 `listen`、`tftpListen`、`httpListen` 覆盖），PXE 同时启动 HTTP 文件服务。
- **反向隧道 / 云端 SSE**：`internal/tunnel` 实现 WebSocket 反向隧道客户端与中继服务端（`/tunnel` 注册、`/relay/{clientId}/{tunnel}/...` 反向代理）。`POST /api/frpc/start` 建立连接（JSON 或 `OTCI_CLOUD_*` 配置），`GET /api/cloud-sse/status` 返回真实连接状态，`POST /api/cloud-sse/connect` 在配置 `OTCI_CLOUD_EVENT_URL` 时订阅云端 SSE 并广播到控制台事件总线。
- **同传 / P2P 传输**：`internal/transfer` 提供 UDP 组播/单播同传（`SendFile`/`Listen`，分块包 + SHA-256 校验）与 HTTP 分片 P2P（`BuildManifest`/`Handler`/`Fetch`，逐块校验、坏种子自动换源、整文件校验）。`POST /api/celink/start` 带 `path` 时真实发送，`/api/celink/speed` 返回实时速率；`/api/image/task/distribute/start` 在源文件存在且配置 `targetDir`/`OTCI_DISTRIBUTE_DIR` 时执行真实文件复制与校验。
- **k3s 真实激活**：升级服务在 `OTCI_UPG_EXECUTION=1` 时将 `deployment.yaml` 写入 `OTCI_UPG_MANIFEST_PATH`、把 `image.tar` 复制到 `OTCI_UPG_IMAGES_DIR`（存在 `k3s` 时执行 `k3s ctr images import`）、通过 `rc-service k3s restart` / `systemctl restart k3s`（或 `OTCI_K3S_RESTART_CMD`）重启，并轮询 `OTCI_UPG_HEALTH_URL`（默认 `http://127.0.0.1:60088/hello`）确认健康；失败则任务失败且不切换版本，回滚同样重新激活并做健康检查。服务器系统 OpenRC 单元已设置上述变量。
- **UEFI 直启 QCOW2**：`OTCIBOOT.EFI`（`build/uefi/`）由固件启动，内置 QCOW2（含差分 backing）与 FAT16/32 读取器，直接从 Guest 镜像加载 `\EFI\BOOT\BOOTX64.EFI`；`Test UEFI QCOW2 Boot` 工作流在 OVMF 中实际验证。
- **真机验证工作流**：`Test VM (QEMU/OVMF)` 在 QEMU+OVMF 中启动服务器/云桌面 ISO，实测控制台、`otci-tci` 镜像管理、k3s 启动/镜像导入/重启、`efivarfs` 读写、组播自测与 kexec 切换。
- **协议跟进**：请求签名改用 `MD5(method&params&ts&pcdm)`；GuestTool 新增 `/super_connect`（AES-256-ECB + base64 + 签名应答）、`12376/signal` 本地 UI 信封（回复 `code:"000000"`，`method.imageImport.*`、`method.image.load`、`method.sysInfo`、`method.restoreMode.get`、`method.system.*`、`method.property.config.*`、`PCActive.GetIsActive`（恒为已激活，无激活门控）与 `method.imageImport.progress` 进度推送）、`12378` 磁盘镜像 HTTP 目录、`diskvar` 磁盘变量块（LBA 999）；`otci-guesttool diskvar` 可读写。
- **服务器 → 终端镜像下发（端到端）**：`POST /api/image/task/distribute/start` 在源文件存在且给出设备时，经持久信令连接下发 `method.image.downloadImage {url,name,sha256,size}`（`url` 为控制台 `/download?path=images/<name>`，可用 `OTCI_CONSOLE_PUBLIC_URL` 覆盖主机）；GuestTool 异步下载到 `/mnt/disk/.<name>.part`、校验 SHA-256、落盘并写 `current-image.json` + `BootGuestOS=1`，`boot-prepare.sh` 下次启动优先使用该镜像；`method.image.downloadStatus` 查询状态，`method.image.rollback` 回到上一版。下载按 4 MiB 分片、4 并发，支持 `urls` 多源与断点续传（无 `Range` 回退单流）。`otci-tci diff` 可逐层叠加多级差分链（顶层 `.diff.qcow2` 可直接 attach/boot，`restore` 逐层回退）。设计见 [ADR-0002](docs/adr/0002-server-to-terminal-image-delivery.md)、[ADR-0005](docs/adr/0005-image-version-and-rollback.md)。
- **真机验收**：在目标物理机上运行 `sh build/vmtest/hw-acceptance.sh`（固件/efivarfs/kexec/nbd/无 hypervisor/网卡/多级差分链），全过输出 `HW-ACCEPTANCE-OK`。CI 另有 `Cross-VM image delivery` 步骤验证控制台跨 VM 向终端推送 48 MiB 镜像并校验落盘（`CROSS-VM-PUSH-OK`）。
- **终端指令常驻连接**：控制台按设备 IP 维护到 GuestTool `:12377/signal` 的持久 WebSocket 连接池，`POST /api/devices/command` 同步下发并等待终端应答（5 秒超时），结果写入返回项（`delivered`、`method`、`result`/`message`）与审计；端口可用 `OTCI_DEVICE_SIGNAL_PORT` 覆盖。`/api/device/net-refresh` 与 `/api/device/clear-tci-recyclebin` 也走同一连接真实下发 `method.device.net.refresh` / `method.device.clear.tci.recyclebin`。
- **控制台图形界面**：`internal/console/web/index.html` 为密码登录页 + 首次初始化向导（系统概述 → 设置管理员密码 → 完成，写入用户偏好 `setupDone`）+ 管理界面（概览/终端/分组/镜像/计划策略/网络服务/用户与角色/审计/系统设置，全部对接真实 API）。`/console` 也可直达管理界面。
- **安装界面（Live ISO）**：未检测到 `/etc/otci/installed` 时控制台 `GET /` 返回安装向导 `internal/console/web/install.html`：从 `/sys/block` 列出整盘 → 确认清空提示 → 调用 `otci-install --yes /dev/sdX` 异步执行并轮询 `/install/api/status` 实时日志 → 完成后 `/install/api/reboot` 重启；接口 `/install/api/{disks,status,start,reboot}` 位于路由表之外、无需登录，安装完成后返回 409。
- **GuestTool 对齐原厂范围**：RE 清单 115 个 `method.*` 全部显式实现（未知方法报错；第 16 轮认定 `method.shareDatafsType` 是死字面量、不是方法）；`method.image.synchronousTransfer.*` 接 `internal/transfer` 实现终端间同传（HTTP 分片种子/UDP 组播，`confirmReceive` 切为当前镜像）；内嵌 Web UI（`http://127.0.0.1:39601/`：首页/镜像/同传/网络/水印/系统设置，走 `/rpc`）；Windows 客机侧以 `GOOS=windows` 构建并提供 `build/guesttool/install-windows.ps1`，CI `windows-agent` job 实跑（`WINDOWS-AGENT-OK`）。

## 安全说明

- 控制台默认账号 `admin / admin` 仅用于初始部署，请通过 `OTCI_ADMIN_PASSWORD` 或登录后修改密码。
- 控制台与升级服务共享令牌位于 `<dataDir>/upgrader-auth/client-token`，升级服务首次启动自动生成自签 TLS 证书。
- 升级包签名校验使用 `OTCI_UPG_KEYS_DIR` 下的 Ed25519 公钥（`.pem`/`.pub`）；默认允许未签名包，设置 `OTCI_UPG_REQUIRE_SIGNATURE=1` 可强制验签。
- 本实现不含任何激活码/授权校验逻辑：所有功能免费开放，无激活码、无试用期、无功能门控；不包含任何原始厂商的激活码算法、硬编码密钥或证书。
