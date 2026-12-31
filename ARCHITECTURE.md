# 架构与模块归属

Go 服务通过 HTTP 提供书库 API 和构建后的 Vue 前端，SQLite 保存书目、账号和阅读状态。模块归属如下。

## 代码从哪里找

`version.go` 在编译时嵌入根目录的 `VERSION`，服务启动日志和 `GET /version` 直接使用该版本。各构建入口只单独注入提交号 `revision`，镜像版本标签与 `VERSION` 保持一致。

登录初始化时 `GET /api/session?catalog=1` 返回同一来源的 `appVersion`，独立于书目和合集索引版本。`web/src/SidebarBrand.vue` 在侧栏和顶栏之间移动同一入口。读者历史来自 `web/vite.config.ts` 构建时收集的 `CHANGELOG.md` 正式版章节，无需远端访问。历史和新版对比共用 AdminDialog 与 `ReleaseNotes.vue`，将标题和条目作为纯文本排版。只有管理员能检查更新，后台只提示，主动检查发现新版才弹窗。

`internal/httpapi/update.go` 仅接受管理员会话，经 `internal/update` 分页读取 GitHub Releases，按三段数字排序、去重，只返回比运行版新的正式版说明。每个服务实例共享一份检查缓存。POST 重新核对目标，仅发送版号给独立更新服务；`progress=1` 只读本地状态，浏览器在完成后还要核对实际运行版。

`scripts/update_guard.py` 在宿主机独立运行，通过控制目录的 Unix 套接字接收任务并原子写入状态，不经业务数据库保存进度。源码适配器构建正式标签并通过 systemd 切换目录；Compose 适配器核对官方镜像并保留旧镜像。共用流程负责实例校验、停服、SQLite 快照、切换与启动验收；失败时恢复旧程序和主库。应用无需 Docker 套接字。`cmd/hamango` 的 `update.Guarded` 在启动验收时只放行健康和版号探针。验证时用控制目录和主库旁相同的任务标识核对服务实例，验收后普通请求不再读取状态文件。

GitHub 主线由 `.github/workflows/docker.yml` 构建并验证两种架构。它在构建前和串行发布前调用只读的 `scripts/release.py`，检查主线提交、既有正式版和 `CHANGELOG.md` 中唯一的 `## X.Y.Z` 章节。正文按 `### 分组` 和 `- 变化` 组织，一条写一个用户可感知的变化，每条最多 100 字符，升级操作独立成组。只有新的主线版本发布已测镜像、附注标签和 GitHub Release；手工运行只验证构建。

单库浏览由 `web/src/SeriesBrowser.vue` 经 `/api/series?mixed=true` 调用 `catalog.FilteredSeriesPage`。catalog 在写入书架索引时按相对路径维护 `shelf.loose`。纯系列库在同一读事务中用 shelf_by_kind 判断是否有散本，复用普通系列分组并返回混排总数。纯散本库默认和书名排序复用卷册分页。混合库按目录和根文件分组，series_members 供目录详情、封面、导航与 reader 批量进度共用。页面根据 bookId 决定跳转。Shelf 与 SeriesBrowser 共用 ShelfFilters、ShelfMode、ShelfScan。Users、Libraries 和 CollectionEditor 共用 AdminDialog。Collections 统一展示自动合集、手动合集和目录合集。ReadLists 在同一阅读区管理每位读者自己的书单，以及浏览他人公开的书单。

catalog 在书架事务内用触发器更新 `shelf_totals`，首次创建时用 `shelf_by_kind` 回填。仅限定可读书库的卷册分页直接汇总各库本数，附加筛选仍共用列表条件计数。扫描和 Komga 导入用 `bookIndexWriter` 分批更新卷册，在提交前写入最后一批。

catalog 在独立的书库配置锁内检查名称和目录重叠，分配 8 位字母数字 ID，发生碰撞就重新生成。新库登记无需等候扫描锁。library_roots.id 是唯一的书库标识，使用 TEXT 主键和 WITHOUT ROWID。所有关联字段、合集成员、接口与浏览器路由共用这个值。is_primary 表示启动目录绑定的主库，access 按该标记计算默认权限，显式授权或拒绝优先。httpapi 的 readableSources 和 libraryScope 限定可读范围。Vue 用 library.ts 生成地址并校验可读书库。登录状态、可读书库和版本可由 `/api/session?catalog=1` 一次取得。旧库离线转换使用 `scripts/migrate_library_ids.py`。

本地阅读使用 Go、SQLite、从 SQLite 分析记录和扫描结果恢复的内存书目，以及 Vue 3、TypeScript 和 Vite 构建的前端。access 管理账号、角色、登录会话和账号级书架排序偏好，reader 按用户和书籍保存页码。管理员维护书库目录和读者授权。access 按会话取得书库范围，HTTP 在书目、历史、页面和下载入口检查范围。目录、授权和账号偏好保存在 SQLite。scan 发现文件，catalog 按扫描到的文件版本判断是否需要重新分析，Linux 还核对设备、inode 和状态变更时间，HTTP 读取最新快照。按业务能力组织 Go 包，先从一个包内的函数和文件开始。

扫描发布的书目版本由 catalog 维护，HTTP 将版本提供给已登录用户。Vue 在书架和搜索中检查版本并复用现有刷新流程。Libraries 在工具栏内添加新库，library.ts 按账号和书库在当前标签页记录首次任务号。Shelf 和 SeriesBrowser 共用 ShelfScanStatus，借用 App 的版本检查节奏按编号更新进度，任务页和看板共用 taskProgress。

Komga 的只读导出由 `scripts/export_komga.py` 处理。`cmd/import-komga` 调用 `catalog.ImportKomga`，通过在线卷册的库名、相对路径和字节数确认身份。catalog 在启动时按稳定 ID 恢复 source_metadata。资料优先级依次为手工设置、导入值、归档值。book_tags 存储可筛选的标签，tag_aliases 提供中英文双向查询。转译、筛选和计数均在 catalog，HTTP 限定可见库，ShelfFilters 和 BookTags 沿用书架 URL。

catalog.FileChanges 合并启动、添加书库、扫描发布和管理员请求预热的卷册 ID。cmd/hamango 的单个消费者调用 reader.Covers.WarmBatch，按最新书目核对手动选择与图片清单，释放查询连接后仅补缺图。BeginScan 在 renderBudget 中划定扫描周期，各批 WarmBatch 共用 16 本的单路预热额度。前台交互期间及其短冷却期内暂停派发，继续收取完成结果；工作者先归还同卷占用再上报。空闲后按当前后台并发额度补齐。有正文建库计划时，先由同一 reader.IndexWindow 生成封面、书卡和整页缩图，WarmBatch 复核结果。Reader.vue 在页面显示并停留后请求附近预览，HTTP 检查权限和文件版本。封面选页与内页预览共用缓存键。reader 统一分配渲染名额，按容器内存和预计的 JPEG、AVIF 解码开销限制并发。archive 在 nativeimages 构建中调用 libavif、libwebp、libjpeg-turbo、libpng 和 Little CMS 2。

服务入口将 SQLite WAL 只读池注入 catalog 和 reader，详情、首页、版本、阅读进度和偏好等短查询共用；WAL 模式下主库启用 `synchronous=NORMAL` 及连接级 `busy_timeout=5000`，Tags 另为书架、系列、筛选选项维护独立只读查询池 `queries`（2–4 连接），避免与写连接和标签索引构建串行争用。卷序复用 catalog 的只读标签索引，版本与详情事务匹配时按库和系列定位，否则读原事务内的 series_members。详情不触发全库建索引。

