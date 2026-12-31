# Hamango 日志排障

服务把单行 JSON 写到标准错误。先按故障前后的时间范围查 `level`、`msg` 和 `result`，再沿 `request_id`、`job_id` 或 `run_id` 关联。服务启动时的 `service.start` 带版本和提交号。离线 Komga 导入工具将诊断写到标准错误，标准输出仍是导入报告。

## 开发与评审约束

每次改代码都核对相关打点。日志契约由 `internal/observability`（下称 `obs`）维护。服务端只通过该入口输出单行 JSON 到标准错误。命令行工具的业务输出与诊断分开，前端沿用同源诊断接口及其字段白名单。

- 事件名写在 `msg`，采用固定小写 `域.动作`，例如 `scan.archive`。字段名用小写下划线，类型稳定。次数和字节数为整数，布尔值用布尔类型，时间单位显式标注 `_ms` 或 `_us`。用 `slog.Attr` 传值，不把动态值拼入事件名或输出整段对象。保留公共字段 `time`、`level`、`msg`、`result`、`duration_ms` 的唯一归属。
- 任务边界用 `obs.Event(ctx, name, start, err, ...)`，在工作开始时取时间，在返回处记录最终结果。可恢复的警告用 `obs.Warn` 和固定结果码。高频读写、单文件和单页用 `obs.Measure`，默认走阶段汇总。汇总维度只用固定、有限的值，不按书名、ID 或错误文本分桶。后台批处理记录总数、成功或失败数及必要的进度，避免按条输出 info。
- HTTP 走 `obs.NewMux` 的模板路由和统一中间件。沿用请求上下文，处理协程用 `obs.Note` 补阶段字段。内部失败将原始 error 交给 `obs.Fail` 或 `obs.Failed` 统一脱敏和记录栈，不另打同一错误，不覆盖已发出的响应。正常 4xx、取消、降级和 panic 按实际结果区分。异步任务传递适用的 `job_id`、`run_id`，浏览器关联服务端签发的请求号用 `source_request_id`。
- 自定义字段同样遵循隐私限制。禁止打印凭据、Cookie、查询串、原始 URL、请求或响应内容、文件路径、书名和任意外部文本，禁止自行拼接错误或栈。需要追踪文件时沿用 `file_ref`。调试模式同样适用。
- 增删或改变字段时同步检查调用方、汇总、测试与下方查询示例。用成功和异常样本验证结果、耗时、关联字段、脱敏和输出量。变更说明记录检查结果。

## 在哪查

启用独立更新服务后，若 `service.startup` 出现 `stage=update_paths`，检查 `HAMANGO_UPDATE_DIR`、`-library` 和 `-database` 是否为绝对路径。不要把数据放在源码发布目录内。

程序更新先查 `GET /api/admin/update` 和 `POST /api/admin/update`。访问正式版列表会记录总耗时 `release_ms`、已请求页数 `release_pages` 和最近的 `release_status`。例如 `release_pages=2` 且 `release_status=503` 表示第二页请求失败，不会返回缺少中间版本的列表。409 表示未启用、目标变化或正在更新；502 表示无法核对或未能确认受理；202 只表示受理。沿请求号查 `update.trigger` 的 `mode`、目标 `version`、`result`、`duration_ms`。管理员可通过 `?progress=1` 查询本地结果；重启或恢复期间可能暂时无法连接或返回 503。

