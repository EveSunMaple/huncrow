# AGENTS.md

本文件是所有参与者（人或代理）都必须遵守的全局规范。这里只写规则，不写业务逻辑和功能说明；功能设计与任务卡不进入仓库。

## 硬约束

- Go 版本以 `go.mod` 为准；MyGo 固定为 `github.com/egoist/mygo v0.10.0`，升级必须单独评审。
- 纯原生 UI：禁止 webview、HTML 页面和前端框架。
- 应用版本号只在 `mygo.json` 中维护，其他地方不得硬编码。
- 禁止提交密钥、证书、令牌、本地配置；`.docs/` 永远不进入 git。
- 修改 MyGo 相关代码前，先阅读 `.agents/skills/mygo-maintenance/SKILL.md`，并以固定版本的源码为准确认 API（`go list -m -f '{{.Dir}}' github.com/egoist/mygo`）。

## 分层

- UI 层：`main.go`、`internal/app`、`internal/theme`、`internal/icons`、`internal/fileicons`、`internal/aibrands`、`internal/fonts`、`locales`。
- 逻辑层：`internal/` 下除 UI 层以外的包。
- 逻辑层禁止 import `github.com/egoist/mygo/ui`、`github.com/egoist/mygo/ui/...`、`github.com/egoist/mygo/plugins/terminal`。需要平台能力时，在逻辑层定义小接口，由 `main.go` 注入实现。
- 逻辑层包之间的依赖必须单向、无环。
- UI 层不直接启动外部进程、不直接读写文件，一律调用逻辑层。
- 耗时操作放在 goroutine 中执行并接收 `context.Context`；结果回到主线程（`Window.Update`）后再修改界面状态。长任务使用递增的 generation，过期结果直接丢弃。
- 逻辑层导出类型要么并发安全，要么在文档注释中写明“只能单 goroutine 使用”。

## 设计系统

- 颜色、字号、间距、圆角、阴影、尺寸只能使用 `internal/theme` 中的 token，禁止在视图中写字面量颜色或魔法数字。
- 每个视图都必须同时适配浅色和深色主题。
- 品牌色固定为 `#F2A93B`。
- 选中态：纯图标按钮只高亮图标（强调色），不加背景；左侧 rail 的当前项、列表行、文件树、补全/命令列表、设置导航、下拉项、分段选择等“当前项”使用 `Palette.Select` 强调色半透明背景 + 强调色文字。悬停态：灰色半透明背景。

## 图标

- 操作图标：Lucide 1.84.0（`lucide-static@1.84.0`，ISC / MIT）。
- 文件图标：Material Icon Theme 5.40.0。
- AI 代理与模型品牌图标：LobeHub Icons（`@lobehub/icons-static-png@2.6.0`，MIT），放在 `internal/aibrands`，有 `-color` 版本时用 `-color`，按 NOTICE 缩放后原样内嵌、不着色。
- 一律原样内嵌（操作与文件图标为 SVG，品牌图标为 PNG）并保留许可证文件；禁止手绘 SVG、图标字体和运行时下载。

## 组件

- 纯图标按钮一律使用 `IconButton`，`Label` 必填（用作 tooltip 和无障碍名称）。
- 所有可点击的按钮、菜单项、标签页、开关、下拉触发器、分段选择、卡片以及可点选的列表/文件目录行，在非禁用状态下悬停时都必须显示手指光标（`ui.CursorPointer`）；禁用态保持默认箭头光标（`ui.CursorDefault`）。
- 对话框打开时第一个可操作元素获得焦点；危险操作使用 Danger 样式，默认焦点放在“取消”上。
- 文字按钮只用于对话框和表单的主要操作。

## 快捷键

- 所有快捷键都登记在动作表中，菜单、命令列表和设置页从动作表读取；调用处禁止写死按键。
- 使用 Mod 键（macOS 为 ⌘，其他平台为 Ctrl）描述跨平台快捷键。
- 终端聚焦时按键优先交给终端，只有白名单中的组合键交给应用。
- 不占用平台标准的编辑快捷键（全选、复制、粘贴、剪切、撤销、重做）。

## 国际化

- 所有用户可见文字（含 tooltip、无障碍名称、错误提示、菜单项）都必须写进 `locales/*.json`，`en`、`zh-Hans`、`zh-Hant` 同时补齐。
- `en.json` 是源语言，每个键都要有 `@key` 描述。
- 改动词条后执行 `go tool mygo generate` 重新生成 `locales/catalog_gen.go`，并一起提交。
- 新增语言只需添加一个语言包文件。

## 依赖

- 优先使用标准库。新增第三方依赖必须经过批准，并在提交说明中写明理由。

## 测试

- 只写逻辑测试：状态、数据、命令、错误和边界。不写截图、像素、颜色、尺寸、布局之类的 UI 测试；只改 UI 的任务不需要补测试。
- 本地只跑与改动相关的测试：`go test -race -count=1 ./internal/x -run '^(TestA|TestB)$'`。纯文档改动不跑测试。
- 全量测试交给 CI。
- 测试替身：文件系统用 `t.TempDir()`；git 用临时仓库跑真实 git；外部进程用 Go 测试辅助进程；平台能力通过接口注入假实现。
- 提交前对改动的包执行 `gofmt -l` 与 `go vet`。

## 构建与 CI

- 开发：`go tool mygo dev`；构建只用 `go tool mygo build`，不写自定义打包脚本。
- 界面走查：`go build -tags e2e` 后以 `MYGO_AUTOMATION=<sock>` 启动，再用 `mygo-automation` 截图；浅色、深色各检查一次。
- 保持 CI 通过；tag 必须与 `mygo.json` 中的版本号一致。

## 提交

- 使用 Conventional Commits（`feat:`、`fix:`、`refactor:`、`test:`、`docs:`、`chore:`、`ci:`）。
- 提交信息不带 `Co-Authored-By` 等署名行。
- 代理不得推送 tag，不得强制推送 `main`。
