# EasyBackup 界面渲染图

按 [04 界面设计](../../docs/04-界面设计.md) §2 画的四个关键页面，用来在做页面之前确认布局和观感（04 §3.9）。数据都是示意。

- 页面是静态 HTML（`pages/`），直接引用产品的 `web/src/styles/tokens.css`，图标表由 `tools/gen-icons.mjs` 从产品的 `web/src/icons/material.ts` 生成，两边的颜色、尺寸和图标是同一份。
- 顶栏、管理工作区、卡片、胶囊、状态点与产品已经做好的 `AppLayout.vue`、`ManageShell.vue`、`ui.css` 一致。
- 导出：`bash render.sh`，用无头 Edge 生成 `png/<页面>-light.png`、`png/<页面>-dark.png`，桌面 1440×900。

| 页面 | 浅色 | 深色 | 内容 |
|---|---|---|---|
| 概览 | [图](png/01-overview-light.png) | [图](png/01-overview-dark.png) | 四张统计卡片；需要处理（校验失败、运行失败、没有下载恢复凭据）；正在运行的备份，带进度和当前文件；最近运行；仓库 |
| 备份任务 | [图](png/02-plans-light.png) | [图](png/02-plans-dark.png) | 每个任务一行：状态点和名称、源目录、目标仓库胶囊、计划和下次运行、上次运行、启用开关、立即运行 / 编辑 / 更多。停用的任务变淡 |
| 任务详情 | [图](png/03-plan-detail-light.png) | [图](png/03-plan-detail-dark.png) | 左边是概要和最近运行；右边是版本，多个目标时用分段控件切换。每个快照可以恢复、锁定或取消锁定、删除 |
| 管理 · 仓库 | [图](png/04-manage-repositories-light.png) | [图](png/04-manage-repositories-dark.png) | 管理工作区；没有下载恢复凭据的仓库在钥匙按钮上带黄点，上方有提示条；校验结果用状态点和一句话说明 |

渲染图交用户看（05 §10 的 T-01），开发不等确认，按用户的意见再调整。