书架与系列列表由 httpapi 在鉴权和范围计算后验证 ETag。web/src/shelfPages.ts 按用户与查询缓存页面，等候本地写入后发一次条件请求。阅读器由 readingQuality.ts 选取画质，reader.ReadingPage 复用一次归档访问进行判断、转码或回退原图。scripts/benchmark_journey.cjs 在主库及图片库的副本上测浏览器整条路径。

主库保存书目、用户上传的图片、候选图和手动选择。reader.NewCoversWithReader 使用主库读池核对选择，并为可重建图片管理独立 SQLite 文件和连接。服务关闭时由 Covers.Close 释放图片连接。图片清单与实体在同一缓存事务中发布。跨库只通过卷册 ID 和版本核对，原图始终从归档读取。

ZIP/CBZ 的原图、尺寸、在线封面、预览和 Mihon 页列表共用 archive.OpenForReading。Linux 下按 archive.FileVersion 复用只读目录和已确认的原页显示尺寸。连续阅读长 ZIP 时，Reader 按正文页序分批请求原页尺寸，Webtoon 补齐尺寸时保持阅读位置。局部查询和条漫识别共用 SamplePageSizes。仅发布成功的批次，后续窗口和全卷请求只补缺页。 内页预览和预热通过 archive.WithReadingVersion 传入本次请求刚核对的路径与版本，有读者持有同版本文件时可直接借用。最后一个读者关闭文件，空闲索引按最近使用顺序淘汰。后台补封面走 archive.Open，不占阅读缓存。nativeimages 使用 zlib 流式解压 Deflate 条目，archive/zip 继续负责条目边界、长度与 CRC。

scan 分批读取文件属性并观测 `ReadDir` 与抽样 `stat` 耗时，事件批次只复核公共父目录和命中的子树。catalog 以各库的路径顺序对照上次书目，在同一事务中处理新增、变化和删除。无卷册身份历史的单库扫描任务通过 Walker.WalkBatches 交给 scan_analysis.go，首本及后续批次（单批上限 512 本）用 recordDiscoveries、publishDelta 提交并发布。启动恢复核对书架索引字段一致后立即释放 restoredIndex，无变化重启直接走 delta 零写入快路径。cmd 在启动扫描前订阅 FileChanges，空库可以随首批预热，已有书目先等启动核对。

catalog.analyzeArchive 统一扫描和手工分析，archive 与阅读共用 ZIP/RAR 条目筛选。快速扫描遇到位于超过 4 MiB 压缩数据之后的固实 RAR ComicInfo.xml，保留延迟读取入口。scanAnalysis 在身份匹配后仅对同一 ID、同一内容复用已知资料；刷新元数据、分析书库和深度扫描显式补读。

不超过 512 KiB 的 CBZ/ZIP 复用同一缓冲取得完整 SHA-256 和 KOReader 文档标识。大于 512 KiB 的支持格式走 archive.AnalyzeFastIdentity：ZIP/CBZ/EPUB 用目录和 KOReader 采样生成 zip1 标识；RAR/CBR（含误命名 RAR）用目录头和采样生成 rar1 标识；PDF 用 pdfinfo 计数加头尾与采样生成 pdf1 标识。轻量标识不提供整包校验；外部 pdfinfo 可能读完整文件，不计入 Go 归档读取量。

legacyMoves 仅对可能移动的旧 SHA 卷核对完整摘要，按体积与 offline_doc 筛选。升级前离线且缺体积的卷按原文件名或同库最晚登记时间筛选改名候选，缺时间时保守核对。由原身份匹配逻辑消除歧义，再换为轻量标识。

