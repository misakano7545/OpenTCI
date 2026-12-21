# ADR-0004 管理面与计算面分离

## 决策
- 云桌面计算只发生在终端本地（ADR-0001）。
- 服务器端 `otci-imgservice` 的 QEMU 虚拟机与 VNC 代理（`OTCI_QEMU_BIN`、`/vnc_server`）仅用于**镜像管理/编辑/校验会话**，不得作为云桌面交付通道；控制台 `websockify`/VNC 跳转同属远程协助/镜像编辑用途。
- `x11vnc` 不进入默认终端镜像；只有构建时显式 `OTCI_DESKTOP_DEBUG_VNC=1`（CI 抓帧用，`build/vmtest/desktop-vnc.sh`）才安装，Release 构建不含。
- 升级/回滚只作用于管理服务（已实现 k3s 激活 + 健康检查），不参与终端桌面运行。

## 后果
若未来需要远程协助，必须显式开关并审计，不与“启动云桌面”按钮混淆。
