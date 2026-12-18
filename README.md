# GUI.for.SingBox WebUI

GUI.for.SingBox 现在是一个仅面向服务端的 **headless + WebUI** sing-box 管理服务。项目不再包含桌面窗口、系统托盘、Wails WebView 或 Windows/macOS 桌面打包流程。

## 运行结构

- 单个 Go 服务进程托管 WebUI、RPC、事件流和 Clash API 反向代理。
- sing-box 核心作为服务的子进程运行。
- WebUI 编译产物嵌入 Go 二进制，生产环境不需要单独部署前端服务器。
- 运行数据默认位于二进制同级的 `data/` 目录。

默认监听地址为 `127.0.0.1:18080`。未配置管理 Token 时，服务自动生成凭据，日志仅提示文件路径。

## 环境要求

- Go：版本以 `go.mod` 为准
- Node.js（发布构建使用 26.12.1）
- pnpm（发布构建使用 10.23.0）
- Linux（生产部署目标）

不再需要 Wails CLI、GTK 或 WebKit 开发库。

## 构建

```bash
make install
make build
```

输出文件：`build/bin/GUI.for.SingBox`。

手动构建：

```bash
cd frontend
pnpm install --frozen-lockfile
pnpm build

cd ..
mkdir -p build/bin
go build -trimpath -ldflags="-s -w" -o build/bin/GUI.for.SingBox .
```

## 双核心回归

在安装好开发依赖的 Linux 工作副本里指定两个不同版本的本机核心。命令会重建 WebUI 和任务进程，在临时目录中验证手选出口、SRS、路由、DNS、规则集引用和 TUN 配置。仅启用回环测试端口，不启用系统 TUN。

```bash
SING_BOX_TEST_BINARIES="/absolute/path/to/sing-box:/absolute/path/to/sing-box-latest" make test-cores
```

普通 `make test` 在未配置核心时会跳过部分集成用例。已验证的核心版本、订阅更新方案和升级前备份要求见[功能与验收记录](docs/superpowers/plans/2026-12-19-v2rayn-8.0.6-verification.md)。本轮修复的 9 项问题、大配置实测和候选文件清理说明见[修复记录](docs/superpowers/plans/2026-12-19-v2rayn-8.0.6-fixes.md)。

## 运行

```bash
./build/bin/GUI.for.SingBox
```

认证始终开启。未提供 `WEBUI_TOKEN` 时，服务会自动生成
`build/bin/data/webui-token`（权限 `0600`），登录时读取该文件即可。

可用参数：

```text
--webui-listen host:port
--webui-token token
```

也可以使用环境变量：

```bash
WEBUI_LISTEN=0.0.0.0:18080 \
WEBUI_TOKEN=replace-with-a-long-random-token \
./build/bin/GUI.for.SingBox
```

升级期间旧的 `--headless` 参数会被安全忽略，但它已不再出现在新部署配置中，因为 WebUI 服务是唯一运行模式。

首次升级到独立登录会话后需重新登录。浏览器不会自动提交旧版保存的 Token。请先确认能读取管理凭据。Linux 上每个数据目录只允许一个管理服务实例。

节点体检、分享链接、隔离测速、会话管理、后台操作和核心升级见[操作与恢复指南](docs/features/inspection-probes-and-maintenance.md)。隔离测速默认关闭，需在服务端登记测试目标。

按节点名称批量创建动态组、更新所选订阅、失败重试和变化检测见[地区节点组与多选订阅更新](docs/features/region-groups-and-subscription-batches.md)。

节点收藏、连接筛选、分流和 DNS 诊断、订阅用量刷新，以及 ZIP 和 WebDAV 备份的操作说明见[功能指南](docs/features/karing-adoption.md)。

## 保存、应用与恢复

- 可在多个标签页编辑。设置和配置表单会保留其他页面已保存的独立修改。若同一字段或有序列表发生冲突，请先复制未提交的内容，重新加载最新配置后再编辑。
- 保存配置后，页面仍连接当前运行的核心。仅修改运行端口或 TUN 时会保留未应用的配置。通过管理服务重启核心时，如果新配置无法启动，服务会尝试恢复原配置。出现恢复提示时，请先检查日志和实际进程归属。
- 订阅内的节点名称必须唯一。使用不同订阅时可以重名。批量更新会跳过已停用的项目。若多个项目共用一个缓存或本地源文件，请先为每个可写缓存设置独立路径。
- 选择核心代理后，如果核心没有可用的代理端口，请求会报错。后台任务预览采用服务所在时区，浏览器执行的任务使用浏览器时区。
- 普通文本请求的响应上限为 32 MiB，订阅请求为 16 MiB，按读取的正文大小计算。超过上限时会保留原缓存。二进制规则集通过临时文件下载，校验成功后再替换。单次 WebUI RPC 请求体上限仍为 16 MiB，较大的编辑内容可能需要拆分。

