# ADR-0006 外设与安全基线

## 决策
- 外设由 Guest 内核直接驱动（无虚拟化层）；USB 管控（`method.feature.lockDevice`、`method.device.set.hide.drive`）由控制台经信令下发、终端执行，默认 dry-run，`OTCI_GT_ALLOW_SYSTEM_ACTIONS=1` 才执行宿主命令。
- 控制台管理员口令初始化用 `OTCI_ADMIN_PASSWORD`（默认 `admin`，仅初始部署），会话 24h 滑动过期。
- 终端指令支持签名 `MD5(method&params&ts&pcdm)`，时间窗 ±180 秒；`/super_connect` 为 AES-256-ECB + PKCS#7 + base64 加密帧。
- 升级服务默认允许未签名包，生产要求 `OTCI_UPG_REQUIRE_SIGNATURE=1`，公钥放 `OTCI_UPG_KEYS_DIR`。
- 审计：控制台操作日志、终端指令结果与镜像下发任务结果均记录。
- 不包含任何第三方厂商密钥、证书、激活码或授权校验逻辑；`__pycache__`/本地二进制不入库，`.gitignore` 覆盖。

## 后果
真实固件拒绝新建 EFI 变量时回退 `diskvar` 块（固定控制变量 + `0x100` 扩展表）；物理机驱动兼容需在目标硬件验证。
