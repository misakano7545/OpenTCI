# ADR-0002 服务器 → 终端镜像下发

## 决策
- 下发单位是**完整可引导 QCOW2 镜像**（base 或差分后的可引导文件），附带 `name`、`sha256`、`size`。
- 控制台 `POST /api/image/task/distribute/start`：当源文件存在且给出设备时，向每台终端的信令连接 `:12377/signal` 发送 `method.image.downloadImage {url,name,sha256,size}`；任务结果记录逐设备 `delivered`/`transferId`/`message`。
- URL 为控制台公网地址 `http://<host>/download?path=images/<rel>`（可用 `OTCI_CONSOLE_PUBLIC_URL` 覆盖 `r.Host`）。
- 终端 GuestTool 收到后异步下载到 `/mnt/disk/.<name>.part`，校验 SHA-256（不匹配则删除并置 `failed`），改名落盘 `/mnt/disk/<name>`，写入 `current-image.json` 并置 EFI 变量 `BootGuestOS=1`；下次启动 `boot-prepare.sh` 优先使用 `current-image.json` 指向的镜像。
- 进度查询：`method.image.downloadStatus {taskId}` 或本地 WS `method.imageImport.progress`（按实际字节数推进，不再使用固定 0/50/100）。
- `targetDir`/`OTCI_DISTRIBUTE_DIR` 同时给出时保留旧的“复制到本地目录”行为（单机/共享盘场景）。

## 限制
- 终端传输（`internal/guesttool/download.go`）：`method.image.downloadImage` 接受 `url` 与可选 `urls`/`sources` 多源；>4 MiB 时按 4 MiB 分片、4 worker 并行（每片可换源重试，已完成分片留在 `.<name>.part.<idx>` 以便断点续传）；服务端不支持 `Range` 时回退单流；单流也按 `Range` 从已有 `.part` 续传。`sha256` 对整文件校验，符合 ADR 的完整性要求。
