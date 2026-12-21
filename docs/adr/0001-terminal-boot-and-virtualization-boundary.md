# ADR-0001 终端引导与虚拟化边界

## 背景
OpenTCI 的 TCI 路径要求终端不依赖本地 Hypervisor。仓库中同时存在 `qemu-img`/`qemu-nbd`（块设备与差分工具）、`otci-tci`（kexec 引导）、`OTCIBOOT.EFI`（固件链式加载），以及早期文档里“QEMU 在终端本机运行客户机镜像”的表述。

## 决策
- 终端运行 Guest 桌面只有两条引导链：
  1. `otci-tci attach`（`qemu-nbd` + `dmsetup` 映射 QCOW2 为 `/dev/mapper/swsd_nvme`）→ `otci-tci boot`（`kexec` 切入 Guest 内核，`internal/tcidrive`）。
  2. UEFI 固件执行 `OTCIBOOT.EFI`（`build/uefi/otciboot.c`）读 QCOW2/FAT 后 `LoadImage`/`StartImage` Guest `\EFI\BOOT\BOOTX64.EFI`。
- 终端镜像**不得**携带 `qemu-system-x86_64`（构建脚本 `build/desktop-system/build.sh` 断言）。`qemu-img`/`qemu-nbd` 仅作为 QCOW2 块设备桥，不得扩展为运行 Guest 的虚拟机。
- 服务器端 `qemu-system-x86_64` 仅用于镜像服务的管理会话（见 ADR-0004）。

## 后果
终端无虚拟化层，Guest 直接使用本地 CPU/内存/外设；镜像管理页的 VM/VNC 不再是终端运行路径。
