# NewPress prebuilt releases

NewPress 1.0.0-beta.5

- 汇总当前工作区的前后台与存储改进，覆盖设置读取、权限变更、并发取消及业务写入一致性。
- 增加可选 WAF 插件和安全事件分析界面，支持访问控制、规则配置及本地来源地图。
- 改进首页资源按需加载、搜索、Cookie 设置、账户与移动端交互，补充浏览器回归检查。
- 完善兑换、对象存储、AI 工作流及 WordPress 连接器请求边界，修复主题账户和账单页面。
- 新增推荐码查询与作者文章列表索引迁移，保留现有业务数据和已安装扩展；提供三平台签名核心更新与 Linux 预编译部署包。
- 修复更新客户端对自定义 HTTP 传输器的处理，保留签名升级验证能力。

Source commit: `e14425cc2588524ad464430e53ad612b535bf2c2`

Source development uses the main branch. The releases channel tag points to this artifact commit. Read updates/beta.json for signed core metadata and packages/1.0.0-beta.5/ for core archives. GitHub Release assets contain the full runtime, installer bundles, and Docker image parts. Historical packages remain available.
