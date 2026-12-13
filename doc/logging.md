# MangaGopher 日志排障

服务把单行 JSON 写到标准错误。先按故障前后的时间范围查 `level`、`msg` 和 `result`，再沿 `request_id`、`job_id` 或 `run_id` 关联。服务启动时的 `service.start` 带版本和提交号。离线 Komga 导入工具将诊断写到标准错误，标准输出仍是导入报告。

## 在哪查

下面的命令在安装了 Docker 和 jq 的主机执行。Docker 读取标准错误需要合并两个输出流。使用 `fromjson?` 跳过旧版的普通文本行。查最近 30 分钟的失败、慢请求、浏览器异常和日志丢弃。

```sh
docker logs --since 30m MangaGopher 2>&1 |
  jq -Rc 'fromjson? | select(.level=="ERROR" or .level=="WARN")'
```

浏览器网络面板的响应头 `X-Request-ID` 由服务端生成。将下面的值替换为实际请求号。浏览器上报本身也会有一个请求号，`source_request_id` 才是原请求。默认快速成功请求只计入汇总，可能只查到浏览器样本。要追踪每次成功请求可短期开启 debug 复现。

```sh
docker logs --since 2h MangaGopher 2>&1 |
  jq -Rc --arg id '替换为请求号' 'fromjson? | select(.request_id==$id or .source_request_id==$id)'
```

如果由 systemd 用户服务启动，请将示例中的服务名替换为实际名称。先从 `scan.finish` 找到任务编号和本次扫描的 `run_id`，然后筛选目录、归档和书架写入。首次同步启动扫描结束后才分配任务号。用同样的过滤表达式也能查询 Docker 输出。

```sh
journalctl --user -u mangagopher.service --since '1 hour ago' -o cat |
  jq -Rc 'fromjson? | select(.msg=="scan.finish" or .msg=="index.recommendations" or .msg=="covers.warm")'
journalctl --user -u mangagopher.service --since '1 hour ago' -o cat |
  jq -Rc --arg run '替换为运行号' 'fromjson? | select(.run_id==$run)'
```

看哪些请求慢、失败多或传输量大。输出按有效时间窗口和路由汇总。时间单位由字段后缀标明。

```sh
docker logs --since 1h MangaGopher 2>&1 |
  jq -Rr 'fromjson? | select(.msg=="http.summary") | [.time,.route,.count,.failed,.slow,.avg_ms,.max_ms,.bytes,.cache_hits,.cache_misses] | @tsv'
```

按图片格式查每分钟的处理次数、失败数、平均和最大耗时，以及累计解码、编码耗时。最后两列以微秒计。多个任务可同时执行，累计值不代表实际经过的时间。

```sh
docker logs --since 1h MangaGopher 2>&1 |
  jq -Rr 'fromjson? | select(.msg=="stage.summary" and .event=="image.codec") | [.time,.format,.count,.failed,.avg_ms,.max_ms,.decode_us,.encode_us] | @tsv'
```

## 如何判断故障阶段

