# 兼容性、边界与未验证项

## 1. API 路由覆盖

| 组件 | 路由清单 | 注册数 = 清单数 | 测试 |
|---|---|---:|---|
| 控制台 | `internal/routes/routes.go` `Console` | 199 / 199 | `internal/console/console_test.go` 逐条校验并实测核心接口 |
| 镜像服务 | `internal/routes/routes.go` `ImageService` | 58 / 58 | `internal/imgservice/imgservice_test.go` 路由解析 + 核心业务流 |
| 升级服务 | `internal/routes/routes.go` `Upgrader` | 11 / 11 | `internal/upgrader/upgrader_test.go` 路由解析 + 上传/升级/回滚 |

路由路径、方法与原始控制台/镜像服务/升级服务的接口清单一致。响应封套按各服务原有风格：控制台使用字符串 code（成功 `000000`），镜像服务与升级服务使用整数 code（成功 `0`）。

## 2. 已实现并有测试的部分

- 控制台：登录/登出/自动登录（本机）、角色与权限种子、用户 CRUD、偏好、水印模板、审计日志、配置读写、激活状态/因子/SN/激活、设备注册/列表/搜索/灰名单/指令、计划策略 CRUD、分组目录/分组/成员/管理员/排序/树导入与移动、本地镜像上传/列表/删除/重命名/移动/分享链接/编辑会话、镜像任务（计划/下发/本地分发/上传到服务器/克隆/重试/取消/删除）、上传文件与按 MD5 预检、日志导出、看板统计与分布、同传状态机、PXE/DHCP/FRP 状态接口、websockify 真实 WS→TCP 代理、VNC 密码派生、TCP 拓扑存储、自定义脚本。
- 镜像服务：目录/文件/镜像/版本/镜像组/镜像组版本的完整 CRUD 与状态字段、镜像克隆、镜像组克隆与进度任务、回滚、下载状态、版本校验、VM 状态机（可接 QEMU）、VNC WebSocket 代理、审计。
- 升级服务：令牌鉴权（文件/令牌集）、ZIP 结构与路径校验、SHA-256 校验、可选 Ed25519 验签、任务阶段与事件/日志持久化、SSE 事件流、NDJSON 日志下载、任务列表分页、乐观锁字段校验、回滚（含无基线 `500705`）、自签 TLS。
- GuestTool：信令 WebSocket、本地 API、RPC、Ability 软件活动接口、引导模式判定表、还原/切换镜像/重命名/镜像枚举等动作，真实动作需显式开启。
- 配网工具：IPv4/掩码/网关/DNS 校验、Alpine interfaces 与 resolv.conf 生成、备份与标记文件、dry-run。
- Alpine 构建脚本：rootfs 安装、OpenRC 单元链接、initramfs 打包、GRUB ISO 生成。

## 3. 有意简化或依赖外部环境的部分

以下能力保留了接口、状态与配置产出，但没有在 Go 进程内实现完整的系统守护进程（避免在无特权环境产生副作用）：

| 能力 | 当前实现 | 升级路径 |
|---|---|---|
| PXE / TFTP / DHCP 实际网络服务 | 控制台记录配置并生成 `runtime-context.json`、`dhcp-config.json`，维护运行状态 | 在服务器系统镜像中接入 `dnsmasq`/专用 DHCP 服务，读取这些配置文件 |
| 内网穿透 / 云端 SSE | 状态机与配置接口；不建立真实云端连接 | 接入 frpc 类客户端并读取托管配置 |
| 终端指令下发 | 校验收件人并记录审计/返回 taskId；不保持长连接推送 | 在控制台增加 WS 客户端池连接到 GuestTool `:12377/signal` |
| EFI 变量与固件 OTA | GuestTool 以 `<dataDir>/state/efivars.json` 模拟变量；桌面系统只解析 `bootenv` 并输出决策 | 在真机接入 `/sys/firmware/efi/efivars` 与分区脚本 |
| 镜像还原/差分删除 | GuestTool 写 pending reset 与 `BootHostForceOnce` 状态；不直接删除物理盘差分文件 | 在桌面系统中挂载数据盘执行 `rm-diff` 类脚本 |
| 同传/镜像下发传输 | 控制台任务进度为任务池模拟；不真正推流 | 接入真实传输引擎（P2P/多播） |
| 服务器 k3s 升级执行 | 默认只记录并暂存 release；`OTCI_UPG_EXECUTION=1` 时才复制镜像/清单并调用 `systemctl restart k3s` | 在服务器系统镜像中安装 k3s 并配置 systemd 单元 |
| 控制台默认激活 | 本地激活码由 `OpenTCI:` + 网卡 MAC 独立派生；托管模式默认已激活；可用 `OTCI_ACTIVATION_BYPASS=1` | 替换为实际授权系统 |

## 4. 未在本机验证的部分

- Alpine 系统镜像构建脚本已通过语法检查，但未在本地 Docker 中实际执行完整 ISO 构建与启动（本机 Docker 守护进程未运行）；需要 GitHub Actions 或本机启动 Docker 后验证。
- 真实 QEMU 开机、VNC 画面输出、GRUB 引导与硬件驱动依赖目标环境，未做真机试运行。
- 真实 k3s、Samba、OVMF、NBD 等可选软件包是否在特定 Alpine 版本仓库中可用由构建脚本的 optional 机制容错，未逐包核实。
- 未与原始客户端/固件做线级互操作测试；协议方法名、路径与字段按清单实现，算法与默认值属于独立实现。

## 5. 安全说明

- 默认管理员口令 `admin` 仅用于初始化，请通过 `OTCI_ADMIN_PASSWORD` 覆盖。
- 升级服务默认允许未签名包；生产部署应设置 `OTCI_UPG_REQUIRE_SIGNATURE=1` 并提供可信公钥。
- 控制台默认无 TLS，可通过 `OTCI_TLS=1` 启用自签 HTTPS；建议在前面加反向代理。
- 源码不包含任何第三方厂商的密钥、证书、激活算法或品牌标识。
