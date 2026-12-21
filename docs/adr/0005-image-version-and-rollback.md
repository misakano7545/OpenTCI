# ADR-0005 镜像版本与回滚模型

## 决策
- 服务器侧：镜像服务维护镜像组/镜像组版本（`/img_group/{id}/rollback`、`verify_version`）；升级包用 SHA-256 + 可选 Ed25519，`/upgrade/rollback` 回滚后重新健康检查。
- 终端侧：`current-image.json` 记录当前镜像（`imageAliasName`/`markId`/`versionId`/`sha256`），切换时把上一份写入 `previous-image.json`；`method.image.rollback` 交换两份，使下次启动回到上一版。
- 支持多级差分链（对齐参考实现的 base + layer1 + diff 三层）：`otci-tci diff <base.qcow2>` 建第一层 `<base>.diff.qcow2`，`otci-tci diff <layer>.diff.qcow2` 在其上再建一层（`qemu-img create -b`），名字为 `<…>.diff.diff.qcow2`；`attach`/`boot` 传入顶层 `.diff.qcow2` 时直接挂该层（backing 链自动带上底层），传基础镜像时自动建/复用第一层；`restore` 传顶层时只删该层（逐次 restore 即逐层回退），传基础镜像时删第一层。终端 `boot-prepare.sh` 若 `current-image.json` 指向顶层差分文件则直接挂它（不再被 glob 的 `*.diff.qcow2` 跳过）。VM 校验见 `build/vmtest/server-checks.sh` 的 `TCI-CHAIN-OK`。
- 差分还原 = 删除一层差分文件；`boot-prepare.sh` 的 pending reset 会清理数据盘顶层 `*.diff*` 并清标记，不做分区扩容或镜像写回。

## 后果
回滚只回退选择与版本，不删除已下载的其他镜像文件；磁盘清理由运维或工具完成。
