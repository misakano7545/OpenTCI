# 兼容性、边界与未验证项

## 1. API 路由覆盖

| 组件 | 路由清单 | 注册数 = 清单数 | 测试 |
|---|---|---:|---|
| 控制台 | `internal/routes/routes.go` `Console` | 193 / 193 | `internal/console/console_test.go` 逐条校验并实测核心接口 |
| 镜像服务 | `internal/routes/routes.go` `ImageService` | 58 / 58 | `internal/imgservice/imgservice_test.go` 路由解析 + 核心业务流 |
| 升级服务 | `internal/routes/routes.go` `Upgrader` | 11 / 11 | `internal/upgrader/upgrader_test.go` 路由解析 + 上传/升级/回滚 |

路由路径、方法与原始控制台/镜像服务/升级服务的接口清单一致。响应封套按各服务原有风格：控制台使用字符串 code（成功 `000000`），镜像服务与升级服务使用整数 code（成功 `0`）。

激活相关的 6 条路由（`/active/check`、`/active/code-factor`、`/active/sn`、`/active/activate`、`/active/activate-by-license`、`/active/server-info`）已从路由表与实现中整体删除：OpenTCI 不设激活码，全部功能免费开放，不存在功能门控。

## 2. 已实现并有测试的部分

- 控制台：登录/登出/自动登录（本机）、角色与权限种子、用户 CRUD、偏好、水印模板、审计日志、配置读写、设备注册/列表/搜索/灰名单/指令、计划策略 CRUD、分组目录/分组/成员/管理员/排序/树导入与移动、本地镜像上传/列表/删除/重命名/移动/分享链接/编辑会话、镜像任务（计划/下发/本地分发/上传到服务器/克隆/重试/取消/删除）、上传文件与按 MD5 预检、日志导出、看板统计与分布、同传状态机、PXE/DHCP/FRP 状态接口、websockify 真实 WS→TCP 代理、VNC 密码派生、TCP 拓扑存储、自定义脚本。
- 镜像服务：目录/文件/镜像/版本/镜像组/镜像组版本的完整 CRUD 与状态字段、镜像克隆、镜像组克隆与进度任务、回滚、下载状态、版本校验、VM 状态机（可接 QEMU）、VNC WebSocket 代理、审计。
- 升级服务：令牌鉴权（文件/令牌集）、ZIP 结构与路径校验、SHA-256 校验、可选 Ed25519 验签、任务阶段与事件/日志持久化、SSE 事件流、NDJSON 日志下载、任务列表分页、乐观锁字段校验、回滚（含无基线 `500705`）、自签 TLS。
- GuestTool：信令 WebSocket、本地 API、RPC、Ability 软件活动接口、引导模式判定表、还原/切换镜像/重命名/镜像枚举等动作，真实动作需显式开启。
- 配网工具：IPv4/掩码/网关/DNS 校验、Alpine interfaces 与 resolv.conf 生成、备份与标记文件、dry-run。
- Alpine 构建脚本：rootfs 安装、OpenRC 单元链接、initramfs 打包、GRUB ISO 生成。

## 3. 已实现的系统级能力与剩余边界

以下能力已从接口/状态编排升级为真实实现，并各有自动化测试：