| 位置 | 负责的规则与数据 | 谁来调用 |
| --- | --- | --- |
| `internal/observability/` | 结构化日志、请求号、静态路由、响应计量、错误分类与栈、限流、分钟汇总、接口与密钥历史和进程采样 | cmd 启停日志和进程采样并包住 HTTP 服务。httpapi、scan、catalog、archive、reader 在已有处理入口报告结果和计时。该包不调用业务模块。cmd 注入 SQLite 连接，activity.go 管理自有的 api_traffic、api_traffic_latency 和 api_key_calls 表。latency.go 统一日志和看板的分位估计。TrackProcess 读取主库连接池 Stats 与进程计数，不查业务表 |
| `web/src/GettingStarted.vue`、`guideSteps.ts`、`internal/httpapi/account.go` | 侧栏和多步页面引导（至少两个可见目标） | App 读取登录快照的 guide，按 main.ts 路由 meta 和实际可见区域定位，跳过和关闭只标记本段。Reader 在引导时显示工具栏。个人会话通过 PUT /api/me/guide 标记或重置，access 管理主库 guide_steps，随账号一起删除。 |
| `web/src/AccountMenu.vue`、`UserAvatar.vue`、`internal/httpapi/avatar.go` | 侧栏底部账户菜单与个人头像 | AccountMenu 居中裁成 128 像素正方形。httpapi 校验会话、尺寸、格式并重新编码，access 管理 user_avatars，随账号删除。只有登录快照和读者管理查询加载头像，Users 和侧栏复用 UserAvatar；未上传时按账号 ID 为仓鼠标识分配固定颜色。 |
| `web/src/ConfirmButton.vue` | 两次点击确认并自动撤销待确认状态 | 退出登录、扫描全部及 RemoveBooks 复用。移出时等待预览完成才允许第二次点击，取消时中止核对。 |
| `web/src/LibraryCover.vue`、`shelfPages.ts` | 管理页展示本库系列和散本数量，按可见性与动态效果偏好轮换封面 | Libraries 传入单库，复用 SeriesBrowser 的随机种子、系列混排和既有封面路由。一次请求取轮播项及整库统计，两处共用 seriesCounts。 |
| `web/src/ConcurrencyPanel.vue`、`internal/reader/concurrency.go` | 服务器并发设置、容器限额、动态调整 | web/src/panelSnapshot.ts 在并发和缓存面板可见时更新快照，表单保留草稿。Libraries.vue 在工具栏下方展开面板，管理员经 httpapi/image_cache.go 读写主库 concurrency_limits。reader 复用 renderBudget 调度缩略图、正文转码和 HTTP 预览。cmd 注入 Covers.ScanLimit 与 BackgroundLimit，scan.Walker 在文件属性批次边界读取，scan.MaxWorkers 为硬上限。catalog 的建库、内页补齐和作品匹配与 reader 的封面预热在派发任务时读取后台额度。 |
| `web/src/ThemeSwitch.vue`、`SidebarResize.vue`、`App.vue` | 日月按钮与系统外观、主导航宽度 | Vite 在两个 HTML 入口首绘前设置系统外观并监听切换，手动偏好优先；style.css 定义两套配色。main.ts 仅在缺少原生弹出菜单时加载 popover-polyfill，App 调用按钮与分隔条。正文背景沿用阅读偏好。 |
| `web/src/SortNote.vue`、`ResumeCard.vue`、`nearbyCover.ts` | 补充排序值，分开详情和续读，按视口启动封面和详情缩略图 | Shelf 和 SeriesBrowser 用 catalog 的 shelfSortValue 返回值。Dashboard 在主页与历史共用 ResumeCard，RecentCards 先查完整的最近批次。BookPreviews 通过 PageThumbnail 观察内外滚动区。 |
| `web/src/ServerDashboard.vue`、`serverDashboard.ts`、`internal/httpapi/server_dashboard.go` | 管理员服务器看板。LibraryDistribution、ServerResources、ServerTraffic 和 ServerTasks 展示同一份快照 | Vue 在可见时轮询。httpapi 鉴权后读取 catalog.LibraryStats、scan.Jobs.RecentSummaries、reader.Covers.CacheStatus 和 observability 的进程与路由统计。仅管理员快照附书库路径。管理员概览只汇总 LibraryStats 和 access.UserCount，不访问磁盘目录或查询流量。ServerTraffic 选择统计范围，activityTime.ts 将本地日期转成 Unix 毫秒区间，observability.ReadTraffic 从自然分钟汇总计算各列。提前拒绝请求通过 observability.TraceRejectedRoute 查注册模板。 |
| `internal/catalog/index_memory.go`、`internal/reader/reading_image.go`、`internal/observability/process_linux.go` | 索引与缓存的估算用量，进程常驻内存的实测构成 | catalog 在书目、标签与推荐索引发布时维护用量，Library.IndexMemory 读取已发布数值。reader.Covers.MemoryCache 复用图片缓冲区容量与 archive.IdleIndexBytes。observability 每 10 秒采集进程映射，独立于看板请求。 |
| `web/src/diagnostics.ts`、`internal/httpapi/diagnostics.go` | 同源资源加载和分页阅读中每张图片解码的异常、慢样本 | main 和 ComicPage 采样，已登录接口校验类别、时间和请求号，再写入诊断日志。 |
| `scripts/export_komga.py`、`cmd/import-komga/` | 从 Komga 只读导出 JSON Lines，提供离线预览、导入和词典安装参数 | 管理员在数据库所在主机导出，在本地调用 catalog 导入 |
| `scripts/samples.py` | 用固定标题和页数绘制 PNG，打包为本地 CBZ | 开发者在启动前运行 |
| `internal/catalog/` | 书库、系列、稳定的书籍 ID、按书库和卷册内容标识唯一匹配移动文件，持久化卷册最后路径与摘要、手工标签、有序阅读列表、按书库区分系列的合集。缓存文档标识并按书库权限匹配设备文件。维护书目写入、标签补全、筛选、排序、分页、计数及相应的存储查询 | 基准命令和 HTTP 查询书目，扫描模块调用其写入入口 |
| `web/src/LibrarySettingsPanel.vue`、`Libraries.vue` | 书库工具栏下的设置面板。Libraries 管理展开、切换和返回焦点，LibrarySettingsPanel 共用表单、收起、Esc、保存和原位反馈 | LibrarySchedule、ConcurrencyPanel 和 PreviewStoragePanel 各自维护设置和草稿。切换时保留草稿，不打开模态框。 |
| `web/src/LibrarySchedule.vue`、`internal/scan/schedule.go`、`internal/catalog/libraries.go` | 书库工具栏的全局定时扫描。scan.Plan 校验、计算服务器本地到期时间并按库跟踪本轮提交进度。月度选固定日期或第几个星期几。catalog 维护主库 scan_schedule 单例 | 管理员 GET/PUT /api/admin/scan-schedule；首次建表默认周日 03:00，清除旧书库计划。cmd/hamango 的调度循环复用同一读取入口。 |
| `cmd/hamango/watch.go`、`internal/scan/watch.go`、`change_batch.go`、`changes.go`、`notify_fs_*.go`、`internal/catalog/scan_changes.go` | 按库共享实时和定时监听，合并变动的文件和子树。定时无变化跳过，忙时保留。首次、通知丢失、无法可靠监听或累计超过 4096 个不同路径时核对该库版本 | cmd 只管订阅生命周期和任务提交。scan.Walker 校验边界并读文件属性，catalog 在书目扫描锁内扩展同库硬链接，沿用身份匹配、离线处理、版本和发布逻辑。 |
| `internal/catalog/scan_changes.go`、`scan_delta.go`、`book_refs.go` | 目录与事件都由 `Library.refresh` 核对。按库维护目录顺序对应的卷册位置，设备与 inode 用来补查同卷硬链接，文档标识与硬链接共用单 ID / 多 ID 存储。`scanCommit.previous` 限定可匹配或移除的在线身份。首次、恢复、导入和深度分析仍可完整发布 | `scanMu` 串行写入；事务成功才更新内存位置、文档、系列和库统计。先登记本轮正文计划，再唤醒封面与推荐消费者。列表和搜索读取已发布的书目。 |
| `internal/scan/` | 目录变化、后台扫描调度、任务合并、重试和 SQLite 任务记录。可靠事件由实时或计划中的一个入口消费，未解决范围留作补偿。Jobs.History 在同一读事务中按任务编号或页码查询并取全局总数，与看板的 RecentSummaries 共用倒序读取。Jobs.Status 只读最新或指定任务，三者共用运行进度。开启搜图调用 QueueFull，繁忙时按库排队。发布书目后 Jobs 交出目录扫描槽，通过 QueuePages 传递 PageTask，未能交接时 DiscardPages 释放已发布卷册的等待者。catalog 单写者调用 BeginPages / FinishPages，沿用原编号和统计，任务边界落盘，等待阶段和逐页进度驻内存 | 扫描入口或后台任务调用，文件变化通过 catalog 登记 |
| `internal/archive/` | 文件版本、阅读目录与尺寸缓存，分析 ZIP、CBZ、RAR、CBR、PDF 和含图像或正文章节的 EPUB，确定页序和页面方向、计算 KOReader 文档标识、读取原图或渲染 PDF 页面 | scan、catalog、HTTP 和阅读流程共用文件版本规则，扫描分析与阅读共用归档读取行为。zip_diagnostics.go 对无页 ZIP 有界核对本地文件头和视频条目；ZIP 目录格式错误时检查 RAR 签名，确认后分析、预热和阅读复用同一 RAR 入口 |
| `internal/httpapi/koreader.go` | KOReader 同步协议、重复上报保护 | keyUser 和 catalog.DocumentBook 鉴权定位后调用 reader.Progress。按账号、设备密钥 ID、卷册在进程内保留至多 1024 个上报或拉取位置。同一设备重发旧位置时返回当前记录，不更新阅读时间。 |
| `internal/reader/` | 页面与封面交付、缩略图缓存失效、按用户和书籍保存进度、按用户保存阅读设置 | 阅读接口调用，书籍身份取自 catalog，页面取自 archive |
| `internal/archive/io_observer.go`、`internal/reader/adaptive_io.go` | 测量后台打开、原始读、`ReadDir`、目录属性及前台慢响应，按持续慢读或前台受阻降低并发，平稳后逐步恢复至配置上限。无需物理盘识别，无额外文件操作 | cmd 将 Covers.ObserveIO 注入 scan.Walker；catalog 扫描和摘要、reader 后台图片通过 archive.IOObserver 采样读取。httpapi 交互路由通过 Covers.BeginForeground 报告在途前台活动与慢响应，持续慢响应触发后台并发减半。reader 在 renderBudget 锁下调整目录和后台派发额度，不持久化实时值。自动模式下，scanPacer 按书目扫描期间的原始小读等待占比，在下一本归档申请共享读取额度前可取消地让读；不占令牌、不持预算锁，不延迟图片流填充。BeginScan 的结束回调把等待统计交给 scan.catalog。 |
| `internal/reader/background_read.go` | 归档后台读取共用 renderQueue，复用 background 上限，不按挂载路径分组；跟踪在途扫描、前台交互与预热冷却窗口 | cmd 将 Covers.AcquireBackgroundRead 与 BeginScan 注入 catalog。图片任务在开卷、打开成员和读流时申请，读完即还。HTTP 浏览、搜索、详情、封面、原页和尺寸请求使目录扫描与后续后台读取收至一路并暂停封面预热派发，不抢占在途读取。 |
| `internal/archive/rar.go`、`internal/reader/index_solid.go`、`internal/catalog/image_features.go` | 固实 RAR 的顺读、字典预算及索引页序 | IndexWindow 独占 SolidReader，页间可回收字典。catalog 按物理顺序处理正文和补图，按阅读顺序写指纹和索引，部分修复沿用成功记录。 |
| `internal/archive/jpeg_orientation.go`、`jpeg_profile.go`、`color_profile.go`、`color_native.go` | 解析 JPEG 方向和分段、PNG 头、静态 WebP 的 ICC、常见 SDR 颜色参数；配置上限 256 KiB | reader 的 decodeImage、cardImage、convertPNG 复用 ColorProfile。输出颜色空间匹配时写回 ICC；原生构建用 Little CMS 2 在逐行解码 CMYK 时或缩放后合成透明度前转换，灰度 PNG 可保留灰度 ICC。PNG 头同时判断是否允许省流。 |
| `internal/archive/avif_boxes.go`、`avif_native.go`、`images_portable.go` | AVIF 尺寸、像素和主图颜色属性 | DecodeOptions.DecodeAVIF 由 reader 在缩图和转 PNG 时调用。原生构建复用 libavif 主图元数据；普通构建从有界头部读取常用短编号关联。AVIF 属性定位与空 pixi 兼容共用分层解析。 |
| `internal/reader/image_cache.go`、`cache_migrate.go` | 图片库生命周期、旧图迁移、统计、清理和回收 | cmd 创建 Covers。管理操作按主库 volume_identity 限定卷册。书库和离线卷册删除沿用原清理入口 |
| `internal/reader/cover_store.go`、`cover_warm.go`、`webtoon.go` | 核对 cover_state，按需读取 cover_images 中的封面、书卡或完整首页。缺图时，手选页、适合的自动竖封及条漫顺延候选可用同原页的普通预览 | cmd 注入 CoverSource，同一快照给出正文映射和文件标识，命中预览后再核对磁盘版本。条漫识别可借用 IndexWindow 已打开的归档。前台与预热共用渲染预算和发布逻辑，发布前核对版本、选页及清理代次 |
| `internal/reader/webtoon.go`、`internal/archive/orientations.go` | 按开头六张和前 18 张正文末尾四张的显示尺寸识别条漫。仅在前六张正文内顺延找竖版封面 | 阅读详情 `reader=1` 和生成封面共用判定。catalog 的 BodyPages 与 CoverSource 提供正文页序，CoverVersion 计入广告标记。封面缓存和预热使用所选页码，生成时解析原页码。archive 只取缺失样本头，不把局部尺寸当作全卷缓存。 |
| `internal/reader/strip_thumbnail.go` | 从按显示方向缩小的长图选取 2～4 个画面，按原序合成一张 JPEG | `thumbnail=strip` 使用独立变体，复用 page_cache、渲染预算、校验和容量管理；整页分析与封面保留完整预览。 |
| `internal/reader/page_cache.go`、`page_cache_schema.go`、`index_previews.go`、`index_source.go`、`preview_check.go`、`reading_image.go` | images.sqlite 的 page_previews 统一存内页缩略图，升级时原位保留旧索引表，合并旧前台图。整张长图、缩小图和取景图用不同键。仅省流图滚动淘汰 | httpapi 鉴权后通过 WithPreviewBook 传入卷册和文件版本。catalog 搜图、整理合集抽样和按库补齐共用 IndexWindow.RetainPreviews 和批量提交，命中指纹不为补图重读。渐进 JPEG 校验通过后才写入。 |
| `internal/reader/preview_capacity.go`、`index_space_linux.go`、`web/src/PreviewStoragePanel.vue` | 主库 preview_capacity 保存全局 MiB 上限（0 不限）。图片库 page_cache_stats 统计有效字节。savePreviews 统一检查额度和实际挂载点的可用空间，写满或空间不明时暂停并复查 | 管理书库在工具栏下展开面板，通过管理员 GET/PUT /api/admin/image-cache 读取统计和调用 Covers.SetPreviewLimit。清理或淘汰旧文件版本后重查额度。看板与面板共用 previewStorage 和暂停原因。 |
| `web/src/ImageCachePanel.vue`、`SizeRing.vue`、`internal/httpapi/image_cache.go` | 服务器看板中的图片统计、按库清理与预热 | LibraryDistribution 在书库环图下方用快照 fileBytes 单独显示图片缓存磁盘占用，不计入原文件合计。LibraryDistribution 原位展开图片缓存面板，共用 SizeRing；操作后通知 ServerDashboard 刷新统计。管理员接口调用 Covers.CacheStats、ClearCache 和 catalog.QueueCoverWarm、QueuePreviewWarm。封面预热与扫描共用队列；补齐内页只取缺失页，进度通过 PreviewWarmStatus 返回。 |
| `web/src/ComicPage.vue` | 漫画与 PDF 分页解码、整组换帧、滑动动画和漫画单页预取 | Reader 提供版本化 URL、页组与方向，整组显示后记录进度。连续阅读和 EPUB 使用各自的视图 |
| `internal/crosspage/`、`internal/catalog/cross_pages.go`、`internal/httpapi/cross_pages.go` | 跨页候选识别、接缝缺失宽度/裁切/垂直偏移参数、按文件版本保存管理员确认组和合成图 | 管理员在 Reader 原位识别并确认；Reader 只读取当前版本确认组，原页码和进度保持不变 |
| `web/src/renderedImage.ts`、`RenderedImage.vue` | 可取消的渲染图请求及临时图片地址 | ComicPage 与 RenderedImage 共用请求，各自负责释放地址。Webtoon 的 PDF 和 CoverPicker 使用 RenderedImage |
| `web/src/main.ts`、`shelfScroll.ts` | 管理返回书架和详情的位置、键盘焦点及加载时的临时高度 | 路由在新开页面时对齐布局视口和缩放后的可视区域，返回时按历史条目恢复位置，页面成功或失败后释放占位。Dashboard、Search 与 BookPreviews 按历史记录保存局部滚动位置。 |
| `web/src/readingQuality.ts` | 设备画质偏好、同源传输测速和预取策略 | Reader 按页选择原图或省流图，单页、双页和连续滚动共用同一 URL 规则 |
| `web/src/stripWindow.ts`、`PageSlider.vue` | 卷轴累计高度、超长卷局部布局、拖动预览和细调 | Webtoon 共用阅读线与定位，Reader 负责可见正文尺寸的前台请求和空闲校准。stripWindow 在当前标签页按会话保留最近一次完整校准的宽高，按文件版本与正文页序复用。 详情、选页和进度预览共用 bookDetail 生成的缩略图地址。 |
| `web/src/readerZoom.ts`、`Webtoon.vue`、`ComicPage.vue` | 普通滚轮滚动、Ctrl + 滚轮与双指缩放锚点、条漫比例记忆、连续与分页布局 | Reader 按账号和卷册处理手动方向覆盖。readerZoom 控制画面比例；Webtoon 在缩放后更新阅读线，按可见区域挂载；ComicPage 保留整组换帧。 |
| `internal/archive/jpeg_encode.go` | 缩放后的封面、预览和阅读图 JPEG 编码，原生构建复用 libjpeg-turbo | reader 选择输出尺寸、方向和画质，archive 校验像素布局并编码 |
| `internal/archive/thumbnail_native.c`、`internal/archive/png/`、`deflate_native.go`、`internal/archive/deflate/` | PNG 逐行还原与缩放，ZIP 条目流式解压 | Linux 原生构建由 scripts/native-go.sh 私有链接 libpng 与 zlib-ng。libpng 对 8 位灰度行选择专用 Sub、Average 和 Paeth。x86-64 的 AVX2 及以上分派在裸 Deflate 的 8 位字面量密集段批量查表，部分动态码表还可按前缀预测 7–9 位码长，预先把对应字面量和实际码长压进 512 项短表，其他符号标为无效。每次输出前核对类型和长度，未命中、回引、块尾和非裸流仍走原解压器。archive/zip 核对长度和 CRC，reader 掌管预算、取消和缓存。 |
| `internal/archive/webp.go`、`webp_native.go`、`images_portable.go` | WebP 静图和动画首帧 | reader 生成封面、预览和兼容 PNG 时调用 DecodeWebP。archive 校验帧边界和画布，按构建选择 libwebp 或 Go 解码。原生版缩小超大 VP8L 静图时，调用 reader.renderBudget 提供的 LargeWebP 核对已获内存额度，无容器限额时串行解码；预览与索引只接收缩小图。原图流不经过此入口。 |
| `internal/archive/thumbnail_native.go`、`thumbnail_native.c`、`jpeg_blocks.h` | 原生缩图入口、JPEG 系数存储、逐行缩放与编码 | `DecodeThumbnail` 和 `TranscodeJPEG` 共用 `mgJPEG`。libjpeg 校验图像头后向 reader 申请预算。逐行路径不适用时按整帧上限和预算决定能否回退，已确认截断则直接失败。双向 Box 滤波在 IDCT 后各轴最多再缩小六倍，逐轴舍入并保留边界像素；更大倍率交回 reader。 |
| `internal/archive/jpeg_scans.h` | 渐进 JPEG 扫描索引和子解码器头部 | 预读与正式解码共用 `index_scans` 和 `scan_header`。保留前两个 32 KiB 输入块，重放跨块的扫描头及 Huffman 表；逐分量核对频带和精度，首个扫描头超出窗口时回退。正式路径须见 EOI。 |
| `internal/archive/jpeg_rows.h` | 渐进 JPEG 行缓冲、扫描分工和验收 | `prepare_rows` 只缓冲已知长度且不超过 32 MiB 的输入，先申请内存。所有子头读完后，`start_row_scans` 为每个扫描选择逐行成像、按位置校验或 libjpeg；参与成像的扫描共用一行 iMCU。交错 DC 细化按含边缘补块的长度校验。仅各分量只需 DC、首轮 DC 完整且后续全为全精度 AC 时，内页预览可移交验证副本。同步封面须在 `finish_rows` 收齐，异常由 `mgJPEG` 取消并等待，再释放内存。 |
| `internal/archive/jpeg_entropy.h`、`jpeg_sequential.h` | 顺序图和渐进图共用的 Huffman 读码、AC 初传 | 4:4:4 或灰度顺序图在 1/8 缩放时用滑动窗口校验 DC 和 AC，只用 DC 成像，遇重启标记重置预测值。渐进图在 1×1 IDCT 且无局部细化时交错读取互不相交的初传频带；不超过五个位置的窄带按偏移查表，只需校验的宽带可在同一窗口连续查表三次。遇块尾或不完整前缀即停。 |
| `internal/archive/jpeg_refine.h` | 渐进 JPEG 细化与有符号系数还原 | 1×1 IDCT 按非零位置消费修正位，九位输入与四个空位标志合并短码。末两次细化均有表时先查表再落位，后一次只读查表前已完成的块。块末插入不能越界，跳过十六个零不增加非零位置。较大 IDCT 保留有符号系数；1/8 缩放时整带初传和唯一整带细化可合读，分别核对游程和末尾。 |
| `internal/archive/jpeg_workers_native.go` | 预读和亮度校验的 Go 回调与线程生命周期 | 两阶段先后使用同一额外名额。预读线程只读已发布前缀，`mgReadPipeline` 返回前停止并等待；成像时 `mgStartLuma` 和 `mgJoinLuma` 配对。大幅 4:4:4 和色度降采样图可在处理色度期间校验亮度，至少 1 MiB 的灰度图也可在 1/8 同步缩放时并行校验 AC。名额由 reader 决定。 |
| `internal/archive/jpeg_preview.h` | 渐进 JPEG 的 4:4:4 单行和 4:2:0 双行成像 | `jpeg_rows.h` 验证扫描布局并分配行缓冲后启用，适用于 Linux x86-64 的部分 libjpeg-turbo 版本，仅处理 1/8 缩放的 RGBA 预览。首轮三分量按原序交错，按 MCU 合读 DC，按需补最低位，逐扫校验。4:4:4 同步预览的全部 AC 可按分量分窗校验时，每个 MCU 还原一个像素，与顺序图共用颜色转换。4:2:0 另检查 AVX2 和本线程的 2×2 饱和方式；七扫每分量两段独立 AC，十扫亮度两段初传及两次整带细化、两色度各初传及细化。每个 MCU 还原四个像素，第一行亮度块存 DC 和奇行像素。十扫已获第二名额时，4:2:0 借用闲置第二行，4:4:4 在下述大图门槛下借用第一行，存放两个 AC 占位窗口；成像线程可协助准备下一窗亮度初传，亮度线程独占当前窗做细化。正常、取消和出错均先收齐线程再释放行缓冲。 |
| `internal/archive/jpeg_pipeline.h` | 读入时提前校验渐进 JPEG 亮度 | `jpeg_rows.h` 完成预算申请后，首个扫描头后剩余条目至少 4 MiB 的同步 1/8 预览可用。仅在上述 Linux x86-64 编译范围内处理三分量交错 DC：4:2:0 须满足双行成像条件；4:4:4 的三个分量都只需 1×1 IDCT。前台已持两个名额且没有正文或预览排队时，Go 每读完 512 KiB 发布一次只读前缀。共用增量扫描索引和子头解析，最后一个扫描头齐备后，用独立解码器和私有去填充窗口每 512 个块同时记录所有亮度 AC 扫描的进度。读完、失败、取消、让位均先停机收齐。正式路径续查至 EOI，只有亮度扫描组、表和断点匹配才续验。仍核对每次扫描的结尾、条目长度和 ZIP 校验和。 |
| `internal/reader/render_budget.go` | 读图、预览和后台任务共用 CPU 与内存预算 | Covers 合并同页生成，容量充足时为正文留出名额。后台单线程解码每页占一个 CPU 名额，共同受 background 限制（默认可用线程四分之一，向上取整）。有前台请求在等待或处理时暂缓新后台解码，前台缩图自动调度。`previewHooks` 区分读入期间只观察排队的 `HasReadWorker` 与可归还名额的 `RowThreads`。原生 PNG、同步 JPEG 或不透明有损 WebP 由 DecodeOptions.RowThreads 向 reader 确认用量并归还多余名额。1/8 渐进 JPEG 若确定回退也只用单线程且无待移交校验，可在读取剩余压缩数据前归还。无需移交校验且 IDCT 后各轴最多再缩小两倍的渐进封面，在读入扫描期间每 2 MiB 检查排队情况；并行校验亮度时改为每 512 KiB 只读检查当前名额和排队状态，有等候者先停机收齐再协商。更大倍率仍在启动亮度协作前检查。归还后不再占用第二个名额。AVIF 按像素和前台预算选择线程。CPU 和解码内存共用排队规则，正文优先，连续三次后轮到等待最久的预览。 |
| `internal/reader/png_page.go`、`reading_image.go` | 兼容 PNG 转换、省流图和原图决定缓存 | HTTP 鉴权后调用 Covers。archive.LookupPage 延迟打开图片流。reader 统筹预算与输出体积，archive 负责图像头、原生转码和固实 RAR 顺读。 |
| `web/src/cancelImage.ts` | 移除未加载的图片时取消请求 | PageThumbnail 和 Webtoon 共用。分页阅读由 ComicPage 管理预取和取消 |
| `internal/httpapi/page_stamp.go` | 同一归档并发请求共用在途文件检查 | 注册路由时注入页面与封面选页处理器。每个请求可单独取消，检查结束即移除，文件版本规则仍在 archive。 |
| `internal/httpapi/transfer.go` | 协商 JS、CSS 和 JSON 的传输编码 | Vite 在 writeBundle 中预压缩最终资源。Go 按需压缩书架、详情、首页、页面尺寸表、看板和任务历史。openapi.go 只生成一次公开文档原文和 gzip 字节，与动态响应共用 negotiateJSON。 |
| `web/src/bookDetail.ts`、`BookPreviews.vue` | 详情和阅读器共用卷册格式和带版本的页面地址。BookPreviews 从第 1 页开始，条漫最多两行，普通卷最多三行，只渲染可见行和相邻行 | Detail 通过路由状态把选中页交给 Reader，Reader 初始化后消费一次，后续照常续读。 |
| `internal/catalog/tag_index.go`、`tag_options.go` | 从在线书架和标签关联构建有序倒排索引，按可见书库、系列统计候选及执行包含、任选和排除。SQLite 同事务登记每卷最新变化 | Tags.RunIndexes 与推荐共用书目通知。Shelf、FilteredSeriesPage、PopularTags、ShelfTags 在同一读事务校验版本。OpenWithReader 复用 WAL 只读连接查询书库范围。 |
| `internal/catalog/series_favorites.go`、`internal/httpapi/series_favorites.go` | SeriesTarget 引用目录或任一合集。按账号保存引用，从目录索引、手动成员或可见自动合集恢复封面、名称与计数。按过滤和权限去重后交给 PersonalShelf 合并分页 | SeriesFavorite 走单项接口，PersonalShelf 通过 marks 获取列表。withAccounts 处理个人操作。 |
| `internal/catalog/marks.go`、`internal/httpapi/marks.go` | 按账号保存收藏和稍后阅读。PersonalShelf.Page 按时间合并可见系列与在线卷册，复用 queryShelfPage 加载当前页的卷册和进度。批量添加在一个事务里完成 | PersonalShelf、Detail 和 SelectionActions 共用 bookMarks。普通账号由 withAccounts 处理自己的标记，详情 overview 直接带回两个状态。 |
| `internal/catalog/similarity.go`、`internal/httpapi/similarity.go` | 两卷逐页画面比对。Library 按文件及正文版本保留八卷指纹，依次查内存、整卷磁盘指纹和 cachedPagePrints 的作品窗口；缺页走 fingerprint。复用 pageDistance 和 editionDistance。alignPages 恢复一对一有序页码；不修改自动合集 | HTTP 检查两卷权限与版本，限制并发，传入 reader.IndexPreviews。每个读取窗口用 observability.WorkerContext 隔离请求耗时字段。 |
| `internal/visual` | 截图局部匹配。Extract 解码一次预览，提取重叠亮度块并返回同一幅图供整页取样，Coarse 交错抽样。NewQuery 构造多尺度查询，Candidate 粗筛，Score 复核相对位置 | 仅处理预览字节和图像，不接触文件、书目、权限和 HTTP。查询结构只在本次调用内共享。 |
| `internal/catalog/image_search.go`、`image_index.go`、`image_features.go`、`image_prints.go`、`preview_warm.go` | 可读卷册范围、原页码与排序；按卷原子发布可重建的 `<数据库>.search` 索引。长短卷交错调度。粗筛顺序读前段，精查只读候选页。整卷亮度指纹另存为可选的 .pages.prints，供两卷比对和作品匹配复用 | cmd/hamango 在启动复扫后运行 Library.RunImageSearch，和作品比对共用 reader.IndexPreviews。新生成的整页像素直接交给按卷复用的 visual.Extractor.Extract，搜图和作品指纹共用亮度平面；已有 JPEG 经解码校验后再用。全量和深度扫描核对缓存并清理失效文件，增量扫描只核对书目发布传回的变动卷。导入、恢复、广告变化和损坏反馈进入同一正文处理队列。以库为单位跟踪并取消在途解码，关闭后从索引、补齐和检索范围退出，保留当前版本的缓存。管理员补齐内页复用该任务，在卷间优先处理增量索引。仅提取特征和查询需要调用 visual。 |
| `internal/httpapi/image_search.go` | 搜图、可见进度和管理员重试均给出已开启且可读的库名。ImageSearch.vue 先查范围再上传图片。校验图片、限制并发、返回前复核权限 | 共用账号与密钥中间件、archive 缩图和 catalog 检索入口。查询图只在请求内使用。 |
| `internal/catalog/work_editions.go`、`work_candidates.go` | 在自动合集内部复用 work_prints，按页数限定候选。密集大组按有序匹配的位置范围和指纹分段筛选。从原始末十页识别公共附页，筛选和正文复核共用调整后的结尾。成员指针和结尾调整量一致的组复用直接证据和采样窗口 | work_match 在别名发布后调用。work_series 和 recommendations 先检查可读性，再共用 editionLinks.cluster 选择可读的最大文件。 |
| `internal/catalog/work_variants.go`、`work_chapters.go`、`work_volumes.go` | 按署名和有旁证的分支、角色、遮字、连续卷号、章节格式和合订出处生成关联。chapterBranch 识别短名分篇；work_volumes 识别副题前后的罗马卷号、特装附册、英文分期与话数。recommendation_index 解析章节与排序，推荐快照保存匹配依赖，变动后由后台重新计算 | localTitleEvidence 汇总标题证据；work_match 复用按库见证，在开头比对时核对简称合订本和异写标题。work_series 为列表、详情和收藏选出可见主名。 |
| `internal/catalog/work_title.go` | 在推荐快照中保存主标题边界，按署名、独立书名与明确的分卷或合订标记生成关联。 | recommendation_index 在书目变化时更新特征。recommendation_title 复用长标题匹配计算相关度。work_match 按书库保存直接证据，work_series 按权限选主标题，版本由 work_editions 核对 |
| `internal/catalog/work_match.go`、`collection_filter.go` | 推荐索引发布后由单个后台任务查各个标题和署名，复用首页起和合订本末卷附近的五页亮度指纹。按书库保存可验证的同作品关联。workCache 由 RunWorkMatching 独占，保留上次完整匹配的指纹、无署名候选和版本关系。可读版本的标签取并集，先筛选后分页 | cmd/hamango 将 reader.Covers.IndexPreviews 接到 Tags.RunWorkMatching。发布书目和入队时为启用搜图的卷登记正文处理。后台采样、封面预热和摘要补录通过 Library.AcquireBackgroundBook 等待该卷输出，等待不占解码名额，前台独立。catalog 在窗口前后核对文件版本，reader 按窗口复用打开的归档，逐页释放计算资源。采样优先使用整卷指纹，不可用时按需取页。卷册身份按前述目录与采样标识或完整摘要计算。相同文件先用扫描标识建立直接证据，再按权限选代表。后台和 HTTP 共用 reader.PageValidator。开头、内页和版本由 readWindows 统一调度，采样后批量写入 work_prints。work_series 和 recommendations 按当前权限调用 family，手动合集与目录合集共用标签规则。 |
| `internal/catalog/libraries.go`、`web/src/Libraries.vue` | 书库增改、自动合集和以图搜漫开关。library_roots 持久化设置，Library 在书目锁内发布排除范围，资格变更唤醒 RunIndexes | 管理员通过 POST /api/libraries 和 PATCH /api/libraries/{id} 设置 autoCollections 和 imageSearch。创建时 RegisterLibrary 通过 scan.Jobs.QueueFullWith 在同一事务登记库和首轮全量任务，发布配置后返回 201 和 X-Scan-Job-Id。后台复用按库扫描及正文阶段。首次升级移除预览版 image_search 列，忽略全局标记；新列 image_search_opt_in 默认关闭，之后保留手动选择。推荐快照仅为参与者生成作品键，workCandidates 从有键的书构建署名、摘要和页面证据。 |
| `internal/catalog/readlists.go`、`readlist_members.go`、`internal/httpapi/readlists.go` | 有序书单、归属、公开范围、成员与续读 | 仅 readlists 表带 owner_id 和 public。旧共享书单归首位管理员，保留原公开状态。HTTP 按登录账号调用 ForUser，写入同时校验归属与 revision。书架、搜索、OPDS 和 Mihon 复用可见书单和书库权限，CBL 仅匹配可读卷册。access.DeleteReader 在账号事务内回调 catalog.RemoveReaderLists。 |
| `web/src/ReadLists.vue`、`ReadListDialog.vue`、`ReadListImport.vue`、`readlists.ts` | 书单目录、创建、设置、成员排序、按书单顺序阅读与 CBL 交换 | Detail 和 SelectionActions 共用加入书单弹窗。ReadLists 用 CollectionEditor 分页选书，excludeList 在查询时排除现有成员。创建与导入走 saveReadList，批量添加走 appendRequest。 |
| `internal/catalog/work_series.go`、`manual_series.go`、`collections.go` | 自动合集随推荐索引更新。work_series 通过 lockWorks 校对书目版本并锁定已发布的推荐索引，按参与遍历的书库权限复用最多四份列表快照，书目和匹配结果发布时由 invalidateWorkLists 统一失效并递增 workVersion。会话与书目版本接口携带该值，前端只刷新自动合集、对应搜索行和推荐。手动合集复用有序书单的 SQLite 存储与版本检查。目录合集引用书库及目录系列 | HTTP 的 work-series、manual-series、collections 分别提供可见成员。Collections 和 Search 调用列表，CollectionEditor 分页选书或选目录。手动修改提交后更新推荐反查。 |
| `internal/catalog/recommendation*.go` | 根据有效标题、创作者和分类标签维护内存倒排索引，按可读范围排序、合并版本，批量读取当前账号的完成状态 | cmd 在恢复在线书目后运行 Tags.RunIndexes，和启动复扫并行。首次推荐请求等候正在运行的标签预热，复用修订号一致的标签快照。按可用 CPU 并行准备独立卷特征，按原书目顺序发布。图片匹配等待复扫结束。书目发布和元数据、标签编辑唤醒后台刷新。Detail 通过 `GET /api/books/{id}/recommendations` 调用 Tags.Recommendations，与后台共用构建入口。 |
| `internal/catalog/ad_pages.go`、`internal/httpapi/ad_pages.go`、`web/src/bookDetail.ts` | 保存每本书确认的原始页号和文件版本，按已有采样给出其他书的广告建议 | HTTP 调用 Library 和 Tags。索引按正文窗口取原页，封面预热与交付共用 Library.CoverSource。详情、预览、封面选页和阅读器共用 pageOrder，保存书签前转换回原页。 |
| `web/src/PageExplorer.vue`、`PageThumbnail.vue`、`PreviewRail.vue`、`previewWindow.ts` | 选页弹窗滚动定位当前页、长按多选和广告标记。详情和弹窗按可见行及上下各一行加载 | BookPreviews 和 PageExplorer 共用 previewWindow 与 PageThumbnail，PreviewRail 只控制各自滚动区的 scrollTop。每张图独立管理重试和取消 |
| `web/src/dismissOutside.ts` | 管理面板、搜图、筛选、阅读设置与菜单共用外部点击和焦点移出规则 | 展开组件声明入口与内容区域，决定如何保留草稿、停止刷新或更新路由。App 补齐原生 popover 的键盘移出。 |
| `web/src/fullscreen.ts` | 在当前文档内区分阅读器全屏和本次浏览全屏 | App 监听退出、失焦和页面隐藏，Reader 仅在离开正文时结束普通全屏。全屏状态不写入账号偏好。 |
| `web/src/Reader.vue`、`PageSlider.vue` | Reader 管理手势与页序，PageSlider 管理拖动期间的目标页、缩略图和取消 | 使用 Reader 的逻辑页到原页映射。释放后才调用 goToPage，浏览缩略图不写进度。 |
| `web/src/Tasks.vue`、`library.ts` | 后台任务历史和自动续读 | taskHistory 读取最新一批，Tasks 观察列表末端，用末条任务编号读取更早的记录。定时检查、扫描进度和空库页用 taskStatus 请求单条状态，根据运行任务编号分别更新进度，正在处理正文的扫描置顶但不改变续读游标；任务编号或状态变化后再读历史。 |
| `web/src/ShelfSort.vue`、`CatalogPagination.vue`、`GridCapacity.vue`、`ViewportPager.vue`、`shelfPreferences.ts`、`pagination.ts`、`internal/access/preferences.go` | 系列与卷册排序、账号记忆、翻页、跳页和键盘导航 | `shelf_preferences` 按账号保存系列层级与卷册层级的稳定排序，`/api/me/shelf-preferences` 校验并读写；`shelfPreferences.ts` 负责账号切换时读取并串行保存，显式 URL 排序优先，随机排序不持久化。GridCapacity 共用网格样式和 SortNote 测量整行容量，书卡列表传 pageSize 给 httpapi.gridPage，目录合集用同一容量本地切片。书架、系列、收藏、合集、书单和历史在末端通过 ViewportPager 按需追加页面，同时保留标题旁的分页和跳页入口；请求可取消并按查询去重。只切换页码时保留工具栏，固定位置与窄屏布局由 style.css 统一处理，ShelfFilters 等筛选项就绪后通知页面恢复位置。 |
| `web/src/ReadBadge.vue`、`readStatus.ts` | 封面已读角标、读取进度、等待进度写入 | 书架和首页由 catalog 在列表中返回当前账号的完成状态，详情以 overview=1 一并获取当前用户进度和下载权限 |
| `web/src/MetadataValues.vue`、`BookTagEditor.vue` | 系列多值字段与卷册标签输入、逐项增删 | SeriesMetadata 保存题材和别名。BookTags 展示全部筛选链接，BookTagEditor 通过 bookEdits 仅提交标签差量 |
| `internal/httpapi/openapi*.go`、`web/docs.html`、`web/src/docs.ts`、`web/src/ApiDocs.vue` | 原生接口的权限、参数、示例和响应说明 | 账号层公开 `GET /api/docs` 和 `GET /api/openapi.json`。独立入口不启动主应用和会话加载，和密钥页共用 ApiDocs。Go 生成与账号和主机无关的 OpenAPI，路由测试核对两层注册的方法和路径。Vue 在本地检索并按当前站点生成示例。 |
| `internal/httpapi/opds.go`、`opds_groups.go`、`opds_atom.go`、`opds_search.go` | OPDS 1.2（Atom、OpenSearch、PSE）及 2.0（JSON、分组搜索） | 两版目录共用 catalog 查询、书库范围、书单权限和分页；api_keys.go 对目录及相关资源接受邮箱和设备密钥。PSE 通过 server.go 复用页校验与 reader.PNGPage，PDF 直接走 archive 的 JPEG 渲染；原文件仍单独鉴权。 |
| `web/src/ApiKeys.vue`、`KeyHistory.vue`、`CopyButton.vue`、`internal/httpapi/api_keys.go` | 设备密钥和客户端连接地址 | 登录会话管理当前账号密钥，access 验证散列。httpapi 在密钥认证成功后传递账号与密钥编号。observability 在 HTTP 请求结束时按模板批量记录，按账号和时间查询，支持撤销后回查。KeyHistory 复用 activityTime.ts 计算日期区间。通用复制按钮处理公开地址和示例。一次性密钥只保留在当前页面的创建结果中 |
| `internal/httpapi/book_navigation.go`、`shelf.go` | 正文页、同卷版本、书架与阅读历史的分页输出 | 调用 catalog 的 BodyPages、Editions、Shelf 和 ReadingCards。版本和推荐复用可读范围内的聚簇，元数据展开仅批量查当页标签。按路径查询由 shelfSelection 从 volume_identity 的库号和路径索引查在线书架，标签仅筛选命中卷册。HTTP 逐卷核对查询时的路径与 Library.Lookup。 |
| `web/src/Users.vue`、`ReaderLibrarySelect.vue`、`internal/access/libraries.go` | 读者书库权限与可搜索的多选下拉框 | Users 计算授权差量，经 httpapi 的 PATCH 一次提交。access 在单次事务中验证读者和每个库号并写入。管理员固定拥有全部权限。 |
| `internal/access/` | 用户身份、停用状态和可访问的书库范围 | 鉴权入口统一检查会话和密钥。Users 通过 httpapi 的管理员路由停用、恢复或删除读者；DeleteReader 负责事务，reader 和 catalog 分别清除个人进度与标记。 |
| `internal/httpapi/management.go`、`internal/catalog/remove_book.go` | 书库与读者查询、单卷及批量移出与恢复 | httpapi 校验权限，查询 access 和 catalog。catalog 按库和系列解析在线成员，预览和执行均按去重卷册 ID 集合核对版本。单卷与批量共用事务，提交后一次发布。removed_books 保留原 ID，按 volume_identity 的库和路径跳过扫描。恢复复用导入校验，在写入书架的事务中解除移出标记。 |
| `internal/httpapi/`、`cmd/<命令>/` | HTTP 参数、响应与错误映射，程序装配和命令行参数 | 把请求交给业务包。基准命令直接调用被测查询，另测 HTTP 开销 |
| `web/` | 书架、筛选 URL、浏览器列表缓存与滚动恢复 | 页面共享筛选状态和 API 调用入口，按用户和书库隔离缓存 |
| `web/src/MixedSearch.vue`、`shelfFilters.ts` | 顶栏和合集搜索共用输入草稿、键盘操作与标签联想。路由保存已提交的文本、包含和排除项 | ShelfFilters 与顶栏共用标签范围、选中规则和候选请求。Shelf、SeriesBrowser 和 Search 共用筛选参数，catalog 在分页前取交集。 |
| `web/src/ImageSearch.vue` | 顶栏粘贴或选图，查看结果与索引状态，切换图片时取消上次请求 | MixedSearch 按需加载，在 App 顶栏下展开，收起时恢复焦点和书架位置；复用 PageThumbnail、bookDetail.pagePreviewURL 和阅读器 previewPage，从匹配页阅读。建库中只轮询状态。 |
| `web/src/SelectionActions.vue`、`RemoveBooks.vue`、`RemovedBooks.vue` | 卷册、系列的选择操作与管理员移出、恢复 | Shelf、SeriesBrowser、Search 共用选择栏，通过 library.useShelfRevision 暂缓操作中的列表刷新。SelectionActions、Detail 和 Shelf 共用 RemoveBooks，调用 bookEdits 预览并在原按钮二次点击确认。Libraries 在单选书库时经 RemovedBooks 查询和逐卷恢复。 |
| `web/src/bookEdits.ts` | 发送卷册标签、元数据、封面、广告页修改及移出请求，等待书目写入完成 | BookMetadata 提交 title，catalog 在 metadata.go 统一解析漫画名和文件名。Reader 与 CoverPicker 通过 setBookCover 提交原页码，reader 区分手选首页与自动封面。CoverPicker 删除封面时通过同一入口恢复自动选择，保留上传候选。详情按卷等待，首页和书单同时等待 readStatus.ts 的进度写入。 |
| `web/src/nearbyCover.ts`、`internal/reader/covers.go`、`cover_layout.go` | 邻近书卡的封面加载、按显示尺寸选图 | 书架、推荐、搜索、历史及书单共用。reader 在方向校正后的缩小图上裁切双开首页或识别展开书衣的折口和书脊，内页缩略图保留完整画面。HTTP 鉴权后通过 writeCover 交付系列和卷册封面，Covers.BookCard 读取持久化小图，独立上传的系列图按内容在内存缓存。第一页和选页共用 pageThumbnail，按实时文件版本查 FirstPreview，再回退到共享内页缩略图。 |
| `web/src/LoadingIndicator.vue` | 页面和局部等待的 Logo 动画、减少动态效果和无障碍状态 | 书架、详情、阅读器、管理及选择器按各自加载状态调用。单张图片由 nearbyCover 的 vImagePlaceholder 提供占位，完成或失败后移除 |

