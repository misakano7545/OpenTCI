# ADR-0005 镜像版本与回滚模型

## 决策
- 服务器侧：镜像服务维护镜像组/镜像组版本（`/img_group/{id}/rollback`、`verify_version`）；升级包用 SHA-256 + 可选 Ed25519，`/upgrade/rollback` 回滚后重新健康检查。
- 终端侧：`current-image.json` 记录当前镜像（`imageAliasName`/`markId`/`versionId`/`sha256`），切换时把上一份写入 `previous-image.json`；`method.image.rollback` 交换两份，使下次启动回到上一版。
- 差分只有一层：`base.qcow2` + `<base>.diff.qcow2`（服务端 `otci-tci create/diff/restore`，终端 `attach`/`restore`）。多级差分链（种子镜像参考实现为 base + layer1 + diff 三层）留在后续扩展，不在当前范围内。
- 差分还原 = 删除顶层差分文件并清 pending 标记，不做分区扩容或镜像写回。

## 后果
回滚只回退选择与版本，不删除已下载的其他镜像文件；磁盘清理由运维或工具完成。
