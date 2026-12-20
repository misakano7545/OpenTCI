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


## 4. 未在本机验证的部分

> 以下各项已在 GitHub Actions 的真实 VM/固件环境跑通（Test VM run 50696023115，commit 1805c4c）：服务器镜像与云桌面镜像在 ubuntu-24.04 runner 直接 chroot 构建；QEMU+OVMF 虚拟机内服务器系统（控制台健康检查、efivarfs、`otci-tci` 镜像创建/差分、k3s 启动/镜像导入/重启）、云桌面系统（efivarfs 写读、组播自测、kexec 输出 `KEXEC-OK`）、多网卡 DHCP（netns+veth，`DHCP-MULTINIC-OK`）、升级服务对真实 k3s 的升级/回滚（`UPGRADER-K3S-OK`）、OVMF 拒绝新变量时回退 diskvar 块（`DISKVAR-FALLBACK-OK`）、VNC 画面输出（RFB 抓帧 `screen=1280x800 … distinct_colors=2`）、`OTCIBOOT.EFI` 从 QCOW2（含差分 backing）链式加载（Test UEFI QCOW2 Boot）。

仍无法在本机/CI 覆盖的部分：

- **物理机硬件**：NVMe/SATA/IDE、UEFI/SeaBIOS、VMware 均已在 QEMU 虚拟机覆盖，但真实主板/网卡/显卡的驱动兼容性需在目标机器上验证。
- **与原始客户端/固件的线级互操作**：协议方法名、路径与字段按 RE 清单与实机观测实现，但未与原始专有客户端/固件做逐包比对；算法与默认值属于独立实现。
- **真实固件的自定义 EFI 变量**：OVMF 对新建任意变量返回 `EINVAL`，此时改为写 512 字节 diskvar 块（仅支持已知控制变量，见 `diskvar.go`）；真实固件上需固件允许或预置变量，或配置 `OTCI_GT_DISKVAR_DEV` 指向磁盘块所在设备。
- **磁盘分区扩容/真机数据盘布局**：启动差分还原为删除顶层差分文件，不做分区扩容或镜像写回。

## 5. 安全说明

- 默认管理员口令 `admin` 仅用于初始化，请通过 `OTCI_ADMIN_PASSWORD` 覆盖。
- 升级服务默认允许未签名包；生产部署应设置 `OTCI_UPG_REQUIRE_SIGNATURE=1` 并提供可信公钥。
- 控制台默认无 TLS，可通过 `OTCI_TLS=1` 启用自签 HTTPS；建议在前面加反向代理。
- 源码不包含任何第三方厂商的密钥、证书或品牌标识，也不包含任何激活码/授权校验逻辑。
