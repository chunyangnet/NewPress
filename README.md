# NewPress prebuilt releases

NewPress 1.0.0-beta.3

- 系统更新页统一核心、插件和主题的定时检查，并显示扩展更新概览；目录过期、单源故障、安装互斥和中断恢复有完整回归覆盖。
- 改进公开搜索的正文缓存、批量匹配与并发处理，以及导航、内容片段影响查询和首页账号状态加载性能。
- 导航校验值覆盖完整内容，避免备份恢复后旧版本号重复导致过期写入；修复列表刷新后的焦点恢复。
- 增加评论邮箱策略，保持账号邮箱权威；加强代理来源、登录跳转和注册重复提交处理，并修复商店反馈与推荐流程。

提供 Linux amd64、Linux arm64 和 Windows amd64 预编译程序与运行包。Linux 一键安装直接下载部署包；Docker 使用发布端构建的镜像，无需在服务器编译。

beta.2 站点可在托管模式下通过后台签名更新升级，操作前确认可恢复的备份；PostgreSQL 站点仍需有效恢复回执。本次没有新增数据库迁移。核心更新保留已安装主题和插件，各自通过独立版本目录更新。

下载文件用 DOWNLOAD_SHA256SUMS 核对，后台更新继续使用内置 Ed25519 公钥验证清单与核心包。

Source commit: `34782afc702b2b068088f4cb8cc44371b05b4bee`

Source development uses the main branch. The releases channel tag points to this artifact commit. Read updates/beta.json for signed core metadata and packages/1.0.0-beta.3/ for core archives. GitHub Release assets contain the full runtime, installer bundles, and Docker image parts. Historical packages remain available.