| 现象 | 先查什么 |
| --- | --- |
| 启动或扫描变慢 | `catalog.restore` 看恢复规模和时间。`scan.start`、`scan.progress`、`scan.retry` 和 `scan.finish` 按任务号查。查看 `opened`、`open_reasons`、`warnings` 及 `state`。按运行号查看 `scan.walk`、`scan.archive`、`scan.file_error`、`index.shelf`。文件相对路径的 SHA-256 前 16 个十六进制字符用于比对 `file_ref`，管理员可在任务历史看具体失败文件。 |
| 编辑后推荐没有更新 | `index.recommendations` 给出修订号、首次构建、是否重建、变更数、书目和倒排键数量。后台合并多次编辑，一次刷新可能对应多个请求。错误时查同名事件后续重试结果。 |
| 书架、详情慢 | `http.request` 看模板路由、`query_ms` 或 `detail_ms`、`json_ms`、`first_write_ms`、`duration_ms` 和 `encoding`。JSON 耗时包含写出，阶段可能重叠。 |
| 翻页或预览慢 | 对照 `variant`、`archive_hit`、`cache`、`queue_ms`、`codec_ms` 和 `original_fallback`。用相同请求号找 `image.codec`、`image.pdf`、`image.card`、`page.fallback`、`cache.*`。查看格式、宽高、输入输出字节、`decode_us` 和 `encode_us`。原生合并转码的 `stage=transcode` 将整段工作计入 decode，无法拆分。解码可能含解压、读取和预算等待。 |
| 服务端很快但浏览器很慢 | 服务端 `bytes` 是 ResponseWriter 接受的正文大小，`first_write_ms` 是首次提交响应的时间。浏览器 `browser.load` 中 `server_ms` 来自 Server-Timing，`wait_ms` 从资源请求开始到响应开始，`transfer_ms` 为接收正文时间，`ready_ms` 为资源总时间或单页 decode 完成时间。不能用相减结果当作精确网络延迟或纯解码耗时。 |
| 返回 200 但图片不完整 | 同时检查 `result=aborted/failed/panic` 和 `operation`。响应头发出后无法修改状态码。已取消请求计入 `canceled`。内部错误用 `error`、`error_type` 和 `stack` 定位处理位置。普通 Go 错误栈从记录错误的位置开始，panic 包含发生处，外部进程仅能提供退出状态。 |

## 详细程度和容量

- 默认 `MG_LOG_LEVEL=info`。每分钟及正常退出时按有流量的路由输出 `http.summary`，按阶段和输入格式输出 `stage.summary`，包括归档分析、图片编解码、书卡和 PDF 渲染。正常快速请求仅进入汇总。记录任务边界、异常、4xx、已受理的扫描和耗时至少 500 ms 的请求或热点操作。汇总里的缓存数只统计明确标记的请求，合并、304 验证和绕过缓存单独看。
- 短期排障可设 `MG_LOG_LEVEL=debug` 并重启服务，复现后恢复 info。debug 增加成功请求、归档和编解码明细。每分钟同一事件、路由和结果最多保留 10 条受限明细，后续计入 `log.suppressed`。debug 放开常规成功事件限制，错误仍限流。高频事件可能合并不同原因的故障。队列最多 256 条，单条最多 8 KiB。队列满、超长或写失败会计入 `log.dropped`，输出恢复后检查该值。关闭最多等 2 秒。强制终止、持续写失败或容器被移除时可能丢失日志。
- 浏览器只向同源、需登录的 `POST /api/me/diagnostics` 发送异常和至少 1.5 秒的慢样本。每个页面实例按类别和成功或失败分别限为 15 秒一次。请求体上限 512 字节。无响应头、缓存复用、网络离线或计时不可用时可能缺少 ID、时间或整条样本。浏览器报告仅供诊断。日志不接收书名、路径、URL、搜索词、凭据、请求正文和任意异常文本。未知错误按类型和栈定位。明细可能含书库 ID、卷册 ID 和页码，限管理员查阅。
- Unraid 模板的 Extra Parameters 使用 `--log-opt max-size=20m --log-opt max-file=5`，按当前 json-file 驱动估算每容器约 100 MiB，保留时长随写入量变化。已有容器需要在自己的模板合并参数并重建才会采用，保留已有挂载、端口和环境变量。通过 `docker inspect --format "{{json .HostConfig.LogConfig}}" MangaGopher` 确认。主机若已统一设置轮转，检查实际生效参数，避免重复配置。直接重定向到普通文件不会自动轮转。开发机可用 `journalctl --disk-usage` 查看 journal 总量，其保留受主机策略控制。[Docker 轮转配置](https://docs.docker.com/engine/logging/drivers/json-file/)
- SQLite 保留管理员任务历史和业务数据，运行诊断不写入书库数据库。需要跨容器替换保存、跨主机搜索或告警时，可从容器日志采集到 Loki，单独设置存储保留和磁盘配额。标签只选服务、主机、环境等低基数字段，按 JSON 字段查询请求、卷册和任务 ID。[Loki 标签指南](https://grafana.com/docs/loki/latest/get-started/labels/bp-labels/)
