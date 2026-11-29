# NewPress prebuilt releases

NewPress 1.0.0-beta.4

- 升级前自动创建文件或 PostgreSQL 备份，并在隔离环境验证恢复；更新页新增历史占用、备份与版本保留规则及清理操作。
- 统一前后台操作反馈，改进弹窗关闭、长内容滚动、焦点恢复及窄屏交互。
- 加强商店商品和服务的输入校验，修复管理、购买流程中的反馈与状态处理。
- 汇总已发布修复、自动备份分支及当前工作目录改动；没有新增数据库迁移。

提供 Linux amd64、Linux arm64 和 Windows amd64 核心更新及运行包，Linux 同时提供部署包和 Docker 镜像分片。

托管协议升级至 3。首次启用自动备份须更新托管程序或 Docker 镜像；新版镜像内置 PostgreSQL 客户端，原生 PostgreSQL 部署需兼容工具和 CREATEDB 权限。旧版托管程序继续遵守原有备份回执要求。升级保留现有业务数据和已安装主题、插件，远程对象存储及部署密钥需单独备份。

所有下载使用 DOWNLOAD_SHA256SUMS 校验，核心清单和更新包继续使用既有 Ed25519 密钥签名。

Source commit: `15f8c8ec523dc18d9015e3842c1bc1d9cb550814`

Source development uses the main branch. The releases channel tag points to this artifact commit. Read updates/beta.json for signed core metadata and packages/1.0.0-beta.4/ for core archives. GitHub Release assets contain the full runtime, installer bundles, and Docker image parts. Historical packages remain available.