## 日志保留

默认保留 14 天的日志。任务历史从文件尾部读取最近 200 条，跳过超过 256 KiB 的单条记录。Linux 服务每分钟检查正在写入的核心日志。文件达到 64 MiB 后，会尝试压缩并归档前 32 MiB，同时保持核心的日志文件描述符可用。文件系统不支持在线移除文件前段时，服务保留原文件，在下次打开该大文件前再尝试轮转。繁忙或无法在线轮转的系统需留意剩余磁盘空间。

## 与其他 sing-box 服务共存

本服务不再修改宿主机系统代理或系统 DNS，也不会创建托盘、窗口或桌面自启动项。请求代理选择 `None` 时明确直连；选择 `System` 时根据目标地址读取进程环境中的 `HTTPS_PROXY`、`HTTP_PROXY`、`ALL_PROXY` 和 `NO_PROXY`，也支持对应的小写变量。协议专用变量优先于 `ALL_PROXY`，命中 `NO_PROXY` 的目标绕过环境代理。

与其他 headless 服务共存时，只需确保以下资源不重复：

- `WEBUI_LISTEN` 监听端口；
- sing-box 配置中的入站端口和 Clash API 控制端口；
- 二进制所在目录及其同级 `data/` 数据目录。

因此，只要端口和数据目录独立，本项目不会主动修改或重启其他 sing-box 服务。

## systemd 部署

示例文件：

- `build/linux/gui.for.singbox-headless.service`
- `build/linux/gui.for.singbox-headless.env.example`

示例安装：

```bash
sudo install -d -o gui-for-singbox -g gui-for-singbox /opt/GUI.for.SingBox
sudo install -m 0755 build/bin/GUI.for.SingBox /opt/GUI.for.SingBox/GUI.for.SingBox
sudo install -d -o gui-for-singbox -g gui-for-singbox /opt/GUI.for.SingBox/data
sudo install -m 0644 build/linux/gui.for.singbox-headless.service \
  /etc/systemd/system/gui.for.singbox-headless.service
sudo install -m 0600 build/linux/gui.for.singbox-headless.env.example \
  /etc/default/gui.for.singbox-headless
sudo systemctl daemon-reload
sudo systemctl enable --now gui.for.singbox-headless
```

远程监听时务必设置强 Token，并通过防火墙、HTTPS 反向代理或可信内网限制访问。

## 原地重建并重启

```bash
./scripts/rebuild-restart-headless.sh
```

常用选项：

- `--no-install`：跳过 `pnpm install`
- `--service <name>`：指定 systemd unit
- `--install-path <绝对路径>`：指定自定义 unit 的程序文件，必须与 ExecStart 一致
- `--status-only`：只查看服务状态
- `--restart-only`：仅重启服务

脚本先核对指定 unit 的 ExecStart。按示例安装时，脚本会在 `/opt/GUI.for.SingBox/` 原子替换程序并保留 `GUI.for.SingBox.previous`。重启失败或显式设置的 `WEBUI_HEALTH_URL` 检查失败时，脚本会尝试恢复原程序并重启。若 unit 直接从当前仓库的 `build/bin/GUI.for.SingBox` 启动，脚本先在同目录构建临时程序，再保存旧版本并替换。两种安装方式都会核查服务是否处于活动状态。升级前请备份实际程序同级的 `data/`，脚本不会迁移数据目录。

## 测试

```bash
make test
```

该命令包含生产构建、Go 单元测试、前端类型检查、前端单元测试、任务路径保护和部署脚本检查。运行前请先执行 `make install`。需要在本机验证真实核心时，可将 `SING_BOX_DNS_TEST_BINARY` 设为一个可执行文件的绝对路径，并将 `SING_BOX_TEST_BINARIES` 设为以冒号分隔的核心绝对路径列表。未提供核心时部分集成测试会跳过。

进一步检查可执行以下命令。

```bash
go vet ./...
go test -race -count=1 ./...
(cd frontend && pnpm lint:utilities && pnpm exec oxlint . && pnpm exec eslint .)
shellcheck scripts/*.sh
```

## 主要目录

```text
bridge/                  WebUI RPC、事件、网络、核心进程与文件操作
frontend/                Vue WebUI
taskworker/              定时任务 worker
build/linux/             systemd 与环境变量示例
scripts/                 构建、重启和部署配置测试
```
