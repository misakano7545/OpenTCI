# OpenTCI 架构说明

## 1. 组件与端口

```
                        ┌──────────── 浏览器 / Web UI ────────────┐
                        │        http://<console>:33633          │
                        └───────────────────┬────────────────────┘
                                            │ HTTP / SSE
┌────────────────────────── 服务器系统（Alpine Linux） ──────────────────────────┐
│ OpenRC: otci-firstboot → otci-imgservice → otci-upgrader → otci-console      │
│  ├ otci-console    :33633  （hosted 模式调用镜像服务/升级服务）               │
│  ├ otci-imgservice :60088  （镜像/版本/镜像组/VM/VNC/文件，SQLite + 本地存储） │
│  ├ otci-upgrader   :60180  （TLS，包上传/升级任务/事件/回滚）                 │
│  └ qemu-system-x86_64       （可选，镜像管理会话与 VM 运行）                  │
└──────────────────────────────────────────────────────────────────────────────┘
        ▲ 60088（镜像 API / VNC）              ▲ 60180（升级 API，token 鉴权）
        │                                      │
┌───────┴────────────── 控制台独立部署 / 服务器上的控制台 ─────────────────────┐
│ otci-console + 本地镜像仓库（<dataDir>/images）、上传、任务、策略、Web UI     │
└──────────────────────────────────┬───────────────────────────────────────────┘
                                   │ 指令：WebSocket /signal（签名可选校验）
┌──────────────────────────────────┴──────────── 云桌面系统（Alpine Linux） ────┐
│ OpenRC: otci-bootmode → otci-guesttool                                        │
│  ├ otci-guesttool  :12377 信令 WS、:39601 本地 API、:39602 Ability            │
│  ├ Xorg + openbox + luakit：全屏 kiosk 显示 guesttool 的 /shell 主页（x11vnc    │
│  │  仅 OTCI_DESKTOP_DEBUG_VNC=1 构建）                                          │
│  └ 数据目录：/mnt/disk、/mnt/disk/config、/cow、/var/lib/otci-guesttool       │
└───────────────────────────────────────────────────────────────────────────────┘
```

## 2. 控制台 `otci-console`

- 路由：193 条，按分组覆盖登录、系统信息、座位编号、配置、自定义脚本、看板、设备发现与指令、计划策略、资产、分组目录/分组树、镜像仓库与任务、同传状态、PXE/DHCP、FRP/云端 SSE、websockify/VNC、网盘、用户/角色/偏好、水印、审计、开放接口、拓扑、日志导出、上传下载。
- 存储：SQLite（`<dataDir>/local.db`），初始化时创建 30 张业务表（`internal/console/schema.sql`）；会话保存在内存，初始管理员 `admin`，密码由 `OTCI_ADMIN_PASSWORD` 或默认值初始化。
- 鉴权：登录后写 `otci-token` Cookie（24h 滑动过期），支持 `token` 请求头；`/api/*` 默认要求登录，`/api/runmode`、`/open/*`、`/device/register` 等保持公开。
- 指令签名：`POST /api/devices/command` 可选校验 `sign = MD5hex(method + "&" + compactJSON(params) + "&" + timestamp + "&pcdm")`（params 紧凑排序、空/非法→`{}`），时间窗 ±180 秒；与终端 `super_connect` 请求签名同一算法。
- 镜像任务：内存任务池（distribute / local-distribute / upload-to-server / clone），进度事件经 `/sse` 推送；hosted 模式下按配置转发到 `otci-imgservice`。
- Web UI：内嵌静态前端（`internal/console/web/index.html`）——密码登录界面、首次初始化向导（写入用户偏好 `setupDone`）、侧栏管理界面（概览、终端管理、分组管理、镜像管理、计划策略、网络服务、用户与角色、审计日志、系统设置），页面数据全部来自真实 API；`/console` 直达管理界面。
- 内置安装页面：Live 启动（无 `/etc/otci/installed`）时 `GET /` 返回 `internal/console/web/install.html`，通过 `GET /install/api/disks`（读 `/sys/block`）、`POST /install/api/start`（`otci-install --yes <disk>`，异步捕获输出）、`GET /install/api/status`、`POST /install/api/reboot` 完成选盘→确认→进度→重启；这组 `/install/api/*` 特殊路径不在 193 条业务路由表内，未安装时无需登录，已安装返回 409。
- 系统集成：PXE/DHCP/FRP/云端 SSE 等以状态与配置文件方式编排（`<dataDir>/pxe/runtime-context.json`、`<dataDir>/dhcp-config.json`），Websockify 为真实 WebSocket→TCP 代理；镜像编辑分享写入 `image_edit_shares` 表；日志导出生成本地 ZIP。
- 镜像下发：`hDistributeStart` 在源文件存在且给出设备时，通过设备信令池向终端发 `method.image.downloadImage`（`/download?path=images/<name>` + SHA-256），任务记录逐设备 `delivered`/`transferId`；给出 `targetDir`/`OTCI_DISTRIBUTE_DIR` 时保留本地目录复制。终端按 4 MiB 分片、4 并发拉取（`urls` 多源、分片复用即断点续传，无 `Range` 回退单流）。设计依据 [ADR-0002](adr/0002-server-to-terminal-image-delivery.md)。

