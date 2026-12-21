# TCI 术语与实现对照

## 定义（TCI，Transparent Computing Infrastructure，透明计算基础设施）

- **不是虚拟化**：TCI 没有 Hypervisor，桌面镜像直接运行在终端硬件上，因此终端 CPU 不需要虚拟化能力，外设兼容性与性能接近裸机，可利旧 PC。
- **与 VDI / IDV 的区别**：VDI 集中存储集中运算；IDV 集中存储、终端本地虚拟机运行（有虚拟化层）；TCI 集中存储、终端本地直接运行。
- **两大核心技术**：
  1. **镜像引导技术**
     - UEFI 引导方式：终端重启经固件引导程序加载配置后启动 TCI 镜像；支持任意 64 位 Guest OS，支持 Intel/AMD。
     - 透明计算引导方式：通过定制 Loader（内核切换模拟构造 BIOS 环境）在不重启终端的情况下从 Host OS 直接启动 Guest OS；仅支持 Intel x86（奔腾、酷睿 6 代及以上）。
  2. **虚拟硬盘驱动**：在 OS 内实现 QCOW2 磁盘格式驱动，直接使用 QCOW2 文件作为系统盘；支持基于 QCOW2 的差分管理与差分还原，快速恢复基础环境。
- **数据分区**：采用 ext4，降低异常断电对镜像文件的损坏。

## 本仓库对应实现

| TCI 概念 | OpenTCI 实现 |
|---|---|
| TCI 镜像管理（服务器系统） | 服务器镜像内置 `qemu-img`/`qemu-nbd`/`qemu-system-x86_64`/`dmsetup` 与 `otci-tci`，镜像目录 `/data/tci`：`otci-tci create <base.qcow2> <sizeGB>` 建基础镜像，`otci-tci diff <base.qcow2>` 建 `qemu-img create -f qcow2 -b base -F qcow2 <base>.diff.qcow2` 差分，`otci-tci restore <base.qcow2>` 还原 |
| 虚拟硬盘驱动（QCOW2，终端） | 桌面镜像内置 `qemu-nbd` + `dmsetup` + `otci-tci`：`qemu-nbd --connect=/dev/nbd0 <diff>` 暴露基础镜像+差分；`dmsetup create swsd_nvme --table "0 <扇区> linear /dev/nbd0 0"` 得到 `/dev/mapper/swsd_nvme` |
| 多级差分链 | `otci-tci diff <base>` 建第一层（`<base>.diff.qcow2`），`otci-tci diff <layer>.diff.qcow2` 再叠一层（`*.diff.diff.qcow2`）；`attach`/`boot` 传顶层 `.diff.qcow2` 即挂该层（backing 链带底层）；`restore <顶层>` 逐层弹出 |
| 差分还原 | `otci-tci restore <base.qcow2>` 删除第一层差分；`restore <top.diff.qcow2>` 删除该层；GuestTool `method.device.restore` 与桌面 `boot-prepare.sh` 也会清理差分并清除 pending reset 标记 |
| 透明计算引导（不重启） | `otci-tci boot [--kernel <vmlinuz>] [--initrd <initrd>] <base.qcow2>`：先挂载虚拟盘；未指定内核时自动挂载镜像查找 `/boot/vmlinuz*` 与 `/boot/initramfs*`；`kexec -l ... --append="root=/dev/mapper/swsd_nvme ..."` + `kexec -e` 直接切入 Guest 内核。Alpine 内核默认禁用 kexec，桌面 ISO 内核参数带 `kexec_load_disabled=0`（及 `lockdown=none`） |
| UEFI 引导方式 | `build/uefi/otciboot.c` 编译为 `OTCIBOOT.EFI` 并随桌面镜像发布（`\EFI\OTCI\OTCIBOOT.efi` + `boot.cfg`，GRUB 菜单含 `TCI UEFI QCOW2` 项）。固件启动该 EFI 应用后，自带 QCOW2 读取器（含 backing 差分链）与 FAT16/32 读取器直接从 Guest 镜像读取 `\EFI\BOOT\BOOTX64.EFI` 并 `LoadImage/StartImage`，无需固件块驱动。`build/uefi/selftest.sh` 在 OVMF 中实测通过 |
| 服务器 → 终端镜像下发 | 控制台 `POST /api/image/task/distribute/start` 经终端信令下发 `method.image.downloadImage {url,name,sha256,size}`；终端 HTTP 下载整份 QCOW2、校验 SHA-256、落盘 `/mnt/disk/<name>`，写 `current-image.json` + `BootGuestOS=1`，下次启动 `boot-prepare.sh` 优先引导该镜像；`method.image.rollback` 回到上一版（ADR-0002/0005） |
| 数据分区 ext4 | 桌面镜像默认数据目录 `/mnt/disk` 由 ext4 分区承载（部署时挂载），差分文件写在该分区 |
| 终端侧管理 | `otci-guesttool`（`:12377` 信令、`:39601` 本地 API、`:39602` Ability）负责镜像枚举、切换镜像、还原、硬件信息上报 |

限制与本文一致：透明计算引导（kexec）要求终端内核支持 `kexec_load`/`kexec_file_load` 且启动参数放行（Alpine 硬化内核需 `kexec_load_disabled=0`），同时适用 Intel x86；Guest 内核/initrd 可由镜像自动发现，否则外部提供；UEFI 引导方式可支持任意 64 位 Guest OS。

验证：`Test UEFI QCOW2 Boot` 工作流在 OVMF 中实际引导 `OTCIBOOT.EFI` 并链接加载 QCOW2/FAT 内 Guest EFI 载荷成功；`Test VM (QEMU/OVMF)` 工作流在 QEMU+OVMF 中启动服务器与云桌面 ISO，实测 efivarfs 写入（BootOrder）、IGMP 组播收发校验、kexec 切换到最小 initramfs 并输出 `KEXEC-OK`、k3s 启动/镜像导入/重启。
