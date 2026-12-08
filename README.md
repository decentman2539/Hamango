# MangaGopher

MangaGopher 是面向私人漫画收藏的自托管书库。用标签和书名查找漫画，浏览系列、维护书单，在不同设备上接着读。Go 服务同时提供 Vue 3 前端和 HTTP API，书目、账号和阅读进度保存在 SQLite。

[架构与模块](ARCHITECTURE.md) · [更新记录](CHANGELOG.md)

## 启动本地书架

在仓库根目录执行。后端需要 Go 1.22 或更新版本，只用标准库。前端随同一个 Go 服务提供。样本生成器需要 Python 3 和 Pillow 12.1.1，若本机尚未安装，可执行 `python3 -m venv .local/venv && .local/venv/bin/pip install Pillow==12.1.1`，然后用该环境的 Python 运行生成器。

```sh
python3 scripts/samples.py
go test ./...
go run ./cmd/mangagopher
```

打开 [本地书架](http://127.0.0.1:18082)，选择 Moon Atlas 可连续翻到第 10 页。按 Ctrl+C 停止服务，重新运行最后一条命令即可读取原书库。需要清理时，在仓库根目录运行 `rm -rf -- .local/library` 删除模拟书库。