## 3. 镜像服务 `otci-imgservice`

- 路由：58 条，覆盖 hello、审计、文件（列表/上传/详情/删除）、目录（CRUD/树/移动）、镜像（CRUD/克隆）、版本（CRUD/保存）、镜像组（CRUD/克隆/取消克隆/回滚/移动/进度/下载状态/版本校验）、镜像组版本（CRUD/注册/保存/共享开关）、虚拟机（列表/创建/详情/删除/启停/暂停/恢复/重启/共享目录）与 VNC WebSocket 代理。
- 存储：SQLite（`<dataDir>/imgservice.db`）；文件 blob 位于 `<storageDir>/files/<uuid>`；VM 共享目录 `<dataDir>/share`。
- 虚拟机：配置 `OTCI_QEMU_BIN` 且可执行时，启动/重启会真实拉起 QEMU（`-vnc 127.0.0.1:1`、user-net），否则以状态机记录（`qemu_pid=0`）。仅用于镜像管理/校验会话，**不是**云桌面交付路径（[ADR-0004](adr/0004-management-compute-plane-separation.md)）。
- VNC：`GET /vnc_server` 在 WebSocket 升级后连接 `OTCI_VNC_HOST`（默认 `127.0.0.1:5901`）并双向转发；非 WebSocket 请求返回服务信息。
- 鉴权：面向受信管理网络；控制台/终端调用时携带 `token` 头。部署时请置于受控网络或反向代理之后。

## 4. 升级服务 `otci-upgrader`

- 路由：11 条，覆盖 `/upgrade`、`/upgrade/package`、`/upgrade/rollback`、`/upgrade/status`、`/upgrade/version`、`/upgrade/task`、`/upgrade/task/{taskId}`、`/upgrade/task/{taskId}/progress`、`/upgrade/task/{taskId}/logs`、`/upgrade/task/{taskId}/logs/download`、`/upgrade/task/{taskId}/events`（SSE）。
- 鉴权：`token` 请求头（或 `Authorization: Bearer`），取值来自 `OTCI_UPG_CLIENT_TOKEN_FILE` 指向的原始令牌文件，或 `OTCI_UPG_TOKEN_FILE` 中的 `tokens` 列表；未配置令牌来源时只允许回环地址。
- TLS：默认自签证书（`OTCI_UPG_TLS_CERT`/`KEY`），可通过 `OTCI_UPG_NO_TLS=1` 关闭用于本地调试。
- 升级流程：校验 ZIP 结构/路径穿越 → 可选 Ed25519 验签（`manifest.json` + `signature.ed25519`）→ 解压到 `releases/<id>` → 解析 `manifest.json` 的版本与镜像 → 记录 release → 可选执行 k3s 激活（`OTCI_UPG_EXECUTION=1`，否则仅暂存）→ 更新 `installation` 当前/上一版本 → 完成。每阶段写入事件与日志表，失败时清空活动任务并记录 error。
- 回滚：交换 `installation` 当前/上一版本并生成回滚任务；无基线返回 code `500705`。

## 5. GuestTool `otci-guesttool`

- 双 OS 槽位：`/mnt/disk/os1.qcow2` 与 `os2.qcow2`，活动槽位存于 `/mnt/disk/config/active-slot`；`otci-guesttool slot [show|os1|os2]`，设备方法 `method.device.get.slots`、`method.device.switchSlot`；`boot-prepare.sh` 优先挂载活动槽镜像，控制台设备列表透出 `activeSlot`/`slots`。
- 运行模式：`linked`（联动，向控制台注册/心跳，信令监听 `0.0.0.0:12377`）与 `standalone`（单机，不联系服务器，信令仅 `127.0.0.1:12377`，本地 QCOW2 直接 kexec 启动）。解析顺序 `OTCI_GT_MODE` > `otci.mode=` 内核参数 > `/mnt/disk/config/mode` > `/etc/otci/mode` > 默认；联动缺少控制台地址时回退单机。控制台地址来自 `OTCI_GT_CONSOLE_URL`、`otci.console=`、`/mnt/disk/config/console.url`、`/etc/otci/console.url`。`otci-guesttool mode [show|linked|standalone]` 查看/切换。

