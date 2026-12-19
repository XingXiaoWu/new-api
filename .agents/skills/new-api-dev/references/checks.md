# 按改动范围选择验证

从最能证明需求的测试开始，再扩展到受影响的包、模块或页面。下列命令按目录执行。先对照当前分支的 `makefile`、`.github/workflows/ci.yml` 和各目录的 `package.json`，确认脚本与示例仍适用。

## Go 后端

- 仅对本次改动的 Go 文件运行 `gofmt -w`。优先扩展已有测试，单一小改动至多新增一个测试文件。用确定的输入和显式夹具构造场景，适合时用表驱动测试。初始化失败用 `require` 中止，可独立检查的结果用 `assert`。避免无有效断言的冒烟测试、固定等待和重复断言。
- 以下是仓库根目录中的定点测试示例，分别覆盖自定义导航校验、管理路由权限规则和额度换算。按实际改动选择测试，检查输出没有 `no tests to run`，再去掉 `-run` 运行相关包。

```sh
go test ./controller -run '^TestValidCustomNavTabs$' -count=1
go test ./router -run '^TestAccessTokenRouteRulesCoverEveryDashboardRoute$' -count=1
go test ./common -run '^TestQuotaFromFloatChecked$' -count=1
```

- 数据库变更按[后端规范](backend.md)验证三种真实数据库。鉴权变更覆盖允许与拒绝路径。计费改动按[中转与计费规范](relay.md)覆盖对应的扣费、结算或退款分支。
- 根目录 `go test ./...` 不跨越嵌套的 `go.mod`。有 Make 和 POSIX shell 时可在根目录执行 `make test`，覆盖根模块中除主包外的包，以及 `relaykit`、`tokenkit`、`pluginkit` 的独立测试。
- `main.go` 嵌入 `web/dist` 和 `web/dist/index.html`。构建完整程序前先在 `web/` 构建前端。CI 的空占位文件只供 Go 编译检查，不能用于功能验收或发布。

### 独立模块

进入受影响的模块目录，关闭 workspace 后独立检查。共享接口有变动时也检查调用方。CI 对根模块和三个独立模块分别做 vet 和构建。

```sh
GOWORK=off go vet ./...
GOWORK=off go build ./...
GOWORK=off go test ./...
```

PowerShell 可在对应模块目录逐条运行以下命令，检查每条命令的退出码。关闭专用终端后环境变量随之失效。

```powershell
$env:GOWORK = 'off'
go vet ./...
go build ./...
go test ./...
```

## Web 前端

在 `web/` 执行。首次安装或锁文件变化后用 `bun install --frozen-lockfile`。修复缺陷时先建立能稳定复现的失败测试，修复后重跑。新测试放在对应模块的 `__tests__/` 中，布局和交互变化验证用户可观察到的状态。以下定点示例适用于供应商管理。

```sh
bun run test src/features/models/__tests__/vendor-management.test.tsx
bun run typecheck
bun run lint
bun run format:check
```

- 改动 TS 或 TSX 后执行类型检查、相关测试和变更文件的 lint。`bun run typecheck` 对应 `bun check -b`。上面的 lint 和格式命令用于全量检查，区分既有问题和本次新增问题。
- 需要全量回归时执行 `bun run test`。CI 的前端检查包含类型检查和测试。发布前再确认 lint、格式和 `bun run build` 全部通过。
- 验证页面时用 `bun run dev`，代理默认指向 `http://localhost:3000`，可用 `VITE_REACT_APP_SERVER_URL` 指向测试后端。按改动实际检查加载、空结果、失败、成功和刷新后的状态。

## 插件、桌面与镜像

- JavaScript 插件在 `web/` 执行 `bun run lint:plugins` 和 `bun run format:plugins:check`。核对插件元数据和宿主接口，运行相关宿主测试并验证插件加载。改动 Go 插件接口时单独检查 `pluginkit` 和调用方。
- 桌面端依照 `electron/README.md` 和 `electron/package.json` 在 `electron/` 运行 `npm run dev-app`，按目标平台选打包脚本，例如 `npm run build:win`。涉及后端打包时也核对 `electron/build.sh`。
- 镜像变更对照 `Dockerfile` 核对前端构建产物复制顺序，以及根 `go.mod` 的本地 `replace` 目标是否进入构建上下文。需要时构建本地镜像并检查启动。

交付时列出实际执行的检查、结果和未覆盖范围。环境依赖缺失时写明具体阻塞和可以补验的命令。
