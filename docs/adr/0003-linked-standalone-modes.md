# ADR-0003 联动 / 单机两种运行模式

## 决策
- `linked`：GuestTool 向控制台 `/device/register` 注册并 60s 心跳；信令 `:12377/signal` 监听 `0.0.0.0`；接受控制台指令（含 ADR-0002 的镜像下发）。
- `standalone`：不联系任何服务器；信令仅 `127.0.0.1:12377`；本地 `/mnt/disk/*.qcow2` 直接 attach + kexec 启动；`/mnt/disk/config/mode` 或 `otci-guesttool mode standalone` 切换。
- 解析优先级：`OTCI_GT_MODE` > 内核 `otci.mode=` > `/mnt/disk/config/mode` > `/etc/otci/mode` > 默认；linked 但未配置控制台地址时回退 standalone。
- 激活门控不存在：`PCActive.GetIsActive` 恒返回 `IsActive=true, activeStyle=2`，内置功能全部免费开放。
- 镜像目录优先级：`current-image.json` 指定镜像 > 活动 OS 槽位（`os1/os2`）> `/mnt/disk/*.qcow2` 首个。

## 后果
断网时 linked 终端仍可引导本地镜像（注册/心跳失败不阻断），但控制台下发的指令在离线期间无法到达。
