<img src="web/public/logo.png" alt="仓鼠 Mango" width="88" align="right">

# Hamango · 漫仓

自托管漫画书库。漫画放在 NAS 上，用浏览器就能读。支持 CBZ、ZIP、CBR、RAR、PDF 和 EPUB。

## 特色

- **跨库整理**：同一系列自动归入合集。通过画面对比识别同卷的不同版本，默认折叠显示。
- **组合检索**：书名和标签可以一起搜，也能筛出某位作者的未读作品，再排除指定题材。
- **阅读与续读**：支持单页、双页、连续滚动和跨设备续读。读条漫时，拖动进度条就能跳到长图中间。
- **跳过广告页**：管理员在缩略图中批量标记，阅读时自动跳过，不改动原文件。

**Unraid 实测**：5 个书库，约 757 万页。已有索引时，一次启动复扫 53,180 卷耗时 **0.89 秒**（不含首次入库和封面生成）。

## Docker 部署

将 `/path/to/comics` 换成漫画目录的绝对路径。局域网访问时，把命令和访问地址中的 `127.0.0.1` 换成 NAS 的局域网 IP。

```sh
git clone https://github.com/decentman2539/Hamango.git
cd Hamango
docker build -t hamango:latest \
  --build-arg VERSION="$(cat VERSION)-dev.local+g$(git rev-parse --short=12 HEAD)" \
  --build-arg REVISION="$(git rev-parse HEAD)" .
docker run -d --name Hamango -p 127.0.0.1:18082:8080 \
  -v "/path/to/comics:/books:ro" -v hamango-data:/data hamango:latest
```

打开 [http://127.0.0.1:18082](http://127.0.0.1:18082) 创建管理员。容器以 UID 65532 只读访问漫画目录，书目、账号和进度保存在 `hamango-data` 卷中。

## 客户端与 API

在「我的账户 → API 密钥」查看 OPDS 2.0、Mihon（Komga 扩展）和 KOReader 的连接信息。接口文档：`/api/docs`，OpenAPI：`/api/openapi.json`。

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

[Unraid 模板](deploy/unraid/my-Hamango.xml) · [项目架构](ARCHITECTURE.md) · [更新记录](CHANGELOG.md) · [日志排障](doc/logging.md) · [许可证：AGPL-3.0-only](LICENSE)
