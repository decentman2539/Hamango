<img src="web/public/logo.svg" alt="漫仓" width="88" align="right">

# Hamango · 漫仓

漫仓是一款自托管的漫画管理与阅读工具。单行本、连载和番外即使分散在不同目录，也能按系列一起读，无需改名或搬动原文件。

支持 CBZ、ZIP、CBR、RAR、PDF 和 EPUB。网页和 API 由同一个 Go 服务提供，数据存入 SQLite。

## 界面预览

<pre><span id="hamango-0"><a href="#user-content-hamango-6"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/preview.webp"><picture><source media="(prefers-reduced-motion: reduce)" srcset="screenshots/slide-1.webp"><img align="texttop" alt="自动轮播" src="screenshots/preview.webp" width="90%"></picture></a><a href="#user-content-hamango-1"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a>  </span><span id="hamango-1">  <a href="#user-content-hamango-6"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/01-library.jpg"><img align="texttop" alt="全部书库" src="screenshots/slide-1.webp" width="90%"></a><a href="#user-content-hamango-2"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a>  </span><span id="hamango-2">  <a href="#user-content-hamango-1"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/02-detail.jpg"><img align="texttop" alt="漫画详情" src="screenshots/slide-2.webp" width="90%"></a><a href="#user-content-hamango-3"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a>  </span><span id="hamango-3">  <a href="#user-content-hamango-2"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/03-reader.jpg"><img align="texttop" alt="双页阅读" src="screenshots/slide-3.webp" width="90%"></a><a href="#user-content-hamango-4"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a>  </span><span id="hamango-4">  <a href="#user-content-hamango-3"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/04-collections.jpg"><img align="texttop" alt="系列合集" src="screenshots/slide-4.webp" width="90%"></a><a href="#user-content-hamango-5"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a>  </span><span id="hamango-5">  <a href="#user-content-hamango-4"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/05-settings.jpg"><img align="texttop" alt="书库设置" src="screenshots/slide-5.webp" width="90%"></a><a href="#user-content-hamango-6"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a>  </span><span id="hamango-6">  <a href="#user-content-hamango-5"><img src="screenshots/offset.svg" alt=""><img align="texttop" alt="上一张" width="5%" src="screenshots/left.svg"></a><a href="screenshots/06-dashboard.jpg"><img align="texttop" alt="服务器看板" src="screenshots/slide-6.webp" width="90%"></a><a href="#user-content-hamango-1"><img align="texttop" alt="下一张" width="5%" src="screenshots/right.svg"></a></span></pre>