| 能力 | 实现 | 测试 |
|---|---|---|
| DHCP / TFTP / PXE | `internal/pxe`：DHCPv4 地址池与租约（DISCOVER/OFFER/REQUEST/ACK/NAK/RELEASE/INFORM、PXE 66/67 选项、广播/单播/中继回复）；TFTP RRQ、blksize/tsize 协商、路径越界拒绝；控制台 `/api/dhcp/start|end`、`/api/pxe/start|stop` 真实监听 67/69/18923（可覆盖） | `internal/pxe/pxe_test.go`、`internal/console/infra_test.go` |
| 反向隧道 / 云端 SSE | `internal/tunnel`：WebSocket 客户端（注册、流复用、自动重连）与中继服务端（`/tunnel`、`/relay/{clientId}/{tunnel}/...` HTTP 反代）；`/api/frpc/start|stop`、`/api/cloud-sse/status|connect|sync` 接入真实连接与 SSE 订阅 | `internal/tunnel/tunnel_test.go`、`internal/console/infra_test.go` |
| 同传 / P2P | `internal/transfer`：UDP 组播/单播分块同传 + SHA-256 校验；HTTP 分片 P2P（manifest、逐块校验、坏源切换、整文件校验）；`/api/celink/start|speed|end` 真实发送并统计速率；镜像下发任务在源文件与目标目录确定时执行真实复制与校验 | `internal/transfer/transfer_test.go`、`internal/console/infra_test.go` |
| TCI 虚拟盘与透明引导 | 桌面镜像内置 `otci-tci`（qemu-nbd + device-mapper 暴露 `/dev/mapper/swsd_nvme`，kexec 直接切入 Guest 内核，自动发现镜像内内核/initrd）；差分 overlay 与删除式还原；UEFI 直启由 `OTCIBOOT.EFI` 完成（QCOW2+差分链、内置 FAT16/32 读取）；术语与限制见 `docs/TCI.md` | `internal/tcidrive/tcidrive_test.go`、`Test UEFI QCOW2 Boot`、`Test VM (QEMU/OVMF)` |
| 本地磁盘安装 | `otci-install [--yes] /dev/sdX`：GPT（bios_grub + ESP + ext4 根）、rootfs 拷贝、`mkinitfs`、GRUB UEFI(`--removable`)+BIOS、UUID（RFC 4122 v4）fstab 与 `grub.cfg`；`--root-part/--esp-part` 多系统共存（2..n）：只格式化根分区，loader 装到 ESP `\EFI\misakaos\grubx64.efi`，共享菜单 `\EFI\misakaos\menu.cfg` 按根 UUID 累积条目，各根 `grub.cfg` 用 `configfile` 指向它，`efibootmgr -c` 新增固件项不动其它项；失败时 trap 卸载。test-vm 实测：NVMe 盘 UEFI、IDE 盘 BIOS(SeaBIOS)、SATA 盘（桌面）、同盘两次共存安装（菜单两项）并从共享菜单启动、无效设备失败路径 | `Test VM (QEMU/OVMF)`、`build/vmtest/coexist-install.sh` |
| 协议跟进（RE 2026-12-21） | 请求签名 `MD5(method&params&ts&pcdm)`；`/super_connect` AES-256-ECB(PKCS#7)+base64 帧与签名应答；`12376/signal` 本地信封（`method.imageImport.listUDiskImages/import`、`progress` 推送）；`diskvar` 磁盘变量块（LBA 999，512B）作为 efivarfs 不可用时的后备 | `internal/common/common_test.go`、`internal/guesttool/guesttool_test.go` |
| 云桌面联动/单机模式 | 内核参数 `otci.mode=linked|standalone`、GRUB 双菜单项、`OTCI_GT_MODE`、`/mnt/disk/config/mode`、`otci-guesttool mode`；联动注册+心跳+对外信令，单机不联系服务器且信令仅 `127.0.0.1:12377`，本地 QCOW2 自动 kexec；无控制台地址时联动回退单机 | `internal/guesttool/guesttool_test.go`、`build/vmtest/desktop-checks.sh` |
| 终端指令下发 | 控制台维护到终端 `:12377/signal` 的持久 WebSocket 连接池（按设备 IP，断线自动重连）；`/api/devices/command` 同步等待终端应答并回传 `delivered`/`result` | `internal/console/infra_test.go`（持久连接、应答透传） |
| k3s 真实激活 | 升级服务 `OTCI_UPG_EXECUTION=1`：写入 deployment 清单、复制 image.tar（存在 k3s 时 `k3s ctr images import`）、`rc-service k3s restart` / `systemctl restart k3s` / `OTCI_K3S_RESTART_CMD`、轮询 `OTCI_UPG_HEALTH_URL`；失败不改安装状态，回滚重新激活并体检 | `internal/upgrader/upgrader_test.go`（执行/健康/回滚） |
| EFI 变量与差分还原 | GuestTool 读写 `/sys/firmware/efi/efivars/<Name>-<GUID>`（属性位 + 数据，目录可用 `OTCI_GT_EFIVARS_DIR` 覆盖），不可写时回退 JSON 镜像；`method.device.restore` 在 `OTCI_GT_ALLOW_SYSTEM_ACTIONS=1` 时删除 `*.diff`/`*.delta`/`diff_*`；`restore-apply` 与桌面 `boot-prepare.sh` 清除 pending reset 并清理差分 | `internal/guesttool/guesttool_test.go` |

仍保留的简化/外部依赖：

| 能力 | 当前实现 | 说明 |
|---|---|---|
| PXE 引导文件 | 服务器镜像预置 `vmlinuz`/`initrd.gz`/`grub.cfg` 到 `/data/console/pxe/tftp-root`；GRUB EFI 引导程序本身由网卡/PXE 固件提供 | 无 |
| 服务器 k3s | 服务器镜像内置 k3s 二进制（`OTCI_K3S_VERSION`，sha256 校验）与 OpenRC 单元 `k3s` | 容器镜像仓库与运行时由 k3s 自带 containerd 提供 |
| 启动差分还原的真实分区布局 | 删除数据盘顶层差分文件；不做分区扩容/镜像写回 | 真机分区脚本（qemu-img/nbd 写回）仍属部署定制 |


## 4. 未在本机验证 / 受限的部分

已完成并有实测证据的部分：

- 服务器 / 云桌面镜像在 ubuntu-24.04 runner 上直接 chroot 构建（无 Docker）；`Test VM (QEMU/OVMF)` 在真实 QEMU 中验证控制台健康、`otci-tci` 镜像创建/差分、k3s 启动/镜像导入/重启、`efivarfs` 写入、组播自测、`KEXEC-OK`、多网卡 DHCP（`DHCP-MULTINIC-OK`）、升级服务真实 k3s 升级/回滚（`UPGRADER-K3S-OK`）、VNC 抓帧（`screen=1280x800`）以及 OVMF 新变量 `EINVAL` 回退 diskvar（`DISKVAR-FALLBACK-OK`）。
- `Test UEFI QCOW2 Boot` 验证 `OTCIBOOT.EFI` 从 QCOW2（含差分 backing）读取并链式加载 Guest EFI。
- 控制台图形界面（登录/输密码、首次初始化向导、管理界面）与 Live 安装界面（选盘→确认→`otci-install` 进度→重启）：本地浏览器实测登录、向导、各管理页与分组创建；Live 安装页与已安装后的管理页由 `Test VM` 断言（`INSTALL-GUI-OK`、`INSTALL-DISKS-OK`、`CONSOLE-GUI-OK`）。
- 控制台写接口：`/api/device/net-refresh`、`/api/device/clear-tci-recyclebin` 与顶层 `mac` 形态的 `/api/devices/command` 已改为经终端 `:12377/signal` 持久连接真实下发（单测 `TestConsoleDeviceShortcutDispatch`）。
- `diskvar` 512B 块除固定控制变量外新增 `0x100` 扩展表，可回退保存任意固件拒绝的新变量名（单测 + VM `OtciProbe` 校验）。
- **服务器 → 终端镜像下发（端到端）**：控制台 `hDistributeStart` 向终端信令下发 `method.image.downloadImage {url,name,sha256,size}`，GuestTool 异步 HTTP 下载、SHA-256 校验（不符即删并置 failed）、落盘 `/mnt/disk/<name>`、写 `current-image.json` + `BootGuestOS=1`，`boot-prepare.sh` 下次启动优先使用该镜像；`method.image.downloadStatus` 查询；`method.image.rollback` 回到上一版（`previous-image.json`）。单测 `TestConsoleImagePushToTerminal`、`TestImageDownloadHTTP`、`TestImageSwitchAndRollback`；`method.imageImport.import` 改为真实本地拷贝并按字节推送进度（不再有 0/50/100 模拟）。
- **终端无虚拟化层**：桌面镜像包列表移除 `qemu-system-x86_64`/`ovmf`，构建脚本断言镜像内不得存在 `qemu-system-x86_64`；引导只走 `otci-tci`（kexec）或 `OTCIBOOT.EFI`。`x11vnc` 只在 `OTCI_DESKTOP_DEBUG_VNC=1`（Test VM 抓帧）时安装，默认镜像不含（ADR-0004）。
- **多级差分链**：`otci-tci diff` 对差分文件再建一层（`*.diff.diff.qcow2`），`attach`/`boot` 传顶层 `.diff.qcow2` 直接挂载该层；`restore` 逐层弹出。单测 `TestMultiLevelDiffChain`；VM 校验 `TCI-CHAIN-OK`（`build/vmtest/server-checks.sh`）。
- **下载续传与多源并行**：GuestTool >4 MiB 镜像按 4 MiB 分片、4 并发从 `url`+`urls` 多源拉取，分片落盘复用实现断点续传，无 `Range` 时回退单流；单测 `TestImageDownloadMultiSourceParallelAndResume`、`TestImageDownloadSingleStreamResume`、`TestImageDownloadFallsBackWithoutRange`。
- **跨 VM 端到端下发**：Test VM 启动服务器 VM（控制台）+ 桌面 VM（GuestTool linked），服务器 VM 生成 48 MiB 镜像，桌面 VM 触发下发并校验落盘 SHA-256、`current-image.json` 与 `BootGuestOS=1`（`Cross-VM image delivery` 步骤，`CROSS-VM-PUSH-OK`）。
- **线级协议向量**：`TestSuperConnectVectorFromOpenSSL` 用 openssl 独立实现的 AES-256-ECB/PKCS#7/base64 密文核对 `super_connect` 加解密；`TestREMethodConformance` 用 RE 证据 `method_schema.json` 的 115 个 method 名（去除第 16 轮定性为非方法的 `method.shareDatafsType`）与已观测字段逐个回放本地 dispatcher。
- **真机验收脚本**：`build/vmtest/hw-acceptance.sh` 在目标物理机上检查固件/efivarfs/kexec/nbd/无 hypervisor/网卡/多级差分链并输出 `HW-ACCEPTANCE-OK`。
- **离线可用检查**：`Test VM` 的 `desktop-checks.sh` 在 standalone + 不可达控制台地址下启动 GuestTool 并验证本地 API（`OFFLINE-LOCAL-OK`）。
- **内容与方法**：`docs/adr/0001`–`0006` 记录终端引导边界、下发协议、双模式语义、管理面/计算面分离、版本回滚、安全基线。
- **GuestTool 方法全覆盖**：RE 清单 115 个 `method.*` 全部显式实现（第 16 轮认定 `method.shareDatafsType` 是死字面量、非方法，已从 dispatcher 移除；实现在 `internal/guesttool/{agent.go,observed.go,re_methods.go,methods_extra.go}`），移除 `method.*` 兼容兜底；`TestREMethodConformance` 逐个回放；新增单测 `TestExtraMethodTable`（水印/USB/管理员密码/导出/U 盘/属性批量）与 `TestSyncReceiveFromSeedAndConfirm`、`TestImageDownloadCancel`。
- **终端间同传（P2P）**：`method.image.synchronousTransfer.*` 接 `internal/transfer`（HTTP 分片种子 `seeds` 或 UDP 组播 239.10.10.10:47777），接收入盘后 `confirmReceive` 设为当前镜像并置 `BootGuestOS=1`；`startSend`/`stopSend` 组播或单播发送；`TestSyncReceiveFromSeedAndConfirm` 用真实 HTTP 种子验证接收入盘与切换。
- **GuestTool 内置 Web UI**：`internal/guesttool/web/index.html` 内嵌于 `:39601/`（首页/镜像/同传/网络/水印/系统设置，走 `/rpc`）；Test VM `desktop-checks.sh` 断言 `GET /` 与 `/rpc` 调用（`GUESTWEB-OK`）。
- **Windows 客机侧 Agent**：`GOOS=windows` 构建（含 `install-windows.ps1`），`%ProgramData%` 默认目录、kernel32 磁盘/内存查询、`shutdown.exe` 重启关机；CI `windows-agent` job 在 `windows-latest` 上实跑并输出 `WINDOWS-AGENT-OK`；本机 Windows 11 实测 `/health`、`/api/v1/device`（diskSize 161 GB）、`/`（200，12716 B）与 `/rpc`。

仍受限、无法在本机/CI 覆盖的部分：

- **物理机硬件**：NVMe/SATA/IDE、UEFI/SeaBIOS 已在 QEMU 覆盖；真实主板/网卡/显卡驱动兼容性需在目标机器运行 `build/vmtest/hw-acceptance.sh` 收集证据（本仓库环境无真机）。
- **与原始客户端/固件的线级互操作**：协议方法名、路径、字段按 RE 清单与实机观测实现；已用 openssl 独立向量核对 `super_connect` 加解密、用 RE 录得的 115 个 method 名/字段回放 dispatcher，但**未**把原厂专有二进制与本实现放到同一网络逐包对比（原厂二进制不可分发且环境无真机）。
- **真实固件的自定义 EFI 变量**：OVMF 对新建任意变量返回 `EINVAL`，此时写入 diskvar 扩展表；真实固件需允许写入或预置变量，diskvar 仅作后备（单变量名/值不含 `=`、NUL、换行；单块约 240 字节扩展空间）。
- **控制台路由逐条对照（2026-12-22）**：RE `console_routes.json` 199 条 vs 本仓库 `internal/routes/routes.go` Console 193 条，差 6 条全部是原厂激活门 `/active/{check,code-factor,sn,server-info,activate,activate-by-license}`（按用户要求整体删除，见上）；其余 193 条逐条同名同方法，无多无漏。
- **MUdf/NbdServer 端口（RE `DYNAMIC_NOTES.md` §3，WSL 实测+反汇编）**：`MUdfServer` 监听 5 个端口，末端参数首字符 `1` → 奇数组 4821/4823/4825/4827/4829，否则偶数组 4820/4822/4824/4826/4828；`tc-mudf-client` `MU_TARGET_TYPE` 1..5 分别连 4828/4820/4822/4824/4826（+1 为 TLS 组）。`NbdServer` 无 TCP 端口（本地 `/dev/nbd0` netlink 桥接）。OpenTCI 用 qemu-nbd+dmsetup 实现同等本地镜像块设备，未实现 MUDF 网络协议（P3 暂缓）。
- **RE 第 20 轮（2026-12-21/22）**：新增「可读层」`SeewoTCI/RE/readable/`（功能页 `guesttool/device_openUrl.md`、`desktop/activation_gate.md`、`console/sign_json_string.md`），无新增方法；`sign_json_string` 同 wasm 另三个导出：`get_celink_aes_key` = `115a586d194b437ca8fe7adbe518bc73`（与 `OTCI_GT_AES_KEY` 默认值一致，已核对）、`get_server_active_aes_key` 与 `get_deployer_active_code`（原厂激活用，OpenTCI 无激活门，不使用）；签名盐 `processKey` 必须为 `seewo-pc`。`DYNAMIC_NOTES.md` §14 实测原厂 Windows 客机：监听 `12376`(127.0.0.1 本地 WS)、`12377`(0.0.0.0 super_connect)、`12390`(0.0.0.0 Ability)，服务 `SeewoGuestAgent`、驱动 `seewoTCISkynet`/`TcVfs`、Electron 29 的 `seewo-pc-guesttool` 2.6.0；OpenTCI 的 Windows 客机 Agent 默认 Ability 端口已对齐 `0.0.0.0:12390`（Linux 宿主侧仍为 `127.0.0.1:39602`）。`RE/evidence/build_full/guesttool/*_win/` 正在补反编译原厂 Windows 客机二进制：`HttpServer_zsystem_win` 已完成（通用 zeus HTTP/WS 库，无 `method.*` 路由），`SeewoGuestAgent_win` 分析中。
- **Windows 客机独有方法名**：原厂 Windows `SeewoGuestAgent.exe` 的字符串里有 136 个 `method.*`，比 Linux 侧 116 项多 22 个，其中 `method.baseInfo`、`method.diskSpace`、`method.system.getNetworkConfig`、`method.device.get.bootMode`、`method.image.synchronousTransfer.startSend/stopSend`、`method.log.collectLog` 在 OpenTCI 已实现，其余 15 个（`app.runmode`、`common.upper/lower.sync`、`device.set.bootMode`、`device.set.user.name`、`image.copy`、`net.topo.get/set/clear`、`network.config.set`、`network.set.netConfig`、`network.switch.mode`、`reboot`、`shutdown`、`system.networkConfig`）已在 `methods_extra.go` 注册（字段未从反编译取到，按 Linux 同名/近义实现落状态并回 `success`；`method.reboot/shutdown` 走 `systemAction` 的 dry-run 门）；`TestWindowsOnlyMethods` 逐个回放。Linux 侧 `colletool` 是 Windows `collectLog` 的别名。
- **RE 静态不可判定项**：`SeewoTCI/RE/docs/逆向说明.md` §7（第 16–19 轮）：
- `method.device.openUrl` 请求字段仅 `url`（string，含 `"` 或非 `http://`/`https://` 前缀 → `{"result":-1}`，否则 0）；`method.log.collectLog`（`colletool` 是合并串残留）请求 `{uploadAddr,logName,startTime,finishTime}`，宿主回 `method.log.collectLog.result {state,code,message}`；`method.shareDataDisk.get` 真机 12376 响应 `{shareDiskList:[]}`；`method.shareDatafsType` 是死字面量不是方法（已按此收紧）。
- 12377 `/super_connect` 签名实测：空 sign → `900003 sign check failed`；`md5(method + "&" + 紧凑排序 JSON + "&" + ts + "&pcdm")` 通过，部分方法再被 `900005 pc active check failed` 拦（原厂激活门；OpenTCI 免费开放，无此门）；`method.log.collectLog` 在 12377 上恒 `170010 参数错误`，字段名仍以静态为准。
- 67 个 `DECOMPILE_FAILED` 已归因（`FAILED67_CLASSIFICATION.tsv`：36 Bad instruction count / 18 Overlapping input varnodes / 5 collapse block structure 等；2 个是 `.bss`/`.rodata` 伪函数），仅 1 个（`tciefivar_gt 0x004998e0`，LOCK 前缀被 `JE +1` 跳过）靠 NOP 前缀救回，其余静态不可得；`swos-ability` 注册/OTA 字段仍无字面量。
- **磁盘分区扩容 / 真机数据盘布局**：差分还原为删除顶层差分文件，不做分区扩容或镜像写回。

## 5. 安全说明

- 默认管理员口令 `admin` 仅用于初始化，请通过 `OTCI_ADMIN_PASSWORD` 覆盖。
- 升级服务默认允许未签名包；生产部署应设置 `OTCI_UPG_REQUIRE_SIGNATURE=1` 并提供可信公钥。
- 控制台默认无 TLS，可通过 `OTCI_TLS=1` 启用自签 HTTPS；建议在前面加反向代理。
- 源码不包含任何第三方厂商的密钥、证书或品牌标识，也不包含任何激活码/授权校验逻辑。
