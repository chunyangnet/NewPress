# NewPress prebuilt releases

NewPress 1.0.0-beta.6

- 内置 WAF 1.2.0，增加多接口 IP 自动定位、来源一致性评分、接口配额与持久化缓存，支持查询接口选择和手动刷新。
- 使用签名 v6 插件目录，保留来源地图、攻击分析、事件筛选与 CSV 导出，以及原有后台导航和主题切换。
- 将定位配置与缓存独立保存，保留 beta.5 可读取的防护配置和事件格式；配置保存中断后仍使用已提交的配置。
- 修复社区附件清理取消测试对早期磁盘等待的误判，确保在清理锁上验证取消行为。
- 不新增数据库迁移，保留现有业务数据、主题和插件；提供三平台签名核心更新与 Linux 预编译部署包。


Source development uses the main branch. The releases channel tag points to this artifact commit. Read updates/beta.json for signed core metadata and packages/1.0.0-beta.6/ for core archives. GitHub Release assets contain the full runtime, installer bundles, and Docker image parts. Historical packages remain available.
