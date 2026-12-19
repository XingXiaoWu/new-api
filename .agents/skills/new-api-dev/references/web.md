# React 控制台

先读 `web/AGENTS.md`，按入口要求加载对应的 UI 或翻译 Skill。以下路径相对仓库根目录，`@/` 指向 `web/src/`。

## 找到已有实现

- 从 `web/src/routes/` 的 `createFileRoute` 找到 `web/src/features/` 里的业务入口。在路由里用 Zod 和 `validateSearch` 校验查询参数，`beforeLoad` 处理访问与跳转。使用 `Link` 或 `useNavigate`。让 TanStack Router 生成 `web/src/routeTree.gen.ts`，不要手改。
- 改 UI 前按交互行为检索 `web/src/components/`、相关 feature 和 `web/src/hooks/`，读候选实现、props 和真实调用点。优先业务组件，再评估组合或兼容扩展，之后才考虑已有基础控件和新实现。保留新实现时说明候选路径与具体能力缺口。
- 复制、确认和弹窗先查 `@/components/copy-button`、`@/components/confirm-dialog`、`@/components/dialog`。表格先读 `web/src/components/data-table/README.md` 和公开导出。加载、空数据和错误使用已有状态组件。
- 业务代码放在对应 feature，复用其 `api.ts`、`types.ts`、`lib/`、`hooks/` 和 `components/` 组织方式。TypeScript 使用具体类型或 `unknown`、`import type`、明确的参数与返回类型。优先 `props.xxx`，避免嵌套三元表达式。性能优化可查 `.agents/skills/vercel-react-best-practices/SKILL.md`。

## 从请求追到界面

1. 在 `@/lib/api` 的统一 `api` 实例上定义请求。用 TanStack Query 管服务端数据，筛选、排序、分页等影响结果的参数进入查询键。写入成功后使受影响的查询失效。共享客户端状态按需放入 `web/src/stores/` 的 Zustand store，组件用选择器订阅。
2. 区分 HTTP 失败与业务失败。HTTP 200 也可能返回 `success: false`。用 `requireServerSuccess` 或 `createServerError` 保留失败来源，避免失败后仍提示保存成功、关闭表单或刷新为成功状态。
3. 参照 `web/src/lib/query-client.ts`。最终失败通常由 `createAppQueryClient` 和 `handleServerError` 提示。Mutation 自定义 `onError` 时自行负责提示或字段错误。需要关闭自动提示时使用 `meta.errorToast: false`。同一错误只提示一次，主动取消和重试期间不提示，不输出完整 Axios 错误。
4. 表单用 React Hook Form、Zod 与 `z.infer`，字段错误用 `form.setError`。检查提交中、失败保留输入、成功后的刷新与关闭。可参考 `web/src/features/models/__tests__/vendor-management.test.tsx` 与 `web/src/lib/__tests__/server-error-notifications.test.ts`。
5. 用 Tailwind、`cn()` 和主题变量保持移动端与暗色模式可用。核对键盘操作、焦点、可访问名称、对比度及禁用、加载、空和错误状态。布局或交互变化也需要行为回归测试。

## 文案和格式化

- 组件自行调用 `useTranslation()`，使用 `t('English key')`。常量保留英文键，展示时翻译。动态键核对 `web/src/i18n/static-keys.ts`，避免提取遗漏。控制台服务端消息也需要前端键。
- 按 `.agents/skills/i18n-translate/SKILL.md` 的脚本模板准备 `web/scripts/add-missing-keys.mjs`，通过脚本写入 en、zh、zh-TW、fr、ja、ru、vi，再在 `web/` 运行 `bun run i18n:sync`。禁止手改 locale JSON。检查占位符及每种语言的实际含义，按该 Skill 处理临时脚本。
- 普通数字用 `@/lib/format`，金额与额度用 `@/lib/currency` 或业务封装。保留精度和单位。渲染时用 `toIntlLocale(i18n.resolvedLanguage || i18n.language)` 转换界面语言，再传给格式化函数或 Intl。别将 `zhCN`、`zhTW` 直接传给 Intl 或固化到模块常量。
- 改语言转换或数字格式化时，测七种界面语言和非法输入回退。改响应式语言展示时，验证切换后重新渲染。改 `project/intl-locale` 规则时，同时验证错误用法会报错和合法转换正常通过。