依赖从入口指向业务包。catalog 接收书库范围作为查询条件，不依赖 HTTP、扫描器或阅读器。一个包需要另一个包提供能力时，先尝试直接调用已有入口；出现具体替换需求时，再在调用方定义小接口。业务规则留在归属包，提取共享代码前列出实际调用者和需要共同保证的行为。

## 示例：给书架筛选增加“排除标签”

先搜“标签”、`tag_id`、书架请求和测试。由 catalog 定义排除的含义，列表与总数使用同一组条件，分页只作用于列表。HTTP 解析排除项，前端保存相应 URL 和缓存键，基准调用同一查询。用两个书库的小样本验证被排除的书、其他书库的书均不会返回，计数与分页前的结果一致。

## 模块和选型怎样变更

新增包或更换技术方案前，在任务中记录遇到的问题、已有方案的局限、备选方案、验证依据和影响的调用方。在同一次改动中更新本页，清理已淘汰的实现和引用。实测数据放在任务记录或基准报告中，并从决策处链接过去。

扫描任务由 scan 保存范围和历史，catalog.ScanLibraryWithProgress 统一处理整库和目录批次，合并并发布书目。HTTP 校验库号和相对子目录，Jobs.Start 按指定范围运行，Vue 任务重试沿用该范围。实时和定时变化通过 Jobs.StartChanges 独占提交，catalog.ScanChanges 复用同一刷新入口。实时批次失败立即核对对应书库，定时任务失败保留到下一轮；单卷警告不触发全库重扫。后台任务按 jobId 调用管理员 POST /api/tasks/cancel。Jobs.Cancel 移出待执行项或取消对应目录与 PageTask 的共用上下文；catalog 释放未完成页的等待者，复用现有提交边界。主动停止写入 canceled，不触发实时回退或合并重试；服务重启把遗留 running 标成 interrupted，新建按当前配置执行的全量核对。