- 信令 WebSocket：`ws://<ip>:12377/signal`，处理 `{id, method, params, timestamp, sign}`，返回 `{id, method, code, message, result, data}`。
- `ws://<ip>:12377/super_connect`：加密通道，帧为 `{"data":"<base64>"}`，明文为请求信封 JSON；AES-256-ECB + PKCS#7，base64；密钥 `OTCI_GT_AES_KEY`（默认 `115a586d194b437ca8fe7adbe518bc73`）；应答带 `sign = MD5(method&params&ts&pcdm)` 并同样加密回传。
- 本地 UI WebSocket：`ws://127.0.0.1:12376/signal`（`OTCI_GT_LOCALWS_ADDR`），信封 `{messageId,traceId,method,param,timestamp,sign}`，回复 `{messageId,traceId,code:"000000",message:"success",data}`；支持 `method.imageImport.listUDiskImages`、`method.imageImport.import` / `diskSpace`、`method.image.load`（选定镜像并置 `BootGuestOS=1`）、`method.sysInfo`、`method.restoreMode.get`、`method.device.get.bootMode`、`method.system.{getNetworkConfig,networkState,switchOS}`、`method.property.config.{get,set,batch.set,clear}`、`PCActive.GetIsActive`（恒返回 `IsActive=true, activeStyle=2`），导入后推送 `method.imageImport.progress` 事件（`param.transfer.{transferId,transferType,alreadyTransSize,progress,speed,state}`）。
- 文件 HTTP 目录：`0.0.0.0:12378`（`OTCI_GT_FILE_ADDR`）直接列出 `/mnt/disk`，对应已安装桌面系统实测端口表。
- 磁盘变量区（`diskvar`）：绕过 efivarfs 的控制器变量块，位于磁盘 LBA 999（512 字节，头部 64 字节魔数 `OpenTCIVarBlock!`×4），字段偏移与 EFI 变量同名（`BootGuestOS`@0x40 … `ActiveFlag`@0x90）。`OTCI_GT_DISKVAR_DEV=/dev/sda` 时，efivarfs 不可用则由该块读写；`otci-guesttool diskvar [list|get|set]`。
- 本地 API：`:39601` 提供 `/health`、`/api/v1/device`、`/api/v1/disk`、`/api/v1/platform`、`/rpc`，内嵌的 GuestTool 管理页 `/`（`internal/guesttool/web/index.html`：首页/镜像/同传/网络/水印/系统设置，全部走本地 `/rpc`），以及终端主界面 `/shell`（`shell.go` 服务端渲染：品牌「OpenTCI 云桌面」、右上设备信息面板、中央「OpenTCI 云桌面系统 V<编译版本，即 common.BuildVersion，CI 由 -ldflags 注入>」镜像卡片（共 N 个镜像 / 启动 / 管理，无镜像时提示联系管理员）、底部 管理员/网络/设置/关于/电源；`/shell/op?op=start|reboot|poweroff`）。桌面 X 会话以 luakit 全屏加载 `/shell`（`root/.config/luakit/userconf.lua` 隐藏标签栏并强制全屏）。Live 介质（无 `/etc/otci/installed`）同一会话加载 `/install` 图形安装界面（`install.go`：磁盘列表/确认/进度/完成，`/install/op?op=start|reboot|poweroff`），`OTCI_BRANDING_FILE` 或 `/etc/otci/branding.json` 可改 `product/title/edition/accent/logo`（`branding.go`）。
- 同传：`method.image.synchronousTransfer.*` 接到 `internal/transfer` —— `receive` 走 HTTP 分片种子（`seeds`）或 UDP 组播监听（默认 `239.10.10.10:47777`），完成后 `confirmReceive` 提升为当前镜像并置 `BootGuestOS=1`；`startSend`/`stopSend` 用组播/单播发送，`progress`/`cancel`/`seed.strategy`/`celinkPause` 记录并查询状态（`<dataDir>/state/sync.json`）。
- 传输取消：`method.image.interruptTransfer` / `method.imageImport.cancel` / `method.transfer.progress.cancel` 写取消标记，下载/导入在进度回调处中止并清理分片（状态 `cancelled`）。
- Windows 客机侧：同一二进制以 `GOOS=windows` 构建（`build/guesttool/install-windows.ps1` 注册开机计划任务与防火墙端口），默认目录改为 `%ProgramData%\OpenTCI\guesttool`，`diskSpace`/`memoryBytes` 走 kernel32，重启/关机走 `shutdown.exe`；CI `windows-agent` job 在 `windows-latest` 上实跑并断言本地 API/Web UI/RPC/同传（`WINDOWS-AGENT-OK`）。
- Ability：`/software_activity/api/v2/activity`、`/api/v3/activity`、`/api/v3/activity/fetch/boot_software`、`/api/v3/boot/fetch`、`/api/v3/software/info`、`/api/v3/icon/get_by_software`、`/api/v3/ping`；软件目录启动时从 dpkg/apk 数据库扫描（或回退 `/usr/bin`），软件活动/启动记录写入 `software_activity.db`。
- 方法空间：实现 `method.baseInfo`、`method.diskSpace`、`method.device.hardware.info`、`method.device.property.get`、`method.device.policy.get/config`、`method.device.reboot/shutdown`、`method.device.restore`、`method.device.restore.defaultSetting`、`method.device.rename`、`method.device.synctime`、`method.device.set.restore.mode`、`method.device.clear.tci.recyclebin`、`method.device.switch.image`、`method.image.get.imageList`、`method.image.downloadImage`、`method.image.defrag/delete.image.diff/RestoreImageWhiteList`、`method.filetransfer.pushFile.*`、`method.deviceCode.*`、`method.common.*`、`method.bindInfo.get`、`method.command.istci` 等 —— RE 清单的 115 个 `method.*` 全部有显式实现（`method.shareDatafsType` 第 16 轮定性为非方法）（`agent.go`/`observed.go`/`re_methods.go`/`methods_extra.go` 的方法表），未知方法名返回错误（无兼容兜底）。
- 引导模式：`bootmode.go` 实现 `bootenv` 1/2/3/6/7 与 EFI 标志（`BootGuestOSStatus=1` → `--Fix`、`BootHostForceOnce=1` → `--UpdateOS`、`CtrlF5Status=1` → 还原、pending reset → `reset-terminal-boot`、`BootGuestOS=1` → GuestOS）的纯函数判定，CLI 与桌面 init 脚本共用。
- 状态：EFI 标志、当前镜像选择、策略、还原请求保存在 `<dataDir>/state/*.json`；pending reset 写入 `<cowDir>/.tci_pending_reset`。

