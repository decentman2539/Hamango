# Hamango（漫仓）

Hamango 是面向私人漫画收藏的自托管书库。用标签和书名查找漫画，浏览系列、维护书单，在不同设备上接着读。Go 服务同时提供 Vue 3 前端和 HTTP API，书目、账号和阅读进度保存在 SQLite。

打开 `/api/docs` 查阅接口，或从 `/api/openapi.json` 读取 OpenAPI 定义。两者均可匿名访问。在「我的账户 → API 密钥」创建密钥，通过 `X-API-Key` 请求头调用受保护的接口，权限随账号。

[架构与模块](ARCHITECTURE.md) · [更新记录](CHANGELOG.md) · [日志排障](doc/logging.md)

## 启动本地书架

在仓库根目录执行。后端需要 Go 1.22 或更新版本、CGO 和 C 编译器。前端随同一个 Go 服务提供。阅读 PDF 和运行完整浏览器验收还需要 Poppler 的 `pdfinfo` 和 `pdftoppm`，Ubuntu 可安装 `poppler-utils`。样本生成器需要 Python 3 和 Pillow 12.1.1，若本机尚未安装，可执行 `python3 -m venv .local/venv && .local/venv/bin/pip install Pillow==12.1.1`，然后用该环境的 Python 运行生成器。

```sh
python3 scripts/samples.py
(cd web && npm ci && npm run build)
go test ./...
./scripts/build-local.sh
./.local/hamango
```

打开 [本地书架](http://127.0.0.1:18082)，首次访问时创建本地管理员并登录。管理员可在导航菜单添加读者。选择 Moon Atlas 可连续翻到第 10 页，登录同一账号可在另一浏览器续读。无痕阅读从第一页开始，不保存页码。按 Ctrl+C 停止服务，重新运行最后一条命令即可读取原书库。样书与后来加入的漫画共用默认目录 `.local/library`。清理样书时按文件名选择 Moon Atlas.cbz、Fern Valley.cbz 和 Amber Coast.cbz。

书库索引、账号、标签和个人阅读进度保存在 `.local/catalog.sqlite`，可用 `-database` 指定数据库。详情页可编辑标签，书架“筛选”支持多个标签取交集。

## 容器部署

在仓库根目录构建镜像。可使用上面生成的样书，也可以在构建前将漫画放入该目录。下面的示例将 `.local/library` 以只读方式挂载到 `/books`，使用独立数据卷保存书库状态。

```sh
mkdir -p .local/library
docker build --build-arg VERSION="$(cat VERSION)-dev.local+g$(git rev-parse --short=12 HEAD)" --build-arg REVISION="$(git rev-parse HEAD)" -t hamango:latest .
docker run -d --name Hamango -p 127.0.0.1:18082:8080 \
  -v "$PWD/.local/library:/books:ro" -v hamango-data:/data hamango:latest
```

首次打开[本地书架](http://127.0.0.1:18082)创建管理员。镜像以 UID/GID 65532 运行。使用 [Unraid 模板](deploy/unraid/my-Hamango.xml)时，选择可写的数据目录和只读的漫画目录，按需设置主机端口。已有实例应沿用原来的挂载和启动参数。

## 数据与备份

Hamango 自行管理图片缓存，无需额外服务。Docker 默认将业务数据放在 `/data/catalog.sqlite`，自动封面、书卡、预览和省流图放在 `/data/cache/images.sqlite`。自定义主库文件名时，图片库放在 `<主库文件名>.cache/images.sqlite`。管理员可在「管理书库 → 图片缓存」中查看占用、按库清理和预热封面。

用 SQLite 在线备份或停服备份主库即可保留手动选页和上传封面。缓存可重建，原漫画需单独保管。首次升级会自动复制旧封面并尝试收缩主库，请为图片库、写入日志和临时文件留出空间。回退时先停服并另存当前主库和相关 WAL，再一起还原备份时的主库、程序和前端。

## 运行与开发

书架、登录和阅读请求都经由 Go 服务处理。请从仓库根目录启动服务，浏览器访问 `http://127.0.0.1:18082`。如果首页打不开，先访问 `http://127.0.0.1:18082/healthz` 检查服务是否正常。健康检查通过但首页返回 404 时，确认 `web/dist/index.html` 已生成，并核对启动服务时的工作目录。

新版前端使用 Vue 3、TypeScript 和 Vite，本机验证使用 Node 24 和 npm 11。在 Go 服务运行时，可在 web 目录运行 `npm run dev` 单独启动前端开发服务器。默认转发 API 请求至 `http://127.0.0.1:18082`。测试其他 Go 实例时，可运行 `HAMANGO_BACKEND=http://127.0.0.1:18730 npm run dev`。书架支持手动扫描子目录中的 CBZ 和 ZIP。

管理员从导航中的“管理书库”添加本机目录，并在“读者可访问的书库”中分配权限。原有读者默认保留第一个书库的访问权，新添加的书库需要管理员勾选授权。

PDF 漫画需要 Poppler 的 `pdfinfo` 和 `pdftoppm`（Debian、Ubuntu 软件包名为 `poppler-utils`）。将 PDF 放入书库后扫描，支持按页阅读、续读、选择封面和下载原文件。