[自动轮播](#user-content-hamango-0) · [书库](#user-content-hamango-1) · [详情](#user-content-hamango-2) · [阅读](#user-content-hamango-3) · [合集](#user-content-hamango-4) · [设置](#user-content-hamango-5) · [看板](#user-content-hamango-6)

<sub>示例漫画：《小辣椒与萝卜头》 · David Revoy · 中文翻译：Ran Zhuang · [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) · [素材与完整署名](screenshots/CREDITS.md)</sub>

## 写在前面
**ps.建议用ai搓一个爬虫来定时下载漫画并调用本项目的写入tag标签和元数据，体验更佳**

先唠叨几句，为什么会创建这个项目呢？因为没有好用的漫画项目！

在漫长的漫画生涯中，我遇到了很多痛点：
- 资源占用大，比如komga这种java语言，我嘞个一个漫画管理工具占用10GB啊
- 没人考虑小水管带宽，鉴于国内的特殊情况，很多家庭没有公网、没有高上传，无论你是frp还是tailscale，看那种一页十几MB的漫画，都卡顿不流畅
- 复杂配置，我就是看一个漫画，为什么要考虑一堆的权限、工具、功能？90%的用户真的需要吗？
- 不能自动整理漫画，我一般是用脚本自动下载ehentai/哔咔的漫画，但是下载完成，难道还需要我手动整理某一部漫画的1、2、3集？为什么不能自动整理？
- 没有标签搜索，我在将标签tag刷入到系统中后，为什么不能像ehentai那样使用“单行本” “性转” -“福瑞”这种标签搜索语法来快速搜索？
- 优化差，扫描一个库，需要全量转半天，为什么不并发增量扫描？
- 广告页过滤，现在一堆广告组，在漫画里面插入垃圾广告页，为什么不能自动识别和过滤不显示？
- 条漫/韩漫效果差，几乎没人愿意优化这个阅读的体验，没有合适的阅读和预览实现

综上所述，我搓了这样一个工具来解决这些问题，目前个人使用了一段时间，体验还是很不错的，碾压其他项目，一个真正为本子而生的漫画库管理工具

## 主要功能

- **新手引导**：首次使用时会按区域介绍侧栏，仅在页面上有至少两步可介绍的功能时显示页面引导。「跳过」、右上角的 × 或 Esc 只结束当前段。点侧栏底部的仓鼠头像，可以换头像或「重新开始新手引导」。每个账号的默认仓鼠颜色固定。
- **跨库整理系列**：新书库默认关闭自动整理。管理员先在「管理书库」为需要关联的书库开启「整理合集」，再打开「系列合集 → 自动」，查看按书名和作者归在一起的各卷。漫仓会比对内页，折叠同一卷的不同译本或扫描版。有多个版本时，点「全部版本」展开。
- **我的书单**：在「系列合集」下方新建书单，比如「周末短篇」。点「添加漫画」批量选书，调整顺序后可以接着上次的位置跨卷阅读。也可以从漫画详情或勾选多本后点「加入书单」。新书单默认仅自己可见，打开「书单设置 → 公开给其他读者」后，本站其他账号能在「他人公开」中阅读自己有权限的漫画。支持导入和导出 ComicRack 书单（CBL）。
- **按标签找书**：从侧栏进入「全部书库」或某个书库。在顶部搜索框输入「科幻」，从下拉建议中选中标签，再用同样的方法选「短篇」，就能找到同时带这两个标签的漫画。
- **以图搜漫**：在顶部搜索框粘贴整页或局部截图，也可以点「以图搜漫」选择 PNG、JPEG 或 WebP。选图后先显示你有权阅读且已开启搜图的书库，有可搜漫画时自动搜索，没有可搜漫画时不上传图片。结果在搜索栏下方展开，点缩略图从匹配页阅读，按 Esc 或点击区域外收起。管理员在「管理书库」为需要搜索的书库开启「以图搜漫」，首次升级到 1.7.1 时所有书库默认关闭，包括原来已启用的书库。新书库也默认关闭，之后的选择在重启后保留。开启后自动全量扫描该库，先更新书目，再为缺少有效索引的漫画处理正文页。同一页的缩略图、搜图特征和作品指纹共用解码结果，封面和书卡也会复用这次处理。可在「后台任务」或「服务器看板」查看同一条扫描任务的进度。关闭后停止该库建索引和内页补齐，已有索引保留供重开复用。索引保存在数据库旁的 `<数据库文件名>.search` 目录，重启后复用。只搜索已开启书库中你能阅读的漫画，服务器不保存查询图片。
- **排除标签、只看未读**：在书库页面点排序旁的「筛选」（窄屏上只显示滑杆图标），在「阅读状态」里勾选「未读」。不想看恐怖题材，就在「标签」里点「恐怖」旁的减号。
- **自定义漫画名**：管理员在详情页点「编辑元数据与封面 → 编辑元数据」，把 `007.cbz` 的「漫画名」填成「星海 第 7 卷」，就能按新名字搜索，磁盘上的文件名不变。清空后显示「007」，点「恢复原名」可重新使用导入或文件内的标题。
- **元数据来源**：扫描时自动读取包内的 `ComicInfo.xml`。手工值优先于导入值，导入值优先于包内资料；标题缺失时使用文件名。删除 XML 后可在「管理书库」勾选对应书库并点「刷新元数据」，再从「编辑元数据」核对来源。
- **阅读时换封面**：管理员读到合适的一页，点右上角的「设为封面」图标。双页模式下可选左页或右页。要撤销，在详情页选「恢复默认封面」。
- **批量操作**：勾选封面左上角，选中的漫画会亮起金色边框。底部可以收藏系列或卷册。只选卷册时，还可以标记已读或未读、加入稍后阅读或书单。按 Esc 可取消选择。
- **删除和恢复**：管理员在底部操作栏点「删除」，或点漫画、系列详情里的垃圾桶，原按钮会变成红色的「确认删除」。5 秒内再点同一按钮才会移出，点别处或按 Esc 可取消确认。删除系列会移出该系列的全部在线卷册，包括其他页和被筛选掉的卷册。原文件和阅读进度保留，重新扫描会跳过这些漫画。在「管理书库」勾选一个书库，点「已移出」即可逐卷恢复。
- **管理书库**：卡片上显示系列和散本数量。点库名进入书架，点旁边的铅笔直接改名，按回车保存，按 Esc 取消。点封面或右上角勾选框可以批量选择书库。
- **定时扫描**：在「管理书库」点「定时扫描」，直接在工具栏下为全部书库设置一个计划。默认按服务器本地时间每周日 03:00 执行。可以设置每隔几分钟或几小时、每天、每周任选几天，或按月执行，也可关闭。按月可选固定日期（如 15 日），或第几个星期几（如第二个周二、最后一个周日），再选择时、分。固定日期在短月取月末；选第五个星期几时，缺少第五次的月份跳过。
- **全量扫描**：在「管理书库」选中书库后点「全量扫描」，或点「扫描全部」并再次确认。全量会核对目录中每个文件的版本，并检查已开启搜图的书库索引。未变的漫画复用已有解析结果和有效索引。书目没有变化时，不重写书目。需要强制重新解析归档时选「深度扫描」；已知缺页可在「以图搜漫」点「重试失败页」。
- **增量扫描**：只为新增或变化的漫画更新搜图索引。实时监听已处理的变化，定时任务不会重复扫描；处理失败的文件会保留重试。无变化的书库跳过。首次执行、监听中断、变化过多或无法可靠接收通知（如 NFS、SMB 和 FUSE 挂载）时，会遍历相应书库核对文件版本，复用未变卷册的分析结果。下载脚本调用 `POST /api/library/scan` 默认增量扫描，可用 `library` 指定书库 ID、`directory` 指定相对目录。全量扫描用 `kind=full`，可指定书库，不能限定子目录。
- **添加书库**：登记后自动进入新书架，已有扫描运行时会排队。首批漫画上架后就能阅读，后续批次自动显示。中断后再次扫描会复用已上架且未变化的书目。关闭「以图搜漫」和「整理合集」可跳过内页建索引和合集采样。扫描期间最多单路预热 16 本封面，浏览、搜索或翻页时暂停派发，空闲后再补齐。
  - 大于 512 KiB 的 ZIP、CBZ、RAR、CBR、EPUB 和 PDF 用文件结构和采样识别，通常无需整包计算摘要。找回旧版离线漫画的阅读记录时，可能需要核对候选文件的完整摘要。PDF 计页工具也可能读取整个文件。
  - 固实 RAR 中的 ComicInfo.xml 如果需要先解压大量内容，普通和全量扫描会暂缓读取。可对该库执行「刷新元数据」「分析书库」或「深度扫描」读取这些资料。
- **停止任务**：管理员在「后台任务」找到对应编号，点击「停止」。排队任务直接退出，正在处理的任务等当前文件操作或提交结束，保留已上架的漫画和已完成的索引。点击「重试」会新建任务。停止只针对本次，后续定时扫描和重启核对仍按当前设置运行。
- **并发管理**：「管理书库 → 并发管理」的「自动并发」默认勾选。滑杆设定上限，降档时显示当前值。根据读盘（含目录遍历）和前台浏览、搜索、翻页的响应时间调节，持续变慢时降低目录扫描和后台图片处理并发，平稳后逐步恢复。扫描时如果连续的小块读取占用大量时间，即使只剩一路读取，也会在漫画之间短暂等待，给浏览、翻页和其他程序留出读盘时间。固定模式不加这段等待。全部书库共用，不需要识别物理盘或授予容器额外权限。后台图片处理默认上限为可用线程的四分之一，扫描归档、补录摘要、搜图建库、补齐内页、封面预热和作品比对共用其读取额度。目录扫描、阅读转码和预览图加载默认上限各为一半，向上取整，目录扫描最多 16 路。用户浏览、搜索或阅读时，目录扫描与后台读取即时收至一路并暂停封面预热，已开始的读取会继续。升级前已保存的并发设置沿用固定模式，勾选「自动并发」并保存即可开启。
- **缓存管理**：在「管理书库 → 缓存管理」查看内页缩略图已用容量和缓存挂载点报告的可用空间。全部书库共用，默认不限，可按 MiB 或 GiB 设置整数上限。已用按缩略图内容计，不含封面、书卡、省流图、搜图特征及数据库额外开销。达到或调低上限只暂停新增，仍可显示已有图片和现场生成的新图。提高上限或清理后有余量就能继续缓存。
  - Linux 写入前按图片库路径检查，预留约 1 GiB。聚合挂载的可用量可能与单盘不同。无法查询、空间不足、磁盘写满或配额耗尽会暂停，约每 30 秒复查，恢复后继续接收新图。暂停原因也会显示在服务器看板。
- **图片缓存**：在「服务器看板 → 书库分布」的环图下方点「图片缓存」和磁盘占用数字，原位展开查看封面与书卡、内页预览、阅读转码的空间占比和命中率。可以选择一个书库预热封面，或按类型清理缓存。
  - 阅读、选页、整理合集和搜图共用同一份内页缩略图。整理合集只保存实际抽样生成的缩略图，不为已有指纹重读漫画。启用以图搜漫后，建索引时会尝试保存每张成功处理的正文页缩略图，占用空间随页数增加。普通页可直接预览。条漫保留完整长缩图，首次预览时从中选取 2～4 段拼成一张图，随后可复用成品。
  - 旧卷或清理过预览的书库，可选择「操作范围 → 补齐内页」。只为已开启以图搜漫的书库补缺失的缩略图，不重建搜索索引。额度或空间不足时停止补齐，恢复后可再点一次。清理「内页预览」会移除这些图片，仍可正常搜图。
- **管理 API**：管理员在「侧栏底部头像 → API 密钥」创建密钥，打开 `/api/docs` 复制 cURL 示例。自定义控制台用管理员密钥请求 `GET /api/admin/overview`，获取书库、卷册、目录系列、页数、字节数和账号总数。脚本可以管理书库、导入漫画、修改元数据和标签，也可以创建读者并分配书库权限。单卷用 `DELETE /api/books/{id}` 移出。批量移出前用 `POST /api/books/removal-preview` 核对卷数，再将相同的选择和返回的 `revision` 提交到 `POST /api/books/remove`。
- **连接阅读器**：点侧栏底部头像 →「API 密钥」，为每台设备创建密钥，按页面说明复制 [OPDS 目录](#用-opds-阅读漫画)、KOReader 进度同步或 Mihon 的 Komga 图源地址。KOReader 连续滚动时同步屏幕顶部的页码。服务器会识别同一设备重复上传的旧位置，但记录仅在进程内保留；切换设备前仍建议先同步。Mihon 仅配置图源时，翻页进度保存在本机。
- **双页阅读**：按 `S` 打开「阅读设置」，在「页面布局」里选「双页（封面单独显示）」或「双页（从首页配对）」。↑ 翻到上一页，↓ 翻到下一页，左右键跟随阅读方向。按 `H` 查看快捷键。
- **条漫阅读**：识别为条漫后，默认竖向滚动。方向键小步滚动，空格按屏滚动。要定位到长图中间，按住进度条往上移，看到「细调中」后再左右拖动。
- **全屏选书**：按 `F` 切换阅读器全屏。勾选「阅读设置 → 始终全屏」后，返回书库、换书时也保持全屏。退出全屏、切换标签页或应用、刷新网页后自动关闭。
- **跨设备续读**：用同一账号登录，在「主页 → 继续阅读」点封面接着看。不想记录进度时，在漫画详情页选「无痕阅读」。
- **跳过广告页**：管理员按 `T` 打开「页面缩略图」，长按第一张卷末广告，依次点「选至末页」「标记广告」。其他卷出现相似页面时，可用「选择疑似广告」逐卷确认。标记后所有读者默认跳过这些页，原文件不变。
- **自动省流**：阅读 ZIP 或 CBZ 时，在「阅读设置 → 阅读画质」选择「自动」「省流」或「原图」。默认先用省流图，连续两次测得正文下载速度达到 32 Mbps 后，新请求改用原图，网速变慢时再切回省流。选择「原始尺寸」缩放时始终使用原图。

## 用 OPDS 阅读漫画

在「头像 → API 密钥」创建一枚设备密钥，复制对应的**完整目录地址**。在阅读器里添加 OPDS 目录，用户名填漫仓账号邮箱，密码填刚创建的 **API 密钥**。手机连接时要用手机能访问的服务器地址。

| 阅读器 | 在服务器地址后使用的路径 | 支持的操作 |
| --- | --- | --- |
| 传统 OPDS、Atom 或支持 PSE 的阅读器 | `/opds/v1.2/catalog` | 浏览、搜索、下载；支持 PSE 时可在线逐页阅读漫画和 PDF |
| 明确支持 OPDS 2.0 的阅读器 | `/opds/v2/catalog` | JSON 目录、分组搜索、下载 |

不确定版本时先试 OPDS 1.2。例如 KOReader 在「OPDS 目录」选中卷册后，点「Page stream」可直接阅读，无需下载权限。只支持整本下载的客户端和 EPUB 需要管理员为该账号开启原文件下载。逐页请求可能包含预取，不会写入漫仓的阅读进度。

## 性能实测

省流适用于 ZIP、CBZ 中的静态 JPEG 和 PNG。用一卷 200 页的 JPEG 漫画实测，原图共 348.2 MiB，省流图共 73.7 MiB，**少传了 79%**。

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

## 使用 Docker Hub 镜像

[官方镜像](https://hub.docker.com/r/decentman123/hamango/tags) 支持 Linux amd64 和 arm64，Docker 会自动选择架构。以下示例使用 `latest` 拉取最新正式版。要固定版本，把 `latest` 换成已发布的版本号，例如 `1.6.0`。将 `/path/to/comics` 换成漫画目录的绝对路径。定时扫描按容器本地时间执行，示例中的 `TZ=Asia/Shanghai` 为北京时间，请按所在时区调整。

```sh
docker pull decentman123/hamango:latest
docker run -d --name hamango --restart unless-stopped \
  -e TZ=Asia/Shanghai \
  -p 127.0.0.1:18082:8080 \
  -v "/path/to/comics:/books:ro" -v hamango-data:/data \
  decentman123/hamango:latest
```

打开[本地书架](http://127.0.0.1:18082)创建管理员账号。局域网访问时，将命令和地址中的 `127.0.0.1` 换成服务器的局域网 IP。

容器以 UID 65532 只读访问 `/books`。书目、账号和进度保存在 `hamango-data` 卷中。升级前请先备份主库。拉取目标版本，再执行 `docker stop hamango` 和 `docker rm hamango`，用新镜像和原挂载重新运行上面的 `docker run`。

<details>
<summary>使用 Docker Compose</summary>

将以下内容保存为 `compose.yaml`，修改漫画路径。首次在该目录运行 `docker volume create hamango-data`（同名卷会复用），再执行 `docker compose up -d`。

```yaml
services:
  hamango:
    image: decentman123/hamango:latest
    restart: unless-stopped
    environment:
      TZ: Asia/Shanghai
    ports:
      - "127.0.0.1:18082:8080"
    volumes:
      - /path/to/comics:/books:ro
      - hamango-data:/data
volumes:
  hamango-data:
    external: true
```

升级时依次执行 `docker compose pull` 和 `docker compose up -d`。如果固定了版本号，先修改 `image` 标签。

</details>

<details>
<summary>基于官方镜像构建自定义镜像</summary>

例如，要默认监听漫画目录的文件变化，在空目录新建 `Dockerfile`：

```dockerfile
FROM decentman123/hamango:latest
CMD ["-listen", ":8080", "-library", "/books", "-database", "/data/catalog.sqlite", "-watch-library"]
```

在该目录执行 `docker build -t hamango:watch .`，再将上方 `docker run` 最后一行换成 `hamango:watch`。

</details>

<details>
<summary>从源码构建 Docker 镜像</summary>

在装有 Git 和 Docker 的机器上，拉取源码并构建本地镜像：

```sh
git clone https://github.com/decentman2539/Hamango.git
cd Hamango
docker build -t hamango:local \
  --build-arg VERSION="$(cat VERSION)" \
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

## 在线更新

登录后，点击左上角版本号旁的「历史」即可查看历次变化。历史随程序提供，无需联网。

管理员点击版本号会检查 [GitHub 正式版](https://github.com/decentman2539/Hamango/releases)。有新版时，弹窗从新到旧列出跨过的每个版本及更新内容。平时只高亮提示，检查结果缓存 6 小时。普通读者和 API 密钥不能检查或启动更新。

默认手动升级。配置下方任一种方式后，管理员可点击「更新至 …」，在 5 秒内再点「确认更新并重启」。点别处或按 Esc 可取消确认。重启期间服务会短暂中断，看到「更新完成」再刷新页面。

**如何恢复**：独立运行的更新服务先准备好新程序或镜像，再停服、保存并校验主库快照。准备或快照失败就不切换。新版启动后，更新服务检查主库、运行版本和健康状态，连续通过 3 次才开放访问。启动失败或 2 分钟内未通过检查，会尝试恢复旧程序和主库，重新检查通过才显示「已回滚」。仅保护这次启动，验收通过后不会因后来的故障撤销读者的新进度。

<details>
<summary>源码部署（Linux，systemd 用户服务）</summary>

使用专用账号，按「从源码运行」准备 Git、Go、npm 和编译工具。首次构建放在 `~/hamango/initial`，执行 `ln -s initial ~/hamango/current`。漫画、数据库和更新服务都放在 release 目录之外。先正常启动一次，确保主库已创建。已有安装沿用原来的数据路径。

将仓库中的 `scripts/update_guard.py` 和 `scripts/release.py` 复制到 `~/hamango/updater/`。以下两个单元放在 `~/.config/systemd/user/`。请按实际路径修改，确保更新服务能直接调用构建工具，Python 3.10 或更高版本即可。

```ini
# hamango-update.service
[Service]
ExecStart=/usr/bin/python3 %h/hamango/updater/update_guard.py --source %h/hamango --storage %h/hamango/updates --database %h/hamango/data/catalog.sqlite --url http://127.0.0.1:18082
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
```

```ini
# hamango.service
[Service]
WorkingDirectory=%h/hamango/current
Environment=HAMANGO_UPDATE_DIR=%h/hamango/updates/control
ExecStart=%h/hamango/current/.local/hamango -library %h/comics -database %h/hamango/data/catalog.sqlite
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
```

执行 `systemctl --user daemon-reload`，先启用 `systemctl --user enable --now hamango-update.service`，再启用并重启 `hamango.service`。自定义应用单元名时，给更新服务加 `--unit 单元名`。更新时从官方仓库拉取已确认的正式标签，在独立目录构建网页和程序，再切换 `current`。旧目录会保留，确认不再需要后可自行清理。

</details>

<details>
<summary>Docker Compose 部署（Linux，单实例）</summary>

已有服务名须为 `hamango`，直接映射本机端口。宿主机上的独立更新服务需要 Docker Compose、Python 3.10 或更高版本，以及管理容器、读写原数据库目录和保留文件属主的权限。不要给 Hamango 挂载 Docker 套接字。禁用对该容器的其他自动更新。

沿用原始数据目录，先确认主库已存在。示例假定原主库位于宿主机 `/srv/hamango/data/catalog.sqlite`，容器运行账号和更新服务的 UID、GID 一致。若使用命名卷，请先确认对应的宿主机目录，不要换成空目录。将上述两个 Python 文件放入 `/srv/hamango/updater/`，像源码示例一样通过独立服务运行以下命令：

```sh
python3 /srv/hamango/updater/update_guard.py \
  --compose /srv/hamango/compose.yaml --storage /srv/hamango/updates \
  --database /srv/hamango/data/catalog.sqlite --url http://127.0.0.1:18082
```

更新服务启动后，向原 `compose.yaml` 的 `hamango` 服务合并以下配置并重建该容器。保留原来的端口、书库和数据卷。若容器用户不同，需保证可读状态文件、连接控制套接字并读写数据库，可用 `group_add` 加入宿主机更新服务所在组。

```yaml
services:
  hamango:
    labels:
      com.centurylinklabs.watchtower.enable: "false"
    environment:
      HAMANGO_UPDATE_DIR: /run/hamango-update
    volumes:
      - /srv/hamango/updates/control:/run/hamango-update:ro
```

更新服务保留当前镜像，拉取并核对 `decentman123/hamango:X.Y.Z`，只重建 `hamango`。首次切换后，镜像选择保存在同目录的 `hamango-image.json`。日后手动重建要在该目录执行 `docker compose -f compose.yaml -f hamango-image.json up -d`，以沿用选定的版本。

</details>

单个更新服务只管理一套实例。更新期间不要手动重启或更换部署。存储目录中的 `before-update.sqlite` 仅保留最近一次切换前的主库，不包含漫画、图片缓存或搜图索引。若主机在切换中断电，或旧版也无法启动，需查看[更新日志](doc/logging.md)，停服核对程序和主库，必要时恢复匹配的旧版本和快照。确认恢复后才能清除异常的 `control/status.json`，依次重启更新服务和应用。

[项目架构](ARCHITECTURE.md) · [更新记录](CHANGELOG.md) · [日志排障](doc/logging.md) · [AGPL-3.0-only](LICENSE)
