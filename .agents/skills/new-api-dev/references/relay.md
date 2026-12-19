# 中转、独立模块与计费

先执行入口中的必读要求。下列路径帮助核对修改范围，具体协议和计费规则以当前契约为准。

## 先分清数据归属

| 位置 | 职责与限制 |
| --- | --- |
| 根模块 | Gin、请求解析、文件加载、渠道选择、鉴权、HTTP 和 SSE 读写、数据库、额度与结算。`dto/` 和 `relaykit/dto/` 有各自的类型，先检查导入路径 |
| `relaykit/` | 协议 DTO 和请求、非流式响应、流事件的转换。JSON 使用 `relaykit/relayconvert/kitutil/json.go` 的 `kitutil` 封装 |
| `tokenkit/` | 文本、图片 token 计数与估算，不能依赖 relaykit。由宿主提供解析后的输入 |
| `pluginkit/` | 插件契约、工具和 moejs 运行时，可依赖 relaykit。用 `pluginkit.Configure` 接收宿主设置，JSON 使用 `pluginkit/json.go` |

三个独立模块都不能反向依赖根模块、根模块生成文件或本地工作区配置。若变更影响模块或其公共 API，在每个受影响的模块内分别关闭 Go workspace 并独立构建，命令见[验证清单](checks.md)。

## 追踪一次上游请求

从 `router/relay-router.go` 看协议入口，在 `controller/relay.go` 追踪 `Relay`、请求解析与校验、`RelayInfo`、计费准备、分发与失败处理。按具体协议查 `relay/` 下的 handler，再看 `relay/channel/adapter.go` 中 `Adaptor` 的转换、发送和响应处理。对照同类渠道验证真实发出的请求及回给客户端的结果。

- 新增原生渠道时先确认能否复用已支持的 API 类型。沿 `constant/channel.go`、`constant/api_type.go`、`common/api_type.go` 的 `ChannelType2APIType`、`relay/relay_adaptor.go` 的 `GetAdaptor` 核对映射。保留既有标识，按需同步控制台的渠道选项。确认上游支持 `StreamOptions` 后才加入 `relay/common/relay_info.go` 的 `streamSupportedChannels`。
- 客户端 JSON 解析后还要重发的可选标量使用指针配 `omitempty`。测试字段缺失、显式 `0` 或 `false`、普通值，看最终请求体是否分别省略或保留。涉及转换时核对覆盖参数、透传、流式和非流式分支。
- 任务入口另查 `router/task-router.go`、`router/task-plugin-protocol-router.go`、`router/plugin-router.go`、`controller/relay.go` 中的 `RelayTask` 与 `relay/relay_task.go`。按实际执行路径验证提交、轮询、完成和失败处理。

## 任务插件

`plugins/tasks/` 存放插件，`pkg/jsplugin/` 负责宿主侧注册、路由和 CLI。完整阅读 v1 契约后区分 `meta.routes` 的厂商原生 URL 和 `meta.protocols` 声明支持的宿主协议。先核对相近插件的请求构造、响应解析和任务生命周期，再按需检查 `pkg/jsplugin/routing_test.go`、`controller/plugin_protocol_test.go` 和 `e2e/doc_parse_test.go`。

数值用量字段的值表示用量。`usageSchema` 和 `usageProfiles[].schema` 的 `description` 用“计费对象 + 单价”，例如 `Image generation unit price` / `图片生成单价`。单位放 `unit`，不写具体价格、技术细节或末尾标点。动作、布尔值和枚举按契约的对应规则描述。逐项核对各语言含义，编译与 schema 检查无法验证这些文案。

## 计费回归路径

以 `.agents/rules/billing.md` 全文为准。先标出数量来源和最终使用位置，再检查以下环节。

1. **输入边界**。在 `relay/helper/valid_request.go` 及相应入口核对 `dto.MaxImageN`、`relaycommon.MaxTaskDurationSeconds`、`maxTokensLimit` 等上限。请求校验对越界值返回 400。透传、multipart、metadata 与插件合并后的最终请求也要考虑。无符号类型仍需上界。
2. **估算和预扣**。查 `relay/request_billing.go` 的 `PrepareRequestBilling`、`relay/helper/price.go`、`service/billing.go`。通过 `PriceData.AddOtherRatio` 写入倍率。使用 `common/quota_math.go` 的转换函数，按原语义区分截断、舍入和 decimal。计算扣费使用对应 `*Checked` 变体，保留饱和审计信息并追到 `attachQuotaSaturation`。钱包转换另用 `WalletQuotaFromDecimalStrict`。
3. **重试与终态**。在 `service/billing_session.go` 核对同一请求重试复用预扣与价格快照，实际用量结算、最终失败退款、已结算后不重复退款。任务路径再查 `service/task_billing.go`。验证正常、超限、配额不足和失败分支，防止溢出变为负收费。
4. **图片数量**。参考 `relay/channel/openai/relay_image.go` 和 `relay/channel/openai/image_stream_test.go`。按有效载荷计数，不能直接按数组长度收费。核对单对象、URL 与 Base64 分拆、无载荷、JSON 转 SSE、流正常结束与客户端中断。HTTP 通过 `RelayInfo.UpdateImageCount` 更新，任务完成通过 `image_count`，无效计数保留预估量。
5. **新增内置价格**。先读 `pkg/billingexpr/expr.md`，核实公开价格及上下文、缓存分档。用真实美元每百万 token 在 `setting/billing_setting/builtin_billing.go` 定义独立表达式，保留管理员覆盖。仅在明确要求时迁移旧倍率。
