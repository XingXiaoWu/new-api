# Go 宿主与管理 API

## 从入口追到数据

`main.go` 的 `InitResources` 初始化数据库与选项，`router/main.go` 的 `SetRouter` 组装各类路由。查管理接口先找 `router/api-router.go` 和对应分组，核对组级与单路由中间件。保持宿主 API、控制台 API 和上游协议各自的错误格式。

- `controller/` 解析和校验输入，返回响应。简单 CRUD 可沿用已有的 controller → model 调用。跨资源业务、计费或任务编排优先找 `service/`，数据库查询、事务和迁移放 `model/`。
- 增改管理路由时核对 `middleware/access_token_routes.go`、`service/access_token_scope.go` 与 `router/access_token_scope_test.go`。使用 Casbin 的资源还要查 `service/authz/registry.go` 和同类资源的授权规则。权限由服务端执行，写操作沿用同类审计事件，避免记录敏感字段。
- 在根模块用 `common/json.go` 的 `Marshal`、`Unmarshal`、`UnmarshalJsonStr`、`DecodeJson` 或 `GetJsonType`。业务代码避免直接调用 `encoding/json` 编解码，可引用 `json.RawMessage` 等类型。
- Go 版本看所在模块的 `go.mod`。优先 `any`、`range`、`strings.Cut`、`slices`、`maps.Copy` 等现有语言和库能力。保留 nil 与空值、浅拷贝与深拷贝、并发恢复及数值舍入语义。只对改动的 Go 文件执行 `gofmt`。

## 示例一　给供应商列表增加筛选

沿 `router/api-router.go` 的 `/vendors` → `controller/vendor_meta.go` → `model/vendor_meta.go` 查找 `SearchVendors`。列表与搜索共用查询逻辑。用 `common.GetPageQuery` 接收 `p` 和 `page_size`，复用偏移量计算与页大小限制。总数与结果使用相同过滤条件。用 `SetTotal`、`SetItems` 填充 `PageInfo` 后交给 `common.ApiSuccess`。

在 `web/src/features/models/api.ts` 和 `components/vendors-table.tsx`（相对该 feature）核对参数、查询键和换页。验证切换筛选后列表及总数同步、清空筛选恢复结果、空页正确显示。涉及查询行为时启动三库验证。

## 示例二　修改系统设置

先搜选项键，区分 `setting/` 中 `config.GlobalConfig.Register` 注册的配置与已有独立选项。检查 `controller/option.go` 的输入校验、`model/option.go` 的初始化、更新、同步及缓存。按需要检查默认值、显式关闭、旧数据缺字段、重启后读取、节点同步。仅公开可供客户端读取的字段。

以 `HeaderNavModules` 为例，保存经过 `validCustomNavTabs`，`controller/misc.go` 将公开配置放入 `/api/status`。前端设置的解析和序列化与公开页面的解析是两处代码，见 `web/src/features/system-settings/maintenance/config.ts` 和 `web/src/lib/nav-modules.ts`。检查 `web/src/hooks/use-top-nav-links.ts` 的消费结果。回归入口有 `controller/option_header_nav_test.go` 和 `web/src/lib/__tests__/status-query.test.tsx`。

## 消息交给谁翻译

| 消费者 | 处理方式 |
| --- | --- |
| 控制台 | `common.NewMessage`、`common.ApiErrorT`、`common.ApiSuccessT` 使用英文原文和参数。管理端保留 `success`、`message`、`data` 及已有错误码契约，补齐前端七语种键 |
| AI 客户端、邮件和通知 | 在 `i18n/` 使用 `i18n.T` 或 `i18n.Translate`，核对 en、zh-CN、zh-TW |
| 存储日志 | 采用 `[]*common.Message`。网关写入的失败原因用固定英文句子，同时作为前端翻译键 |
| 服务端日志 | 英文模板通过 `common.LogText`，按需对照 `common/log_text.zh-CN.json` |

## 数据库改动的完成条件

- 主库同时支持 SQLite、MySQL ≥ 5.7.8、PostgreSQL ≥ 9.6。`model/main.go` 分开处理 `DB` 与 `LOG_DB`。仅独立日志库还可用 ClickHouse。分别使用 `common.UsingMainDatabase`、`common.UsingLogDatabase`。
- 优先使用 GORM，主键交给 ORM。在 `model/` 事务中用 `lockForUpdate(tx)` 处理标准行锁，SQLite 跳过该语法。避免旧版 `gorm:query_option`。原生 SQL 复用 `commonGroupCol`、`commonKeyCol`、`commonTrueVal`、`commonFalseVal`，为方言差异提供回退。
- 在 `migrateDB`、`migrateLOGDB` 及相邻迁移中核对适用位置。SQLite 不支持 `ALTER COLUMN`，新增列使用 `ADD COLUMN`。业务布尔默认值优先在归一化、构造或钩子中设置，避免重复迁移。GORM 核心和驱动按兼容版本组验证。
- 任何影响数据库行为的修改都要跑三个真实引擎，使用隔离的测试数据。依赖特定版本行为时补测最低支持版本。涉及日志路径还要验证独立日志库。模拟、DryRun 或单元测试仅作补充。
- 模式或迁移变更分别验证空库和最新已发布版本创建的代表性旧库。各自至少启动或迁移两次，检查数据、索引、约束和唯一性。交付列出各引擎确切版本、去敏命令和结果，未运行的项保留为待验证。