## 6. 配网 `otci-network`

- 校验：方法（dhcp/static）、网卡名、单播 IPv4、前缀 0-32（或点分掩码）、网关非本机且与地址同子网、DNS 拆分去重。
- 应用：备份现有 `/etc/network/interfaces` 到 `/var/lib/otci-network/backups/<时间>/`，原子写配置与 `resolv.conf`，调用 `ip`/`ifdown`/`udhcpc`（dry-run 不执行），写 `/etc/otci/.network-configured`。
- `--root`/`OTCI_NET_ROOT` 可用于测试或镜像内 chroot；`--dry-run` 只校验并写文件。

## 7. 系统级模块实现

- `internal/pxe`：DHCPv4 服务（地址池/租约/NAK/PXE 选项，广播与中继回复，SO_BROADCAST 启停）与 TFTP 服务（OACK、blksize/tsize、重传、越界拒绝）。控制台 `/api/dhcp/*` 与 `/api/pxe/*` 直接启动这些监听器，并把实际监听地址写入 `pxe/runtime-context.json`。
- `internal/tunnel`：`Client` 通过 `/tunnel` 注册隧道名称并接收 `open/data/close` 帧，连到本地 `name -> host:port`；`Server` 提供 `/relay/{clientId}/{tunnel}/...` 的 HTTP 反向代理与 `Open()` 原始 TCP 流。控制台把 `/api/frpc/*`、`/api/cloud-sse/*` 接到该客户端，并可将云端 SSE 事件转发到控制台 `/sse` 事件总线。
- `internal/transfer`：`Sender`/`Receiver` 用 UDP 组播或单播发送/接收带会话号的分块文件并在接收端做 SHA-256 校验；`BuildManifest`/`Handler`/`Fetch` 提供 HTTP 分片 P2P（逐块哈希校验、多源回退）。控制台 `/api/celink/*` 与镜像下发任务使用这两个引擎。
- 升级服务激活链：清单 → 镜像包 → `rc-service`/`systemctl` 重启 → 健康检查（`OTCI_UPG_HEALTH_URL`）；回滚复用同一激活函数。
- GuestTool EFI：`efivars.go` 直接操作 efivarfs（4 字节属性头 + 值），JSON 镜像保留为回退；还原动作删除数据盘差分文件，桌面 `boot-prepare.sh` 在启动时清理并清除标记。

## 8. 进程与构建关系

- 所有 Go 组件共用 `internal/common`：JSON 封套、SQLite 打开（WAL、单连接、busy timeout）、原子写文件、随机 ID/UUID、密码哈希、HMAC 签名、本机 IP/MAC。
- `internal/routes/routes.go` 为路由清单数据，三个服务启动时校验注册数等于清单条目数，缺失会直接启动失败。
- 构建：`Makefile` 本地编译/测试；GitHub Actions 四个工作流分别产出控制台、GuestTool、服务器系统 ISO、云桌面系统 ISO。
- Alpine 镜像：`build/alpine/common.sh` 负责下载 minirootfs、安装软件包、打包 rootfs/initramfs、生成 GRUB ISO；`build/server-system` 与 `build/desktop-system` 只描述各自的包列表、init 脚本和文件布局。