用 `journalctl --user -u hamango-update.service -o cat` 查看宿主机独立服务的 JSON 日志。按时间、方式和目标版找到 `update.guard`，按 `job` 关联该次更新的 `state` 和累计 `duration_ms`。失败看 `update.failure` 的 `stage`（preflight 校验实例、prepare 拉取或构建、stop 停服、snapshot 快照、switch 切换、health 启动检查）、`reason`（异常类型）及命令退出码 `code`。不记录命令参数、凭据、发布正文和构建输出。例：`health` 超时后先看是否出现 `rolling_back`，再找 `rolled_back`，最后核对旧版的 `/version` 和 `/healthz`。若出现 `update.status_error`，表示未能写入回滚中间状态，仍会尝试恢复。若出现 `update.recovery`、`recovery_failed` 或 `update.stopped`，保留更新目录和主库，按 [在线更新](../README.md#在线更新) 核对现场。网络断开或关闭弹窗不会取消已受理的任务。

下面的命令在安装了 Docker 和 jq 的主机执行。Docker 读取标准错误需要合并两个输出流。使用 `fromjson?` 跳过旧版的普通文本行。查最近 30 分钟的失败、慢请求、浏览器异常和日志丢弃。

```sh
docker logs --since 30m Hamango 2>&1 |
  jq -Rc 'fromjson? | select(.level=="ERROR" or .level=="WARN")'
```

浏览器网络面板的响应头 `X-Request-ID` 由服务端生成。将下面的值替换为实际请求号。浏览器上报本身也会有一个请求号，`source_request_id` 才是原请求。默认快速成功请求只计入汇总，可能只查到浏览器样本。要追踪每次成功请求可短期开启 debug 复现。

```sh
docker logs --since 2h Hamango 2>&1 |
  jq -Rc --arg id '替换为请求号' 'fromjson? | select(.request_id==$id or .source_request_id==$id)'
```

如果由 systemd 用户服务启动，请将示例中的服务名替换为实际名称。先从 `scan.finish` 找到任务编号和本次扫描的 `run_id`，然后筛选目录、归档和书架写入。首次同步启动扫描结束后才分配任务号。用同样的过滤表达式也能查询 Docker 输出。

```sh
journalctl --user -u hamango.service --since '1 hour ago' -o cat |
  jq -Rc 'fromjson? | select(.msg=="scan.finish" or .msg=="index.tags" or .msg=="index.recommendations" or .msg=="index.work_aliases" or .msg=="index.work_editions" or .msg=="index.work_progress" or .msg=="index.image_cover" or .msg=="index.image_search" or .msg=="index.work_retry" or .msg=="index.work_page" or .msg=="covers.warm")'
journalctl --user -u hamango.service --since '1 hour ago' -o cat |
  jq -Rc --arg run '替换为运行号' 'fromjson? | select(.run_id==$run)'
```

管理员可先在服务器看板点列头按耗时、失败或流量排序，再按路由查日志。HTTP 中间件从进入到处理器返回直接计时，含鉴权和写响应，不含客户端接收和渲染。内存计数先于逐条日志的级别和限流判断，关闭 debug 仍能统计。看板和 `http.summary` 共用计量。日志写出延迟时一条汇总可以包含多个桶。

看板按自然分钟持久化接口汇总，保留 90 天。近 30 分钟按分钟展示，近 24 小时和按日期查询按小时展示。峰值是当前范围内单段请求数的最大值，包含自动轮询，当前时段可能未结束。按原生 API、Mihon、OPDS 和 KOReader 的注册模板归组。鉴权、跨站检查提前拒绝时也按注册模板计数。排除看板自身、独立文档页、静态资源、健康检查及找不到方法与模板的请求。HEAD 按对应 GET 模板归组，响应正文计零。4xx 拒绝和取消另计，失败包括 5xx、处理失败、异常和中止，耗时达到 500 ms 也计入慢请求。

`http.summary` 的平均、最长和慢请求数包含取消，`slow_canceled` 是耗时达到 500 ms 的取消次数。看板分位数与日志 `p95_ms`、`p99_ms` 共用非取消样本（`latency_samples`，包括拒绝和失败）。同一区间先合并分桶再按最近秩取上界，最多高估 12.5%，不超过实测最大值。样本较少时 P99 可能就是最大值。旧分钟保留原指标，不补算分位和慢取消。看板 `latencySamples`、`canceledSamples` 分别表示两种新统计覆盖的请求数。无分位样本时接口给 0，页面显示「—」。

`page.summary` 把已识别图片按 `variant` 分为 thumbnail、warm、original、png 和 save，属于路由流量的子集，不能与 `http.summary` 相加。慢请求先看 `file_check_ms`、`file_check_shared` 和 `file_version_unavailable`，再核对 `preview_read_ms`、`archive_ms`、`codec_ms`、`preview_write_ms`。同一请求中多页预热和复查的缓存耗时累加，同步写入与后台 `image.verify` 分开。

`variant=save` 表示走了省流路径，不能据此判定实际传输了压缩图。对照 `http.request` 的 `original_fallback`、`bytes` 和 `result`：回退时仍可能传原图，取消时字节数不是整页大小。`large_only=true` 表示由大图优化策略选中。PNG 在前 64 KiB 内不能确认静态图时保留原图；转换异常另查 `page.fallback`。浏览器的手动画质偏好仅存于本机，日志无法区分手动和自动选择。

已识别的页面图片或页面尺寸请求取消且总耗时达到 500 ms 时，默认按 INFO 记录 `http.request`，结果仍为 `canceled`。同一路由的取消每分钟最多 10 条明细，超出部分看 `log.suppressed`，汇总仍计全部请求。更快的取消只在 debug 有明细。看板「慢请求 6（均已取消） 取消 12」表示 12 次取消中有 6 次达到阈值。跨旧数据时仅把已分类的慢取消当作下限。

书目核对用同一 `run_id` 对照 `scan.walk`、`scan.catalog`、`index.shelf`。`scan.catalog.books` 是本轮范围内的有效卷数；热扫描中 `index.shelf.books` 只计进入提交的卷数，`indexed` 是写入书架分析的卷数，`removed` 是移出在线书目的卷数。无差异时可以没有 `index.shelf`。这几个数字和搜图的 `scan.finish.indexed` 含义不同。

`scan.archive.file_bytes` 是归档大小（原 `bytes`），`read_bytes` 才是单卷分析阶段观察到的原文件读取量，`zip_fingerprint=true` 表示使用 `zip1:` 标识，`fast_fingerprint=true` 涵盖大 ZIP/CBZ/EPUB（`zip1:`）、RAR/CBR（`rar1:`）与 PDF（`pdf1:`）的轻量识别。`metadata_deferred=true` 表示快速扫描暂缓读取固实 RAR 深处的 ComicInfo.xml，可用「刷新元数据」「分析书库」或「深度扫描」补读。

`scan.archive.external_pdf=true` 表示 PDF 计页走外部工具，`scan.catalog.external_pdfs` 统计本次尝试分析的 PDF 数。即使 `read_bytes` 很小，`pdfinfo` 也可能读取整个文件或重复读取同一区段。`scan.catalog.archive_read_bytes` 汇总本次任务书目分析和旧身份兼容校验时经归档读取器返回的字节数，不统计外部 PDF 工具、封面预热、独立补录或正文阶段，也不代表物理磁盘流量。停止任务看任务历史、`POST /api/tasks/cancel` 的 `job_id` 和 debug 级别的 `scan.finish.state=canceled`，原进程留下的运行任务在下次启动记为 `interrupted`。

首次分批上架时，`scan.walk.streaming=true` 的耗时包括遍历、分析和提交，不能与各阶段相加。长任务每约 30 秒的 `scan.progress` 中，`discovered` 为已发现的候选数，`processed` 为已处理数（含坏卷），`published` 只计成功提交的书目。此时 `total=0` 表示尚不确定总数。失败时按同一 `run_id` 核对最后成功的 `index.shelf`。后台归档读取的等待时间包含在 `scan.archive`、`image.codec` 或对应外层任务的耗时中。

`POST /api/libraries` 的 201 表示库和首次全量任务已登记。按 `request_id` 查看 `library.image_search`、`library.auto_collections` 的 `library_id`、`job_id` 和登记耗时。任务号同响应头 `X-Scan-Job-Id`，可查 `GET /api/tasks/status?jobId=编号`；排队时尚无 `scan.start`，运行后按同一 `job_id` 对照 `scan.finish`。登记失败查 HTTP 500；权限、目录校验和请求取消查 HTTP 结果。任务受理后不随请求结束取消。示例：`jq -c 'select(.job_id == 42)'`。

全局定时扫描按 `GET/PUT /api/admin/scan-schedule` 排查读取、权限、参数、取消和写库失败，保存成功记录 `library.scan_schedule` 的 `mode` 和耗时。调度读取或提交失败查 `scan.schedule_read`、`scan.schedule_start`。按书库查看 `scan.start.scheduled`，用 `scan.finish` 的 `run_id` 对照 `scan.walk`：`changed_paths` 为合并后的增量路径数，`files` 为检查的文件数，`directories` 为递归遍历的目录数。基线或降级核对时 `changed_paths=0`，未变归档不应计入 `opened`。无变化的库没有扫描任务；分钟汇总或 debug 查 `scan.schedule_idle`。debug 下 `scan.schedule_start` 中 `fallback=true` 表示未能使用可靠的通知。监听错误查 `scan.watch`，丢失事件后重新建立基线。`scan.watch` 带 `stage=submit` 表示实时批次登记失败，保留原批次重试。实时监听已经提交的变化不再由后续计划重复提交，计划仍接管未解决范围。示例：`jq -c 'select(.msg=="scan.watch" or .msg=="scan.schedule_idle" or .msg=="scan.walk" or (.msg=="scan.start" and .scheduled))'`。不记录路径或文件名。

自动调节只在额度变化时记录 `library.io_concurrency`。比较 `previous_scan`、`previous_background` 与 `scan`、`background`，下降为持续慢读（含 `ReadDir` 与前台交互慢响应，后者附 `reason=foreground`），上升为连续平稳。对照 `GET /api/admin/concurrency` 的 `limits`（设定上限）、`effective`（当前派发上限）及 `backgroundReads`（阅读和浏览优先后实际读取额度）。单次慢读、前台临时收紧和无样本期间不记录调档事件。不能据此定位物理盘或其他进程。

自动模式下，即使读取额度为 1，连续小块读仍可能使扫描主动让读。按 `run_id` 查看 `scan.catalog` 的 `io_pauses`（等待次数）与 `io_pause_ms`（实际累计等待毫秒，含停止前已等待部分）。该时间已包含在扫描耗时中，不是设备响应时间，也不含等待读取名额的时间。固定模式或未触发时两项均为 0。取消任务和失败也由同一事件汇总，取消见 debug 日志。

保存并发上限的成功事件为 `library.concurrency`，查看 `automatic`、`scan`、`background`、`transcodes`、`previews` 和 `duration_ms`。不接受 gzip 或 identity 时返回 406，设置不会写入。参数错误、非管理员、落库失败和取消按 `PUT /api/admin/concurrency` 查统一 HTTP 结果。概览看 `GET /api/admin/overview` 的 `query_ms`，引导按 `PUT /api/me/guide` 查 204、400、401 和服务端失败；400 时核对 OpenAPI 中的现行区域，单步引导已移除，均不打印请求内容。本人头像按 `PUT /api/me/avatar`、`DELETE /api/me/avatar` 查 HTTP 汇总及耗时，设置成功 200、移除成功 204；400 检查格式与尺寸，401 检查会话，413 检查 64 KiB 上限，500 按请求号核对编码或存储故障。日志不记录图片、邮箱和密钥。看板「书库分布」环图下的图片缓存操作查 `cache.admin`、`covers.warm` 和 `cache.preview_warm`。

以图搜漫查 `POST /api/image-search`：慢请求或 debug 的 `http.request` 带 `upload_ms`（读取请求体）、`decode_ms`（图片尺寸检查和解码）、`query_ms`（检索）与 `items`（命中卷数）。`auth_ms` 累计请求开始及返回前的鉴权耗时。400 检查图片完整性，413 检查 12 MiB、2400 万像素和单边 32768 像素限制，415 检查 Content-Type，429 稍后重试，403 检查跨站请求或权限变化。管理员开关搜图查 library.image_search 的 library_id、enabled、duration_ms 和 request_id，失败查创建或修改书库的 http.request。重试查 `POST /api/image-search/index` 的 `save_ms`，仅反映提交耗时。粘贴或选图先请求 `GET /api/image-search/status`，检查返回的 `libraries` 与 `indexed`。没有可搜卷时不发送图片。状态查询、取消和拒绝沿用 HTTP 汇总，500 或 503 按请求号排查。日志不记录截图、图片特征、书名或查询正文。

有可用特征时，比较 `image_scanned`（粗筛页数）和 `image_candidates`（精查页数）。`index_read_failures` 表示检索中发现读失败的卷数，这些卷会排队重建。首次升级忽略旧标记并关闭全部书库；设置迁移失败查 service.startup（catalog）。按同一 `job_id` 对照 `scan.start`、`index.image_search` 和 `scan.finish`。`kind=full` 全量核对，`scan` 增量更新；书目发布后还可能等待正文处理。任务状态 `waitingScan` 表示等待目录扫描，`waitingPages` 表示等待正文处理，`imageIndex` 表示正在处理。最终 `opened` 为解析归档数，`indexed` 为本轮处理的搜图卷数，`pages` 为这些卷的可搜页数。无独立目录任务且无需读页或登记失败时 `job_id` 可为 0。记录无法写入查 `index.image_task` 的 `stage=queue/start/finish`；开关已保存但全量任务登记失败时先按已发布书目处理，排除写库故障后可手动全量扫描。后台建库每分钟记 `index.image_progress`，每轮结束查 `index.image_search` 的结果和耗时：`cached` 为已复用卷数（含部分可搜卷），`queued`、`checked` 分别为本轮排队和已处理卷数，`pages` 包括修复时保留的成功页；`attempted_pages` 是实际请求预览的页数，含缓存命中与失败。看构建吞吐用后者除以该轮秒数。`failed`、`failed_pages` 是本轮失败卷数和已知失败页数，不是历史累计。按 `first_failed_book` 对照 `image.codec` 的格式、尺寸和错误分类。重启不重复解码部分卷的失败页，管理员可点「重试失败页」。

建库期间，`covers_generated` 统计本轮补齐的封面或书卡，`cover_errors` 为封面预热失败次数，首个错误查 `index.image_cover` 的 `book_id`，不影响正文处理。搜图查 `index.image_search`，整理合集按阶段查 `index.work_aliases`、`index.work_editions` 和 `index.work_progress`。`previews_saved`、`preview_bytes` 只计已提交的新增预览张数与 JPEG 字节数，不含命中和文件开销。实时总量看管理员图片缓存的 `previews`，含前台生成的图。若 `preview_errors` 非零，查该阶段首条 `cache.index_previews` 的 `book_id` 和错误类别；不计作指纹或索引缺页。取消、清理和文件变动会丢弃尚未提交的旧批次。

全局上限保存成功查 `cache.admin` 的 `action=limit`、`kind=previews`、空 `library_id`、`limit_mib`（0 不限）和 `duration_ms`。拒绝、取消和保存失败按 `PUT /api/admin/image-cache` 查 HTTP 记录。首次合并旧表查 `cache.migrate` 的 `stage=previews`。暂停新增只在状态切换时记录 `cache.preview_storage`：警告 `result=paused` 时看 `state`，`limit` 表示已达上限或余量不够新图，`lowSpace` 表示可用量不足 1 GiB 加待写图大小，`unavailable` 是无法获取可用量，`writeFull` 是实写时磁盘或配额已满。提高上限或清理后复核额度，其他压力约每 30 秒复查图片库挂载点，恢复看 `state=ready`。前台可继续读图和现场生成，后台继续计算指纹。

按库补齐内页看 `cache.admin` 的 `action=warm`、`kind=previews`、`library_id`，409 表示对应范围未启用搜图或已有任务。实际执行查 `cache.preview_warm` 的 `total`、`checked`、`failed`、`first_failed_book`、`previews_saved`、`preview_bytes`、`duration_ms` 和 `result`；取消看 debug。若 `checked` 小于 `total` 且 `low_space=true`，查管理员图片缓存的 `previewWarm.lowSpace` 和 `previewStorage.state`。额度、磁盘、配额或无法确认空间都可能让本轮提前停止。恢复后需再次点「补齐内页」。可用 `jq 'select(.msg=="cache.preview_warm" or .msg=="cache.index_previews")'`。补齐不会写入搜索特征。

整卷指纹读写或校验出错查 `index.image_prints`（每次启动只记首个故障）。它不影响局部查图。旧卷缺少可选缓存是正常情况，逐页比对回退到作品样本和内页预览，整卷成功后补写。

我的书单按 `/api/readlists`、`/api/readlists/summaries`、`/api/readlists/{id}`、`/api/readlists/{id}/members` 等静态模板定位。创建、追加成功为 200，设置、排序和删除成功为 204。400 检查成员是否可读或参数是否有效，401 检查凭证，修改时 404 表示书单不存在或非本人创建，409 需重新读取版本。读取不可见书单的摘要或成员只返回空结果。慢请求、取消和内部错误沿用 HTTP 汇总、耗时与请求号，不记录书单名、成员、CBL 内容或请求正文。

排查 OPDS 1.2 时，按模板查 `GET /opds/v1.2/catalog`、`GET /opds/v1.2/opensearch.xml` 和 `GET /opds/v1.2/search`。401 核对邮箱与设备密钥。逐页查 `GET /opds/v1.2/books/{id}/pages/{pageNumber}`：请求从 0 开始，日志 page 仍是从 1 开始的原页号。404 核对书库授权、页号和格式；422 检查图片能否转为 PNG。按 `page.summary` 的 variant=png（归档）或 original（PDF）核对延迟、缓存、失败与取消。下载 403 查 `GET /api/books/{id}/file` 的下载权限。不要记录凭据、原始地址、搜索词和书名。

KOReader 回到旧位置时，按时间核对 `PUT /koreader/syncs/progress` 与 `GET /koreader/syncs/progress/{hash}` 的状态和耗时。debug 的 `http.request` 带 `sync_replay=true` 表示识别出重复上报：返回当前进度，不刷新阅读时间。进程重启、记录淘汰或客户端变更位置后不保证命中。401 核对设备密钥，404/409 核对授权库中是否没有匹配文件或存在多个副本。不要打印文件标识、设备、位置、密钥或请求正文。

ZIP/CBZ 检出 RAR 签名时在线读取标 `archive_format=rar`，结合 `scan.file_error` 和请求结果区分兼容读取与损坏。示例：`jq -c 'select(.msg=="library.concurrency" or .preview_wait_ms>100 or .archive_format=="rar")'`。

查等待先看 `preview_wait_ms`（封面和预览请求排队，含缓存命中），再看 `queue_ms`（渲染名额或正在生成的同图），再看 `archive_ms`（ZIP 文件与目录获取，含等待目录、失败和取消）。其中 `archive_open_ms` 是尝试打开并核对文件的耗时，不能与外层耗时相加。`archive_hit` 表示命中目录索引，`archive_reused=true` 表示本次请求至少借用过一次同版本的活动文件。请求总耗时从服务端接收开始计算，无法据此判断客户端何时断开。

实际进入编解码时，`http.request` 同时带上最近一次 `image.codec` 的 `format`、`codec_ms`、`decode_us` 和 `encode_us`，包括慢取消。后两项是微秒，已包含在编解码总耗时内。解码可能含读取、解压和内存等待，合并转码整体计入解码。JPEG 在解码器内逐行完成的 Box 缩放计入 `decode_us`，返回中间图后由 reader 完成的缩放只计入 `codec_ms`。跨版本对比优先看总耗时。缓存成品直接命中不产生编解码字段。成品未命中但从索引整页缩图生成预览时，`cache=miss`、`preview_source=index`；条漫看 `strip=true`，另核对 `preview_read_ms` 和 `preview_write_ms`。工作图头校验失败看 `stage=index_header`。搜图或比对解码发现坏图时查 `cache.preview_read`，丢弃对应坏缓存后尝试从原书重取一次。按分钟查看 `stage.summary` 时，微秒字段为该组累计值。

`system.summary` 每约一分钟记录一次。按 `duration_ms` 和时间对齐慢请求，核对 `cpu_percent`（单核为 100%）、`rss_bytes`、`heap_bytes`、`goroutines`、进程存储层读写增量 `read_bytes` 和 `write_bytes`。Linux 的 `host_iowait_percent` 来自 /proc/stat，反映主机整体等待，不能单独归因给服务。主库读写连接池分别给出 `db_read_waits`、`db_read_wait_ms`、`db_write_waits` 和 `db_write_wait_ms` 的区间增量，只反映等待取连接。不可用或倒退的计数省略。多条接口一起变慢时结合 `auth_ms`、任务的 `query_ms` 或 `history_ms` 分辨共用阶段。

任务历史慢时，对照 `GET /api/tasks` 的 `history_ms` 和 `json_ms`，分别检查历史查询与编码写出。公开文档 `GET /api/openapi.json` 首次生成原文和 gzip，后续 `json_ms` 只含本次协商和写出。两者都返回 `Vary: Accept-Encoding`，可按 `encoding` 和 `bytes` 核对实际传输。若两种编码均被禁用，返回 406 并计入拒绝。写出中断沿用 HTTP 计量中的失败或取消分类。

单卷移出与恢复成功时查 `book.remove`、`book.restore` 和 `book_id`。失败按对应 HTTP 路由、状态码和请求号查，恢复返回 409 时核对原路径文件及 `scan.catalog`。封面页写入查 `PUT /api/books/{id}/cover` 的原页码 `page` 和 `exact`，409 表示版本变化或文件无法核实；提交的 `fileVersion` 与书目一致时看 `file_check_ms` 核对磁盘校验耗时。无需记录路径、漫画名、邮箱或密钥。

批量移出成功查 `book.remove_batch` 的 `books`（去重卷数）、`series_count`（提交的系列数）和耗时。预览与失败查 `POST /api/books/removal-preview` 和 `POST /api/books/remove` 的请求记录。404 表示目标已不在书架，409 表示确认范围已变。取消确认只产生预览，不逐卷记录。

排查设备调用时，用当前账号登录密钥页，刷新查看各密钥最近 20 次认证成功后的请求，包括被权限检查拒绝的请求。进入「调用记录」可按日期、密钥翻查本人 90 天内的调用，包括已撤销编号。SQLite 只保存账号和密钥的内部编号、完成时间、路由模板、响应状态和处理结果。此处按请求区分 HEAD 和 GET。请求日志不增加密钥、账号、查询或逐图事件。查授权保存失败可筛选 `PATCH /api/readers/{user}/libraries` 的状态码、耗时和请求号。

统计缺失时查 `activity.flush` 和 `activity.prune` 的失败、慢操作与 `stage.summary`。两类记录在同一事务中每 5 秒批量提交，累计 256 次密钥调用、读取记录或正常关机时也会提交。失败后先重试原批次。持续失败且待写队列满时查 `activity.overflow`，关机提交失败查 `activity.shutdown`。异常中断可能丢失尚未提交的尾批。排查峰值时对照同一时段的 `http.summary`，日志按服务启动时间分段，和看板的自然分钟边界可能不同。

看板刷新慢时查 `GET /api/admin/dashboard` 的 `http.request`，对照 `libraries_ms`、`tasks_ms`、`cache_status_ms`、`traffic_ms`、总查询 `query_ms`、`json_ms` 和 `duration_ms`。快速成功请求需开启 debug 才有逐次记录。资源曲线缺失时检查 `process_samples`、`cpu_available` 和 `rss_available`。CPU 至少需要两次连续采样。Linux 上 `memory_source=smaps` 表示从进程映射读取 RSS 分布。读不到分布时，`smaps_rollup` 只提供总量，`statm` 只提供近似总量，`unavailable` 表示未采样或不可用。核对索引时用 `index.tags`、`index.recommendations` 的发布时间区分旧快照和重建结果。书库目录只在管理员看板返回，不写入日志。

```sh
docker logs --since 1h Hamango 2>&1 |
  jq -Rr 'fromjson? | select(.msg=="http.summary") | [.time,.route,.count,.failed,.slow,.avg_ms,.max_ms,.bytes,.cache_hits,.cache_misses] | @tsv'
```

按图片格式查每分钟的处理次数、失败数、平均和最大耗时，以及累计解码、编码耗时。最后两列以微秒计。多个任务可同时执行，累计值不代表实际经过的时间。

```sh
docker logs --since 1h Hamango 2>&1 |
  jq -Rr 'fromjson? | select(.msg=="stage.summary" and .event=="image.codec") | [.time,.format,.count,.failed,.avg_ms,.max_ms,.decode_us,.encode_us] | @tsv'
```

读者管理按路由模板排查：`PUT /api/readers/{user}/disabled`、`DELETE /api/readers/{user}`、`PUT /api/readers/{user}/download`。成功为 204，400 参数无效，403 无管理权限，404 目标不存在或是管理员。删除任一步失败回滚；对照 500 请求号查错误分类。停用后旧会话或密钥认证失败为 401。沿用 `http.summary` 与 `http.request`，不记录邮箱、实际用户编号、布尔值或请求正文。

主页查 `GET /api/dashboard` 的 `query_ms` 及同路由耗时分位数。书架等待先区分书卡、封面与正文；用 `page.summary` 的 `thumbnail`、`save` 等分组对照请求量、字节与取消。浏览器跨页面的资源时间区间可能包含取消或缓存校验，不能直接当成实际并发传输量。

书架排序偏好查 `GET/PUT /api/me/shelf-preferences` 的 HTTP 汇总和请求号：读取成功为 200，保存成功为 204；未登录为 401，排序值不在现行稳定选项内为 400，落库故障按 500 请求号查 `obs.Fail`。该接口只记录统一 HTTP 结果和耗时，不记录账号、书库、系列、排序请求体或 Cookie。系列层级与卷册层级共享各自账号值，随机排序只存在于当前地址，因此无偏好写入事件可供单独查询。

定位后台预热封面或建库时的慢页、失败页。归档图片的编解码明细带卷号和原文件页码，仍按原规则限流。汇总不按卷或页分组。

```sh
docker logs --since 24h Hamango 2>&1 |
  jq -Rr 'fromjson? | select(.msg=="image.codec" and .book_id and (.result=="slow" or .result=="failed")) | [.time,.book_id,.page,.format,.width,.height,.input_bytes,.duration_ms,.decode_us,.encode_us,.error] | @tsv'
```

## 如何判断故障阶段

| 现象 | 先查什么 |
| --- | --- |
| 启动或扫描变慢 | `catalog.restore` 看恢复规模和时间。`scan.start`、`scan.progress`、`scan.retry` 和 `scan.finish` 按任务号查。查看 `opened`、`open_reasons`、`warnings` 及 `state`。按运行号查看 `scan.walk`、`scan.archive`、`scan.file_error`、`index.shelf`。文件相对路径的 SHA-256 前 16 个十六进制字符用于比对 `file_ref`，管理员可在任务历史看具体失败文件。 |
| 无漫画页的压缩包 | 用任务页的文件名对照 `scan.archive`、`scan.file_error` 的 `file_ref`。`压缩包仅含视频，没有漫画页` 表示条目名只识别出视频和附带资料。`ZIP 目录与文件头不一致，请检查归档` 表示需要核对归档目录。无法判断的仍报 `archive contains no readable pages`。三者均不能作为删除依据。对 `invalid_archive` 核对任务报告，若有同名 .aria2 普通文件，报告提示检查下载状态。标记可能残留，需结合文件大小变化确认。 |
| 目录扫描失败或范围不符 | 从 `POST /api/library/scan` 的 `job_id` 查 `scan.start`。目录任务有 `directory_batch=true`。管理员指定目录有 `explicit_directory=true`，按 `scan.finish` 的 `run_id` 查 `scan.walk` 的结果、耗时和遍历数量。指定目录失败保留原书目，实时监听批次失败会记录 `scan.reconcile` 并核对该库；定时扫描失败留到下轮核对。实际相对目录在管理员任务页查看。 |
| 标签筛选慢或未更新 | 先看 `index.tags` 的 `revision`、`initial`、`changed`、`books`、`tags` 和 `duration_ms`。卷册与系列的 `http.request` 中，`tag_match_ms` 包含版本检查、必要的刷新和求交，`tag_candidates` 为其他 SQL 条件生效前的候选数。两者都不记录标签内容。 |
| 密钥创建、撤销或文档获取失败 | `api_key.create`、`api_key.revoke` 记录成功操作、耗时及请求号。查 `/api/me/api-keys`、`/api/me/api-keys/{id}`、`/api/docs` 与 `/api/openapi.json` 的 HTTP 汇总或失败请求。文档可匿名读取，密钥管理需会话，单独传密钥会收到 401。禁止记录密钥、名称、散列、Cookie、请求体和实际请求地址。文档搜索在浏览器内完成 |
| 书卡数量或翻页位置异常 | 对照浏览器里的 page、pageSize、返回 items 数量和 total（历史用 hasNext）。网格容量按窗口变化；目录合集本地分页。查对应路由的 http.summary 和慢请求 query_ms，书架条件命中查 cache=validated。不要记录原始查询串。 |
| 原生卷册、正文和版本列表慢 | 按路由查 `/api/books`、`/api/books/{id}/pages`、`/api/books/{id}/editions` 和 `/api/me/history`。慢请求或调试记录中看 `query_ms` 与 `json_ms`。卷册查询含 `metadata`、`items`，正文与版本另有 `library_id`、`book_id`、`items`。区分分页计算与后续单页图像请求 |
| 收藏、稍后阅读或合集不符 | 查 `/api/me/marks/{kind}`、`/api/work-series`、`/api/manual-series` 以及成员路由的 `http.summary` 和 `http.request`。列表查 `query_ms`，合集另有 `items`，手动保存查 `save_ms` 和 409 版本冲突。个人标记成功写入返回 204。先核对当前账号可读范围和卷册是否在线。日志不记录搜索词、集合名及成员列表。 |
| 书库退出或重新加入自动合集 | 新建库和提交开关成功时，查 `library.auto_collections` 的 `request_id`、`library_id`、`enabled` 和 `duration_ms`。失败查管理路由的 `http.request`。对照 `index.recommendations.books`（全部在线书）与 `index.work_aliases.candidates`（参与匹配的书），核对同轮别名和版本的 `published`。无变化的设置或空库可以没有新一轮匹配。保留的旧指纹行数不能代表参与数量。 |
| 阅读预览未显示 | 缩略图窗口和滑块都走页面缩略图请求，前端沿用 `thumbnail` 诊断。分段取景与预热的请求日志标记 `strip=true`，仍归入 `thumbnail` 和 `warm` 汇总。条漫进度校准复用 `page-sizes` 的 `items`、`pages` 和 `sizes_ms`。对照 `http.summary` 的失败和取消次数，快速拖动、滚动或退出会取消旧图。手势和拖动轨迹不逐次记录。 |
| 书架翻页慢 | 对照 `GET /api/books`、`GET /api/series` 的 `http.summary` 及浏览器 `catalog` 慢样本。翻页会取消上一次未完成的请求，滚动和编辑页码不触发分页请求。 |
| 首次可见，重读预览失败 | `preview_pending=true` 表示本次仅交付临时图。按卷册和原页码查 `image.verify`，其中 `background` 区分后台校验和同步回退，`queue_us` 为等待时间，`duration_ms` 为校验耗时。校验失败时记录发起请求的 `request_id`、`book_id`、`page` 和错误类别。用 `select(.msg=="stage.summary" and .event=="image.verify")` 看分钟汇总。原有同步解码仍计入 `image.codec`。 |
| 广告标记未生效或缺少建议 | 按请求号查 `PUT /api/books/{id}/ad-pages` 的 `save_ms` 和 `items`（提交的广告页总数），400 检查页码和是否还剩正文，409 核对文件版本或并发修改。按 `book_id` 关联卷册，后台发布检查 `index.recommendations`、`index.work_aliases` 和 `index.work_editions`，`index.work_page` 失败位置使用原页号。`GET /api/books/{id}/ad-suggestions` 的 `query_ms` 和 `items` 对应查询耗时和候选页数。无已采样的连续匹配时返回零条。常规请求看 `http.summary`。 |
| 长卷打开或跳页慢 | 查 `GET /api/books/{id}/page-sizes` 的 `http.summary`，先区分 `slow_canceled`。慢请求或调试明细中，`items` 是本次请求页数，`pages` 是全卷页数，`sizes_ms` 包括打开归档、等待和读取尺寸，`archive_ms` 是其中打开 ZIP 的部分。已有尺寸缓存时 `sizes_reused` 是本次复用的页数，等于 `items` 时无需再读图片头。另看 `json_ms`。同一标签页重开已完整校准的条漫，命中前端快照时不发尺寸请求。不记录请求的页码列表，不计入图片 `page.summary`。 |
| 两卷画面比对慢或漏页 | 查 `GET /api/books/{id}/similarity` 的 `http.summary` 及慢请求或调试 `http.request`。核对 `compare_ms`、命中 `items`、`failed_pages`、`left_cached` 和 `right_cached`（内存或磁盘整卷指纹命中）。按 request_id 查 `image.codec`；取消查 canceled，409 为卷册变化，422 为页数超限，429 为运行名额已满。逐页明细只在授权响应中提供。 |
| 自动合集的版本合并异常 | 在同轮 `index.work_aliases` 后查 `index.work_editions`。`families` 为包含至少两本的候选作品组数，`reused_families` 和 `reused_matches` 分别统计整组复用的组数和其中的直接相似对数。其余数量只计算重新比较的组。`pairs` 是其中页数接近的候选对数。`filtered_families` 统计完成指纹筛选的大组，`pruned_pairs` 是其中排除的书对数。`filter_fallbacks` 记录因指纹碰撞或候选过多而恢复完整比较的组数。小组直接比较，不计为回退。发布成功时，`pairs` 减去 `pruned_pairs` 是进入有序对齐的书对数。`adjusted_tails` 是本轮识别出公共附页并前移结尾的书本数，包含复用的组。`verified` 是进入最终核对的对数，`matches` 统计直接相似的书籍对。`cached` 和 `generated` 统计本阶段复用与新取的五页采样块，包含复用开头的指纹。`published` 表示本轮是否发布。检查 `duration_ms`、`failed_pages` 和同阶段第一条 `index.work_page`。 |
| 采样失败后跟踪重试 | 建库期间，作品采样等待本卷完成后复用整卷指纹；新增采样图查 `index.work_aliases`、`index.work_editions` 的 `previews_saved`，写入失败查 `cache.index_previews`。长时间冷启动按分钟查看 index.work_progress 的 phase、checked_windows（本阶段尝试过的五页块数）、failed_pages 和 reused_pages（本阶段复用相邻块或磁盘整卷指纹的页数）。后台缩略图出错时 image.codec 可按 book_id 对照。采样解码失败后，后台对不超过 32 MiB 的 ZIP 成员做独立校验。确认解压短读、坏压缩流、ZIP 格式或 CRC 损坏、空条目、主图扫描开始后缺少结束标记的 JPEG（内嵌缩略图的结束标记不算，incomplete image）或确定性解码上限时按缺页保存其余指纹，文件变化后重采。查同时间的 index.work_page、阶段汇总和 index.work_retry。attempt 从 1 开始，delay 为下一次尝试的等待时间。普通页面失败仅重试两次，数据库故障退避上限五分钟。新一轮书目变更可以打断等待。普通标签增量更新不再触发图片匹配。 |
| 同作者续作没有归组或出现误合并 | 在 `index.work_aliases` 核对 `revision`、`candidates` 和 `published`。`title_anchors` 是主名候选总次数，`title_common` 是因署名过于分散而忽略的候选主名数。`title_groups` 统计产生关联的同署名组，其中 `title_short_groups` 和 `title_omnibus_groups` 分别统计用独立短书名和多词合订标记确认的组。`title_links` 是标题证据条数。各项早于图去重、权限和版本检查。`title_ms` 只计后台标题归组耗时。初次解析在 `index.recommendations`，新增正文采样查 `index.work_editions`。 |
| 署名误归、分篇或遮字漏归 | 对照 `index.work_aliases` 中 `title_variant_links`（按分支、角色、遮字、连续卷号、章节、带编号副题和合订出处补充的直接证据数，含在 `title_links` 内）、`title_ms` 与 `published`。普通开头比对未命中时，`compilation_openings` 和 `variant_openings` 分别统计最后一轮由简称合订本、异写标题加页面证据补充的关联数，计入 `links`。`notice_rejections` 也包含无有效标题的超长打包或作者全集与短篇共用开头的拒绝数。计数不等于合集数或已折叠版本数。 |
| 系列收藏 | 单项查 `/api/me/series-favorites/item`，混排及分类查 `/api/me/marks/{kind}`。`http.request` 记录 `query_ms`，列表带 `mark_kind`、`item_type`（all、book 或 series）和 `items`。失败用 obs.Fail，取消按请求上下文记录。前端列入 catalog 诊断。详情无权限或已不存在返回 404。查询字符串和系列名称不入日志。 |
| 多语言作品仍分散 | 在 `index.recommendations` 发布后查 `index.work_aliases`。`revision` 是本进程的匹配轮次，`cached` 和 `generated` 记录复用与新处理的本数，`candidates` 为候选书数。`memory_hit` 表示本轮从内存复用指纹，`bands_hit` 表示复用涉及无署名书的候选对。未命中时仍可复用 SQLite 的采样。`excerpt_cached`、`excerpt_generated` 分别记录复用和新增的合订本内页采样组数，每组最多五页。`excerpt_matches` 是通过内页复核的书籍对数，可能有多个版本指向同一作品。`pairs` 是最后一次匹配开头指纹的比较次数，`notice_rejections` 记录其中因共用附页且没有独立正文或足够相似的长标题而未通过的次数，`periodical_rejections` 记录因整期杂志和篇幅较短的异名作品共用开头而拒绝的次数。两项均可能因多个候选分段重复检查同一对。`links` 是标题、开头和内页证据按作品和书库对去重后的关联数，`published` 表示该轮最终结果已发布。若为 false，检查取消、失败或后续轮次。`failed_pages` 非零时按同轮首条 `index.work_page` 的 `book_id`、`page` 排查。重启复用已跳过超限页的指纹时不重复计错。不要记录原图、指纹、搜索词、标题或标签内容。 |
| 编辑后推荐或自动合集没有更新 | `index.recommendations` 给出修订号、首次构建、是否重建、变更数、书目和倒排键数量。`reused_tag_sets` 统计首次构建中直接复用标签快照的书籍数，含无标签的书。若启动时推荐或合集请求慢，对照 `service.start`、`index.tags`、`scan.finish` 和首次推荐构建的时间及请求 ID。标签预热进行中到达的首次请求会等待该轮读取。若页面停在部分匹配结果，检查两阶段的 published 和已有 /api/library/version 响应里的 workVersion。书目 version 可以保持不变。后台合并多次编辑，一次刷新可能对应多个请求。错误时查同名事件后续重试结果。 |
| 个别封面预热失败 | 对照 `covers.warm`、`stage.summary` 和限流后的 `image.codec`。按 `book_id` 检查卷册，`corrupt_deflate` 表示压缩流异常，`archive_checksum` 表示 ZIP 校验失败。遇到 `unexpected_eof` 先核对解压长度，再检查图像本身。单条明细不能代表失败总量。 |
| 新书已上架但还不能查重或同步 | `scan.deferred` 按书库记录本轮延后计算的卷数。启动或新增待补卷会唤醒补录，后台按分钟输出 `catalog.digest_progress`，结束时输出 `catalog.digests`。看本轮补录的 `total`、`checked`、`failed` 和已完整读取的 `bytes`。复用同版本硬链接的摘要不重复计字节。被替换或移除的卷会跳过。失败按 `catalog.digest_error` 的卷册和书库 ID 定位。 |
| 书架、详情慢 | `http.request` 看模板路由、`query_ms` 或 `detail_ms`、`json_ms`、`first_write_ms`、`duration_ms` 和 `encoding`。JSON 耗时包含写出，阶段可能重叠。 |
| 按路径查书未命中 | 在 debug 的 `GET /api/books` 请求中比对 `source_count`（含重复项）、`items`、`metadata`、`query_ms` 和状态码。无权或离线也会返回空页。409 表示本次查询与已发布的卷册路径不一致，重新查询。叠加标签时查看 `tag_candidates` 和 `tag_match_ms`。日志不写入路径、标签或查询串。 |
| 封面首次出现慢 | `covers.warm` 的 `queued` 是本批合并后的卷册数，`checked` 含检查时已离线的卷册，`ready` 是无需补图的数量。用 `manifest_us` 区分清单核对和整批耗时 `duration_ms`。检查 `result`、`failed`、`first_failed_book` 和 `invalidated`，清理导致旧批次失效时可能未跑完。书卡请求中 `card_cache=stored` 表示直接取图，缩放降级查 `image.card_fallback`。 |
| 图片返回成功但反复转码 | 按请求号查 `cache.cover_read`、`cache.cover_write`、`cache.preview_read`、`cache.preview_write`、`cache.reading_read` 和 `cache.reading_write`。前台缓存故障时仍可能返回生成的图。封面事件含 `book_id`，写入的 `kind` 为 0 封面、1 书卡、2 完整首页。后台补图失败看 `covers.warm` 汇总。 |
| 升级或重启后封面缺失 | `cache.migrate` 的 `stage=copy/retire` 区分复制与旧表退出，核对 `covers`、`bytes`、`batches`、`selected` 和 `uploaded`。中断重试只计本轮新增的图片。1.5.1 起不再复用缺失颜色配置的旧版衍生图，旧封面由 `covers.warm` 或首次请求补齐。出现 `cache.quarantine` 说明启动遇到损坏的图片库并已隔离，接着检查 `service.start` 和 `covers.warm`。 |
| 条漫未切换或封面未换页 | `stage.summary` 按 `event=reader.strip` 汇总识别耗时、失败与取消。慢请求或调试明细的 `items` 为去重后取样的正文页数（最多 10），`strip` 为判定结果。先查是否手选、上传或命中缓存。首次生成自动封面时若顺延成功，`cover_page` 为选中页的原文件页码；候选解码失败看 `image.codec`。条漫证据不足或前六张正文没有合适竖版时沿用原构图。 |
| 跨页候选识别、确认或合成失败 | 查 `cross_page_ms`、`cross_page_render_ms` 和对应 `http.summary`。识别事件只记录候选数量、原页总数和耗时；合成记录原页对和输出字节，不记录图片内容、书名或路径。文件版本变化查 409，未确认组查 404，取消沿用 HTTP canceled。`gap`、裁切和偏移只在管理员响应中显示，确认记录绑定 `file_version`。 |
| 清理后文件仍大 | `cache.admin` 记录成功的 `action`、`kind` 和 `library_id`，空库号代表全库。预热受理后另查 `covers.warm`。失败按请求号查 HTTP 错误。清理后查看 `cache.reclaim` 的回收页数 `pages` 与 `busy`，读者占用时 WAL 可能暂未截断。迁移后主库收缩看 `cache.compact` 的 `stage=measure/vacuum` 和 `free_bytes`，收缩失败不影响已提交的数据。 |
| WebP 封面、预览或索引缺页 | 后台补图的 `image.codec` 失败明细含 `book_id`。按 `format=webp` 查 `stage`、尺寸和输入长度。`invalid WebP animation` 表示动画头、帧边界或尺寸异常。`unexpected_eof`、`archive_checksum`、`invalid_archive` 需先核实归档条目的长度和 CRC。整帧超限先核对构建与尺寸：原生版缩小 3200 万至 6400 万像素的无损静图时，还需容器解码预算能容纳源像素数 × 6 字节、压缩输入和归档窗口；无容器限额时同类任务逐张处理。用 `stage.summary` 的 `failed` 统计次数，明细受限流影响。搜图重试后对照 `index.image_search` 和状态接口。 |
| 点击后要等很久 | 先看 `http.summary` 的请求数、慢请求与字节，再对照浏览器请求开始时间、Server-Timing、长任务和可见图解码完成时间。列表条件请求的 304 记为 `cache=validated`，不会再有独立的版本请求。系列位置走内存索引时可对照 `index.tags` 的发布时间。 |
| 衍生图颜色异常 | 用同一原页与 `variant`、`output_type` 对照，查看 `image.codec` 的 `format` 和 `stage`。省流遇到无法执行的颜色转换会走 `color_original`，HTTP 标记 `original_fallback=true`。兼容 PNG 转换看 `convert_png`。不记录 ICC 内容或名称；缺失或无效配置本身不视为读图失败。 |
| 自动画质与图片体积 | `large_only=true` 表示自动档只考虑大图。结合 `variant` 看实际分支，`original_fallback=true` 表示进入转码后仍返回原图。省流图与内页预览响应的 `output_type` 记录实际图片类型，缓存命中也有该字段。304 和原图直传不经过此步骤。`image.codec` 的 `format` 是输入格式。常规快速请求仅计入汇总，逐次排查时临时开启 debug。 |
| 渐进式 JPEG 预览缺页 | `format=jpeg` 不区分扫描方式，按 `book_id`、`page` 核对原图。原生逐行路径要求输入长度已知且不超过 32 MiB，扫描布局可用且内存预算充足。超过 1.28 亿像素不能回退整帧；逐行上限 1.92 亿像素。亮度与色度并行时，`image.codec` 的 `decode_us` 包含等待亮度校验的时间。它不生成临时图，也不单独触发 `image.verify`。 |
| 翻页或预览慢 | 先比较 `file_check_ms`、`queue_ms` 和 `codec_ms`，区分文件版本检查、排队和编解码。对照 `variant`、`archive_hit`、`cache` 和 `original_fallback`。用相同请求号找 `image.codec`、`image.pdf`、`image.card`、`page.fallback`、`cache.*`。查看格式、宽高、输入输出字节、`decode_us` 和 `encode_us`。原生合并转码的 `stage=transcode` 将整段工作计入 decode，无法拆分。解码可能含解压、读取和预算等待。 |
| 服务端很快但浏览器很慢 | 服务端 `bytes` 是 ResponseWriter 接受的正文大小，`first_write_ms` 是首次提交响应的时间。浏览器 `browser.load` 中 `server_ms` 来自 Server-Timing，`wait_ms` 从资源请求开始到响应开始，`transfer_ms` 为接收正文时间，`ready_ms` 为资源总时间或分页阅读中单张图片完成 decode 的时间。双页分别采样，PDF 包含等待渲染和下载的时间。预取完成后的等待和翻页动效不计入解码采样。不能用相减结果当作精确网络延迟或纯解码耗时。 |
| 返回 200 但图片不完整 | 同时检查 `result=aborted/failed/panic` 和 `operation`。响应头发出后无法修改状态码。已取消请求计入 `canceled`。内部错误用 `error`、`error_type` 和 `stack` 定位处理位置。普通 Go 错误栈从记录错误的位置开始，panic 包含发生处，外部进程仅能提供退出状态。 |

## 详细程度和容量

- 默认 `HAMANGO_LOG_LEVEL=info`。每分钟及正常退出时按有流量的路由输出 `http.summary`，按阶段和输入格式输出 `stage.summary`，包括归档分析、图片编解码、书卡和 PDF 渲染。正常快速请求仅进入汇总。记录任务边界、异常、4xx、已受理的扫描和耗时至少 500 ms 的请求或热点操作。汇总里的缓存数只统计明确标记的请求，合并、304 验证和绕过缓存单独看。
- 短期排障可设 `HAMANGO_LOG_LEVEL=debug` 并重启服务，复现后恢复 info。debug 增加成功请求、归档和编解码明细。每分钟同一事件、路由和结果最多保留 10 条受限明细，后续计入 `log.suppressed`。debug 放开常规成功事件限制，错误仍限流。高频事件可能合并不同原因的故障。队列最多 256 条，单条最多 8 KiB。队列满、超长或写失败会计入 `log.dropped`，输出恢复后检查该值。关闭最多等 2 秒。强制终止、持续写失败或容器被移除时可能丢失日志。
- 浏览器只向同源、需登录的 `POST /api/me/diagnostics` 发送异常和至少 1.5 秒的慢样本。每个页面实例按类别和成功或失败分别限为 15 秒一次。请求体上限 512 字节。无响应头、缓存复用、网络离线或计时不可用时可能缺少 ID、时间或整条样本。浏览器报告仅供诊断。日志不接收书名、路径、URL、搜索词、凭据、请求正文和任意异常文本。未知错误按类型和栈定位。明细可能含书库 ID、卷册 ID 和页码，限管理员查阅。
- Docker 使用 `json-file` 驱动时，可在 `docker run` 中加 `--log-opt max-size=20m --log-opt max-file=5`，将每个容器的日志限制在约 100 MiB。已有容器需重建才会采用新参数。用 `docker inspect --format "{{json .HostConfig.LogConfig}}" hamango` 查看实际配置。[Docker 轮转配置](https://docs.docker.com/engine/logging/drivers/json-file/)
- SQLite 保留管理员任务历史和业务数据，运行诊断不写入书库数据库。需要跨容器替换保存、跨主机搜索或告警时，可从容器日志采集到 Loki，单独设置存储保留和磁盘配额。标签只选服务、主机、环境等低基数字段，按 JSON 字段查询请求、卷册和任务 ID。[Loki 标签指南](https://grafana.com/docs/loki/latest/get-started/labels/bp-labels/)
