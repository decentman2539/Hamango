<img src="web/public/logo.png" alt="漫仓" width="88" align="right">

# Hamango · 漫仓

漫仓是一款自托管的漫画管理与阅读工具。单行本、连载和番外即使分散在不同目录，也能按系列一起读，无需改名或搬动原文件。

支持 CBZ、ZIP、CBR、RAR、PDF 和 EPUB。网页和 API 由同一个 Go 服务提供，数据存入 SQLite。

## 主要功能

- **跨库整理系列**：在「系列合集 → 自动」里打开一部作品。漫仓根据书名和作者整理各卷，再比对内页画面，折叠同一卷的不同译本和扫描版。点「全部版本」即可展开挑选。
- **组合筛选**：找没读过的科幻短篇时，在书架点「筛选」，选中「科幻」「短篇」两个标签，再勾选「未读」。点标签旁的减号还能排除不想看的题材。
- **双页与条漫**：读单行本时，在「阅读设置 → 页面布局」选「双页（封面单独显示）」。条漫会自动切到竖向滚动，按住进度条上移，再左右拖动，就能精确定位到长图中间。换设备后用同一账号从首页「继续阅读」接着看。
- **跳过卷末广告**：管理员在阅读器里按 `T` 打开缩略图，长按第一张广告页，点「选至末页 → 标记广告」。所有读者都会跳过这些页，原文件保持不变。
- **用 API 自动入库**：管理员在「我的账户 → API 密钥」创建密钥。下载完成后，让脚本调用 `POST /api/library/scan`，传入书库 ID（`library`）和相对目录（`directory`），只扫描有新漫画的文件夹。在 `/api/docs` 可复制 cURL 示例。

## 性能实测

在「阅读设置 → 阅读画质」中切换到「省流」，可以减少 ZIP 和 CBZ 漫画的传输量。实测一卷 200 页的 JPEG 漫画，原图共 348.2 MiB，省流图共 73.7 MiB，**少传了 79%**。

| 操作 | 耗时 | 进程峰值内存 |
| --- | ---: | ---: |
| 首次生成并返回 200 张缩略图 | 986 ms | 47 MiB |
| 再次读取同一批缩略图 | 36 ms | 51 MiB |
| 生成并返回 200 张省流图 | 1.36 s | 73 MiB |
| 逐页比对两卷漫画（各 200 页） | 1.27 s | 83 MiB |

<details>
<summary>测试环境与首次建库</summary>

在 NAS 上用独立容器测试，限用 8 核 CPU、3 GiB 内存。漫画为只读挂载的 ZIP，数据库放在内存盘。每轮从空库开始，按表中顺序测试，图片请求并发数为 6。耗时取 3 轮本机 HTTP 请求的中位数，内存取每项操作期间的最高进程 RSS，每 5 ms 采样一次。

另取 972 卷 ZIP（290,154 页，19.77 GiB）从头建索引。首轮耗时 13.69 秒。保留系统文件缓存，换空库再跑两轮，分别为 344 和 317 毫秒。三轮均成功打开全部归档，进程峰值 RSS 最高为 41 MiB。计时截至扫描完成，不含后续封面生成。

</details>

## Docker 部署

[Docker Hub](https://hub.docker.com/r/decentman123/hamango) 提供 Linux amd64 和 arm64 镜像。将 `/path/to/comics` 换成漫画目录的绝对路径：

```sh
docker run -d --name hamango -p 127.0.0.1:18082:8080 \
  -v "/path/to/comics:/books:ro" -v hamango-data:/data \
  decentman123/hamango:0.1.2
```

打开[本地书架](http://127.0.0.1:18082)创建管理员账号。局域网访问时，将命令和地址中的 `127.0.0.1` 换成服务器的局域网 IP。

容器以 UID 65532 只读访问漫画目录。书目、账号和进度保存在 `hamango-data` 卷中。

<details>
<summary>Docker 构建</summary>

在装有 Git 和 Docker 的机器上，拉取源码并构建本地镜像：

```sh
git clone https://github.com/decentman2539/Hamango.git
cd Hamango
docker build -t hamango:local \
  --build-arg VERSION="$(cat VERSION)-dev.local+g$(git rev-parse --short=12 HEAD)" \
  --build-arg REVISION="$(git rev-parse HEAD)" .
```

将上方 `docker run` 命令中的镜像名换成 `hamango:local` 即可运行本地构建。

</details>

<details>
<summary>从源码运行</summary>

需要 Go 1.22+、C 编译器、Node.js 22.12+ 和 npm。阅读 PDF 还需安装 `poppler-utils`。

在仓库根目录执行以下命令。将漫画放入 `.local/library`，或运行 `python3 scripts/samples.py` 生成三本样书（需 Pillow 和 DejaVu Sans 字体）。

```sh
mkdir -p .local/library
npm --prefix web ci
npm --prefix web run build
./scripts/build-local.sh
./.local/hamango
```

</details>

[项目架构](ARCHITECTURE.md) · [更新记录](CHANGELOG.md) · [日志排障](doc/logging.md) · [AGPL-3.0-only](LICENSE)
