# 架构决策记录（ADR）

| 编号 | 标题 | 状态 |
|---|---|---|
| [0001](0001-terminal-boot-and-virtualization-boundary.md) | 终端引导与虚拟化边界：只允许 kexec / OTCIBOOT.EFI 直启 | 已接受 |
| [0002](0002-server-to-terminal-image-delivery.md) | 服务器 → 终端镜像下发：整份 QCOW2 + SHA-256 + 本地落盘 + 引导 | 已接受 |
| [0003](0003-linked-standalone-modes.md) | 云桌面联动 / 单机两种运行模式的语义 | 已接受 |
| [0004](0004-management-compute-plane-separation.md) | 管理面与计算面分离：QEMU/VNC 仅限镜像管理与调试 | 已接受 |
| [0005](0005-image-version-and-rollback.md) | 镜像版本与回滚模型 | 已接受 |
| [0006](0006-peripheral-and-security-baseline.md) | 外设与安全基线 | 已接受 |

依据：TCI 操作化基线（集中管理、本地计算、无本地虚拟化层、镜像引导接管硬件、离线可用、外设兼容、安全可运维、管理面/计算面分离）。
