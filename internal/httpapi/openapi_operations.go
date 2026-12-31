package httpapi

import (
	"strings"

	"hamango/internal/reader"
)

const (
	shelfQuery  = "library q tag[] excludeTag[] page pageSize sort state[] genre[] creator[] format writer publisher language seriesStatus[] releaseYear[] ageRating complete collection readList"
	filterQuery = "q tag[] excludeTag[] page pageSize"
	seriesQuery = "library! series!"
	bookPath    = "books/{id}/"
)

// Use only synthetic identifiers and metadata in public examples.
func sampleCard() object {
	return object{"id": "BOOK_ID", "libraryId": "A0000001", "title": "星海 01", "series": "星海", "pages": 48, "modified": "2026-01-01T00:00:00Z"}
}

func describeCatalog(paths *apiPaths) {
	g := apiGroup{paths, "书库与检索"}
	source := object{"id": "A0000001", "name": "漫画", "primary": true, "autoCollections": false, "imageSearch": false}
	g.add("GET libraries", member, "列出可读书库", "", nil, 200, "书库数组，含 id、name、primary、autoCollections、imageSearch").example([]object{source})
	g.add("GET libraries/{id}", member, "查询单个书库", "", nil, 200, "按 ID 返回可读书库配置，不包含服务器路径。无权限时返回 404").example(source)
	book := sampleCard()
	book["source"] = "星海/01.cbz"
	books := g.add("GET books", member, "搜索卷册与标签", shelfQuery+" series excludeList source[] expand", nil, 200, "items 为在线卷册书卡，total 为可见总数。按 source 查询时按书架排序，用 libraryId 和 source 关联结果，未找到或无权访问返回空页。expand=metadata 返回完整卷册，含 id、source、pages、tags 和 releaseDate（无日期为空字符串）。默认书卡按时间或文件大小排序时另有 sortValue 字符串（入库、更新和阅读为 Unix 毫秒，发行为原日期，大小为字节；无值省略），文件名取 source 末段。默认书卡支持 ETag，指定 source、expand 或 excludeList 时除外")
	books.example(object{"items": []object{book}, "total": 1})
	books["responses"].(object)["409"] = object{"description": "查询期间卷册路径发生变化，请重新查询"}
	g.add("GET library/version", member, "检查书目与合集索引版本", "", nil, 200, "version 书目版本，workVersion 合集版本").example(object{"version": "CATALOG_VERSION", "workVersion": 42})
	g.add("GET dashboard", member, "首页与继续阅读", "library", nil, 200, "books、series、recent、continue 四组书卡")
	g.add("GET series", member, "搜索目录系列及散本", shelfQuery+" mixed initial", nil, 200, "items 含系列、卷数和封面，total 为总数。混排还返回 seriesTotal、bookTotal。按时间排序时，sortValue 为筛选后最早入库、最早发行、最近更新或最近阅读的字符串（发行保留原日期，其余为 Unix 毫秒；缺失省略）").example(object{"items": []object{{"series": "星海", "libraryId": "A0000001", "volumes": 2, "coverId": "BOOK_ID", "modified": book["modified"]}}, "total": 1})
	g.add("GET shelf/cards", member, "批量读取卷册书卡", "id[]!", nil, 200, "按请求顺序返回可见书卡数组，最多 24 个 ID")
	g.add("GET shelf/tags", member, "按标签名称或别名补全", "q library series order after", nil, 200, "items、counts、aliases 和 hasMore。用最后一个标签作 after 续查").example(object{"items": []string{"题材:科幻"}, "counts": object{"题材:科幻": 3}, "hasMore": false})
	for _, field := range [][2]string{{"writers", "作者"}, {"publishers", "出版社"}, {"genres", "题材"}, {"languages", "语言"}, {"creators", "创作者"}, {"release-years", "发行年份"}, {"age-ratings", "年龄分级"}} {
		path, name := field[0], field[1]
		q := "library series"
		if path == "writers" || path == "publishers" {
			q += " q"
		}
		g.add("GET shelf/"+path, member, "获取"+name+"筛选项", q, nil, 200, "当前范围可选的"+name+"数组")
	}
	g.add("GET search/{kind}", member, "搜索目录合集或可见书单", "q=demo tag[] excludeTag[] page!", nil, 200, "items 和 more。须提供 q，目录合集可改用标签并返回 total")
	describeImageSearch(g)
	g = apiGroup{paths, "卷册与阅读"}
	detail := sampleCard()
	detail["tags"] = []string{"题材:科幻"}
	detail["source"] = book["source"]
	g.add("GET books/{id}", member, "卷册详情与前后卷", "overview=1 reader=1", nil, 200, "book.title 是显示的漫画名，book.source 为原文件相对路径。元数据按字段依次采用手工 edits、导入 imported、归档 archiveMetadata。归档可从包内 ComicInfo.xml 读取，标题缺失时回退到文件名；刷新归档不会清除手工和导入值。示例节选常用字段。adPages 为广告原页码。overview=1 增加原文件进度 recordedPage、favorite、later 和 download。reader=1 增加布尔值 webtoon，按前六张正文的显示尺寸识别条漫，超过六张时另参考前 18 张正文中最后四张，EPUB 或证据不足为 false，不修改阅读偏好").example(object{"book": detail, "format": "zip", "fileVersion": "FILE_VERSION", "adPages": []int{1}, "previous": "", "next": "NEXT_BOOK_ID", "position": 1, "readingDirection": "rtl", "webtoon": false, "recordedPage": 12, "favorite": true, "later": false, "download": true})
	g.add("GET "+bookPath+"pages", member, "正文页列表与缩略图", "page", nil, 200, "按正文分页，跳过广告页。读取图片、保存进度请使用 number 原文件页码。url、thumbnail 是相对地址，EPUB 无缩略图。total 为正文页数，fileVersion 为文件版本").example(object{"items": []object{{"number": 2, "url": "/api/books/BOOK_ID/pages/2", "thumbnail": "/api/books/BOOK_ID/pages/2?thumbnail=1"}}, "total": 1, "fileVersion": "FILE_VERSION"})
	const scaledImages = "。原生版在解码预算允许时，可为书中最高 6400 万像素的无损 WebP 静图生成缩略图。渐进式 JPEG 在长度已知、不超过 32 MiB 且扫描布局支持逐行解码时，原生版可在预算内缩小最高 1.92 亿像素的原图"
	op := g.add("GET "+bookPath+"pages/{page}", member, "读取原页、缩略图或省流图", "thumbnail quality convert warm", nil, 200, "*/* | 原文件页码对应的图像或章节，支持 ETag 校验。ZIP/CBZ 与 RAR/CBR 按目录和文件名自然排序，同目录纯数字页优先，不按文件大小。扩展名为 CBZ/ZIP 但签名为 RAR 的下载可直接读取，零号封面（如 00_cover.png）排在第 1 页正文前。thumbnail=strip 对长页按需取景，合成一张分段 JPEG，普通页保留完整画面。预览变体独立校验。缩略图、省流图和 convert=png 会保留匹配的 ICC（最多 256 KiB）或按源图颜色转换。原生版支持灰度、CMYK、常见 SDR 广色域和透明图校色。PNG 原页请求转 PNG 时原样返回。渐进式 JPEG 的首轮缩略图在后台校验完成前返回 private, no-store，不带 ETag。校验失败后再次请求该页缩略图可能返回 500"+scaledImages)
	op["responses"].(object)["204"] = object{"description": "已处理预热请求"}
	g.add("GET "+bookPath+"page-sizes", member, "获取原页尺寸", "pages=1,3,4", nil, 200, "按所选原页顺序返回显示尺寸数组（width、height），省略 pages 返回全卷。非法页码或重复参数返回 400，EPUB 除外")
	cross := g.add("GET "+bookPath+"cross-pages", member, "读取已确认的跨页组", "", nil, 200, "只返回当前文件版本下管理员确认的跨页组；firstPage 和 secondPage 仍是原文件页码，direction 表示视觉左右顺序，gap 是估计的接缝缺失宽度，合成图会以白色空隙保留该宽度")
	cross.example(object{"fileVersion": "FILE_VERSION", "items": []object{{"firstPage": 180, "secondPage": 181, "direction": "rtl", "leftCrop": 2, "rightCrop": 1, "offsetY": 0, "gap": 8, "confidence": 0.86, "algorithm": "cross-page-v1"}}})
	detect := g.add("POST "+bookPath+"cross-pages/detect", adminOnly, "识别卷册中的跨页候选", "", nil, 200, "管理员扫描相邻原页并返回候选，不会自动保存；候选允许少量水平裁切、上下错位和接缝缺失，needsReview 表示需要人工复核")
	detect.example(object{"fileVersion": "FILE_VERSION", "items": []object{{"firstPage": 180, "secondPage": 181, "direction": "rtl", "leftCrop": 2, "rightCrop": 1, "offsetY": 1, "gap": 8, "confidence": 0.86, "needsReview": true}}})
	g.add("PUT "+bookPath+"cross-pages", adminOnly, "确认跨页组", "", object{"fileVersion": "FILE_VERSION", "firstPage": 180, "secondPage": 181, "direction": "rtl", "leftCrop": 2, "rightCrop": 1, "offsetY": 0, "gap": 8, "confidence": 0.86}, 204, "按当前文件版本保存一组跨页；原始页和阅读进度不变").conflict()
	g.add("DELETE "+bookPath+"cross-pages/{first}/{second}", adminOnly, "删除已确认的跨页组", "v=FILE_VERSION", nil, 204, "删除当前文件版本的一组跨页").conflict()
	stitched := g.add("GET "+bookPath+"cross-pages/{first}/{second}", member, "读取合成跨页图", "v=FILE_VERSION", nil, 200, "image/jpeg | 仅当前文件版本下已确认的跨页组；缺失确认记录返回 404；文件版本变化返回 409；gap 对应的缺失区域保留为空白")
	stitched.conflict()
	stitched["responses"].(object)["200"] = object{"description": "image/jpeg | 合成跨页图", "content": object{"image/jpeg": object{"schema": object{"type": "string", "format": "binary"}}}}
	compare := g.add("GET "+bookPath+"similarity", member, "比对两卷的相似页面", "other!=BOOK_ID_2", nil, 200, "两卷均须可读，EPUB 除外。排除广告，按原页码有序一对一配对。与系列合集共用 16×16 亮度指纹，differentBits 不超过 42，单页 similarity=1−differentBits/256。pages 为正文数，comparable 排除低信息量 ignored 和读取失败 failed；coverage 为命中数除以本卷可比页数。整卷 similarity=2×命中数/双方可比页数之和，无可比页时为 0。")
	compare.example(object{"left": object{"id": "BOOK_ID", "pages": 2, "comparable": 1, "coverage": 1.0, "ignored": []int{2}, "failed": []int{}}, "right": object{"id": "BOOK_ID_2", "pages": 4, "comparable": 3, "coverage": 0.3333333333333333, "ignored": []int{}, "failed": []int{4}}, "matched": 1, "similarity": 0.5, "matches": []object{{"page": 1, "otherPage": 2, "similarity": 0.96875, "differentBits": 8}}})
	compare.conflict()
	compare["responses"].(object)["422"] = object{"description": "两卷正文总数超过 8192 页"}
	compare["responses"].(object)["429"] = object{"description": "两项比对正在进行，请稍后重试"}
	g.add("GET "+bookPath+"contents", member, "读取章节目录", "", nil, 200, "EPUB 章节及页码")
	g.add("GET "+bookPath+"file", download, "下载原文件", "", nil, 200, "*/* | 原始归档或电子书")
	g.add("GET "+bookPath+"editions", member, "查询同一卷的其他版本", "page", nil, 200, "items 含本卷所属版本簇，代表版本排首位。total 为版本数，representative 为代表 ID，有可见自动合集时附带 collectionId").example(object{"items": []object{sampleCard()}, "total": 1, "representative": "BOOK_ID", "collectionId": "COLLECTION_ID"})
	recommended := sampleCard()
	recommended["reason"] = "series"
	recommended["collectionId"] = "COLLECTION_ID"
	g.add("GET "+bookPath+"recommendations", member, "推荐相关漫画", "limit", nil, 200, "书卡数组，附推荐原因 reason 和可选的 collectionId").example([]object{recommended})
	g.add("GET "+bookPath+"progress", member, "读取个人阅读进度", "location recorded", nil, 200, "仅当前账号。默认返回原文件页码，未读为 1。recorded=true 时未读为 0。location=true 优先，返回 page 和 block").example(12)
	g.add("PUT "+bookPath+"progress", member, "保存阅读进度", "location", 1, 204, "已保存原文件页码。location=true 时改传含 page、block 的对象")
	g.add("DELETE "+bookPath+"progress", member, "重置阅读进度", "", nil, 204, "已清除当前账号进度")
	g.add("GET "+bookPath+"ad-suggestions", adminOnly, "查找相似广告页", "", nil, 200, "fileVersion 和候选原页码 pages").example(object{"fileVersion": "FILE_VERSION", "pages": []int{47, 48}})
	g.add("PUT "+bookPath+"ad-pages", adminOnly, "更新广告页标记", "", object{"fileVersion": "FILE_VERSION", "previous": []int{}, "pages": []int{2}}, 204, "按原页码升序保存，previous 是旧标记。至少保留一页正文").conflict()
	g = apiGroup{paths, "漫画管理"}
	importBook := g.add("POST libraries/{id}/import", adminOnly, "导入卷册文件", "series name", object{"mode": "copy", "source": "/data/source.cbz", "destinationName": "sample.cbz"}, 201, "服务器文件支持 copy、move、hardlink。直接上传时用 name 指定文件名，最大 2 GiB。返回新卷册")
	importBook["requestBody"].(object)["content"].(object)["application/octet-stream"] = object{"schema": object{"type": "string", "format": "binary"}}
	importBook.conflict()
	g.add("DELETE books/{id}", adminOnly, "从书库移出漫画", "", nil, 204, "保留文件、元数据、封面和阅读进度。后续扫描跳过原书库中的该相对路径，可用原 ID 恢复")
	targets := []object{{"libraryId": "A0000001", "series": "星海"}}
	preview := g.add("POST books/removal-preview", adminOnly, "预览批量移出的卷册和系列", "", object{"books": []string{"BOOK_ID"}, "series": targets}, 200, "books 为卷册 ID，series 为书库和系列名，至少选一项。按整系列在线成员计算，不受筛选或分页限制。同名目录优先于根目录散本。返回去重卷数 count 和待确认的 revision。请求体最大 4 MiB，不写书目")
	preview.example(object{"count": 3, "revision": "REMOVAL_REVISION"})
	remove := g.add("POST books/remove", adminOnly, "批量移出卷册和系列", "", object{"books": []string{"BOOK_ID"}, "series": targets, "revision": "REMOVAL_REVISION"}, 204, "提交与预览相同的选择及必填 revision，最大 4 MiB。整批移出或全部不变。保留原文件、元数据、封面和阅读进度，复扫跳过原路径，可逐卷恢复。成员变化时重新预览")
	remove.conflict()
	for _, op := range []object{preview, remove} {
		op["responses"].(object)["404"] = object{"description": "至少一个卷册或系列不存在或已离线"}
	}
	g.add("GET libraries/{id}/removed", adminOnly, "列出已移出的漫画", "", nil, 200, "按相对路径排序，包含卷册 ID、书库 ID 和原文件路径").example([]object{{"id": "BOOK_ID", "libraryId": "A0000001", "source": "星海/01.cbz"}})
	g.add("POST books/{id}/restore", adminOnly, "恢复已移出的漫画", "", nil, 200, "使用移出列表中的卷册 ID。复扫原目录，返回恢复的卷册，原文件缺失或无法读取时返回 409，仍保持移出状态").conflict()
	const metadataHelp = "title 是漫画名，留空字符串显示不含扩展名的文件名，null 恢复导入或归档标题，缺失时也显示文件名。不会重命名文件。releaseDate 接受有效的 YYYY-MM-DD 日期，空字符串隐藏日期，null 清除覆盖并恢复来源值。"
	g.add("PUT "+bookPath+"metadata", adminOnly, "替换卷册元数据", "", object{"title": nullableString("新标题"), "writer": nullableString("作者"), "releaseDate": nullableString("2026-01-01")}, 200, "返回修改后的卷册。未提供的覆盖字段会被重置。"+metadataHelp)
	g.add("PATCH "+bookPath+"metadata", adminOnly, "修改指定元数据", "", object{"title": nullableString("新标题"), "releaseDate": nullableString("2026-01-01")}, 200, "仅修改传入字段，返回修改后的卷册，字段为 null 可清除覆盖。"+metadataHelp)
	g.add("PATCH "+bookPath+"tags", adminOnly, "增删卷册标签", "", object{"add": []string{"示例"}, "remove": []string{}}, 204, "已应用标签变更。两组均按已安装词典转换别名，先删除再添加，未涉及的标签保留")
	g.add("PUT "+bookPath+"tags", adminOnly, "替换卷册全部标签", "", []string{"示例"}, 204, "已替换，空数组清除标签")
	g = apiGroup{paths, "封面"}
	for _, prefix := range []string{bookPath, "series/"} {
		q, name := "", "卷册"
		if prefix == "series/" {
			q, name = seriesQuery, "系列"
		}
		base := prefix + "cover"
		coverQuery := q
		description := "image/jpeg | 从原文件第 1 页自动生成时，根据双开和展开书衣的连续边缘定位竖版封面，两块取左、一块取该块；无可信边界时普通双开取左半，宽幅保留全图。条漫按裁切前的首张正文判断，若不适合则在前六张正文中依次尝试可解码的竖版页，跳过广告。找不到时保留原构图，手选和上传优先。size=card 沿用相同构图。新生成的封面和书卡与内页缩略图共用颜色处理，保留匹配的 RGB ICC（最多 256 KiB）或转换为 sRGB" + scaledImages
		if prefix == bookPath {
			coverQuery = "page"
			description += "。管理员用 page 预览指定页时保留完整画面，尚在校验的缩略图返回 private, no-store"
		}
		g.add("GET "+base, member, "读取"+name+"封面", coverQuery+" size", nil, 200, description)
		g.add("POST "+base, adminOnly, "上传"+name+"封面", q, upload("application/octet-stream"), 204, "上传图片原始字节，最大 10 MiB")
		g.add("GET "+base+"-candidates", adminOnly, "列出"+name+"候选封面", q, nil, 200, "候选封面数组")
		candidate := base + "-candidates/{candidate}"
		g.add("GET "+candidate, adminOnly, "预览"+name+"候选封面", q, nil, 200, "image/jpeg | 候选图片")
		g.add("PUT "+candidate, adminOnly, "选用"+name+"候选封面", q, nil, 204, "已更换封面")
		g.add("DELETE "+candidate, adminOnly, "删除"+name+"候选封面", q, nil, 204, "已删除候选封面")
	}
	g.add("PUT "+bookPath+"cover", adminOnly, "指定卷册封面页", "exact=true fileVersion", 1, 204, "请求体为原文件页码，不能指定广告页。exact=true 可固定首页；不传 exact 且页码为 1 时清除手选页或上传图的当前选择，恢复自动封面，保留候选图片。提供 fileVersion 时核对书目和磁盘文件，版本变化或无法核实时返回 409").conflict()
	g.add("PUT series/cover", adminOnly, "指定系列封面卷", seriesQuery, object{"bookId": "BOOK_ID"}, 204, "已设置封面卷")
}

func describeImageSearch(g apiGroup) {
	const status = "enabled 表示当前账号至少可读一个开启以图搜漫的书库。libraries 是这些书库按名称排序的名称数组，无可搜书库时为空数组。统计和搜索仅含这些库的在线正文卷册，排除 EPUB。total 为总卷数，indexed 为可搜卷数，failed 为有页面失败的卷数；部分成功的卷同时计入两项。building 表示仍在建立或修复索引。"
	state := object{"enabled": true, "libraries": []string{"漫画"}, "building": true, "indexed": 6, "total": 10, "failed": 0}
	g.add("GET image-search/status", member, "查询以图搜漫进度", "", nil, 200, status).example(state)
	retry := g.add("POST image-search/index", adminOnly, "重试搜图索引失败页", "", nil, 200, "空请求，不传参数、Content-Type 或请求体。只重试已开启书库的失败项，不会开启任何书库。开启请用 PATCH /api/libraries/{id} 设置 imageSearch。返回当前状态。"+status)
	retry.example(state)
	retry["responses"].(object)["503"] = object{"description": "没有开启搜图的书库或索引不可用"}
	retry["responses"].(object)["400"] = object{"description": "请求包含参数、Content-Type 或请求体"}
	search := g.add("POST image-search", member, "以图搜漫：用整页或局部截图查找漫画", "", upload("image/png"), 200, "请求体为单张 PNG、JPEG 或 WebP 的原始字节，Content-Type 与图片格式一致。只查已有索引的正文页，跳过广告。matches 按匹配程度排序，至多 12 卷，每卷只返回最佳命中，page 是从 1 开始的原文件页码。未启用或无命中时返回空数组。搜索不保存截图或修改阅读进度。"+status)
	types := search["requestBody"].(object)["content"].(object)
	types["image/jpeg"], types["image/webp"] = types["image/png"], types["image/png"]
	search.example(object{"enabled": true, "libraries": []string{"漫画"}, "building": false, "indexed": 10, "total": 10, "failed": 0, "matches": []object{{"id": "BOOK_ID", "title": "星海 01", "series": "星海", "page": 12}}})
	errors := search["responses"].(object)
	errors["400"] = object{"description": "图片损坏或无法解码"}
	errors["403"] = object{"description": "跨站请求或搜索期间书库权限已变化"}
	errors["413"] = object{"description": "图片超过 12 MiB、2400 万像素或单边超过 32768 像素"}
	errors["415"] = object{"description": "未提供正确的图片 Content-Type"}
	errors["429"] = object{"description": "已有两张图片正在搜索，请稍后重试"}
	errors["503"] = object{"description": "图片搜索索引暂不可用"}
}

func describePersonal(paths *apiPaths) {
	g := apiGroup{paths, "我的阅读"}
	g.add("GET me/history", member, "分页浏览阅读历史", "page pageSize library", nil, 200, "items 含 book、正文页码 page 和时间 readAt（Unix 毫秒），hasNext 表示还有下一页").example(object{"items": []object{{"book": sampleCard(), "page": 12, "readAt": int64(1767225600000)}}, "hasNext": false})
	g.add("GET me/marks/{kind}", member, "查询收藏与稍后阅读", filterQuery+" type", nil, 200, "items 和 total。收藏默认混排卷册及系列，稍后阅读只支持卷册和标题搜索").example(object{"items": []object{sampleCard()}, "total": 1})
	g.add("PUT me/marks/{kind}", member, "批量收藏或加入稍后阅读", "", object{"books": []string{"BOOK_ID"}}, 204, "所有卷册均可读时加入清单")
	g.add("PUT me/marks/{kind}/{id}", member, "收藏卷册或加入稍后阅读", "", nil, 204, "已加入清单")
	g.add("DELETE me/marks/{kind}/{id}", member, "移出收藏或稍后阅读", "", nil, 204, "已移出清单")
	const target = "id=COLLECTION_ID libraryId series"
	g.add("GET me/series-favorites/item", member, "检查系列或合集收藏", target, nil, 200, "favorite 为布尔值。指定合集 id，或改用 libraryId 和 series").example(object{"favorite": true})
	g.add("PUT me/series-favorites/item", member, "收藏系列或合集", target, nil, 204, "指定合集 id，或改用 libraryId 和 series")
	g.add("DELETE me/series-favorites/item", member, "取消系列或合集收藏", target, nil, 204, "指定合集 id，或改用 libraryId 和 series")
	preferences := object{"direction": "rtl", "scale": "screen", "background": "auto", "layout": "single", "pagedLayout": "single",
		"continuousScale": "width", "pageGap": 0, "sidePadding": 0, "swipe": true, "animate": true}
	g.add("GET me/reader-preferences", member, "读取阅读偏好", "", nil, 200, "阅读方向、布局、缩放、间距、背景及翻页设置。background 默认 auto，跟随网页主题。全屏仅在当前网页生效，不随账号同步。").example(preferences)
	g.add("PUT me/reader-preferences", member, "保存阅读偏好", "", preferences, 204, "已替换账号的阅读偏好，不保存全屏状态。background 可选 auto（跟随主题）、black、gray 或 white。")
	shelfSortPreferences := object{"seriesSort": "name-asc", "volumeSort": "updated-desc"}
	g.add("GET me/shelf-preferences", member, "读取书架排序偏好", "", nil, 200, "返回账号在系列层级和卷册层级最近选择的稳定排序；不同书库和系列共享对应层级的偏好。未选择时 seriesSort 为空、volumeSort 为 series。").example(shelfSortPreferences)
	g.add("PUT me/shelf-preferences", member, "保存书架排序偏好", "", shelfSortPreferences, 204, "替换账号的系列和卷册排序偏好。seriesSort 可为空、name-asc、name-desc、volumes-asc、volumes-desc、read-asc、read-desc、release-asc、release-desc、added-asc、added-desc、updated-asc 或 updated-desc；volumeSort 可为 series、title、title-desc、oldest、newest、read-asc、read-desc、release-asc、release-desc、updated-asc、updated-desc、file-size-asc、file-size-desc、file-name-asc、file-name-desc、pages-asc 或 pages-desc。")
	g.add("POST me/diagnostics", member, "上报慢加载或失败样本", "", object{"kind": "cover", "failed": true}, 204, "已接收诊断数据")
	g = apiGroup{paths, "账号与密钥"}
	g.add("GET docs", public, "浏览 API 文档", "", nil, 200, "text/html | 可搜索的独立文档页面")
	g.add("GET openapi.json", public, "下载 API 文档", "", nil, 200, "OpenAPI 3.0.3 文档，包含全部原生接口。按 Accept-Encoding 返回 gzip 或原文")
	g.add("GET session", public, "查询登录状态", "catalog", nil, 200, "claim 表示能否初始化，已登录时包含 user；catalog=1 时附带 user.avatar（如有，Base64 JPEG）、libraries（同 GET /api/libraries，含 imageSearch）、appVersion（程序版号）、version（书目版本）、workVersion 和账号已完成的现行引导区域 guide（字符串数组，含全局停用标记 skip）")
	avatar := g.add("PUT me/avatar", sessionOnly, "设置本人头像", "", upload("image/jpeg"), 200, "正方形 JPEG，最大 128×128、64 KiB。返回 avatar（重新编码的 Base64 JPEG）")
	avatar["responses"].(object)["413"] = object{"description": "图片超过 64 KiB"}
	g.add("DELETE me/avatar", sessionOnly, "移除本人头像", "", nil, 204, "恢复默认头像")
	g.add("PUT me/guide", sessionOnly, "更新新手引导", "", object{"step": "navigation"}, 204, "标记当前账号已完成的引导区域。仅展示至少两步的引导，跳过或关闭只标记当前区域。step 可选 "+strings.Join(guideSections, "、")+"；传 skip 可全局停用引导，reset 清空记录。")
	for _, action := range [][2]string{{"login", "登录"}, {"claim", "初始化首个管理员"}} {
		route, title := action[0], action[1]
		op := g.add("POST "+route, public, title, "", object{"email": "reader@example.org", "password": "PASSWORD", "remember": false}, 204, "设置 "+sessionCookieName+" 会话 Cookie")
		if route == "login" {
			op["responses"].(object)["401"] = object{"description": "邮箱或密码错误"}
		} else {
			op.conflict()
		}
	}
	g.add("POST logout", sessionOnly, "退出登录", "", nil, 204, "结束当前会话")
	g.add("PUT me/password", member, "修改本人密码", "", object{"current": "OLD_PASSWORD", "replacement": "NEW_PASSWORD"}, 204, "密码已修改，请重新登录")
	g.add("GET me/api-keys", sessionOnly, "列出个人 API 密钥", "", nil, 200, "仅当前账号。createdAt 为创建时间（Unix 秒）。有调用时 recent 按完成时间倒序列出近 90 天内最近 20 次通过密钥认证的请求，包含 at（Unix 毫秒）、route（方法和路由模板）、status（未响应时为 0）及 result（处理结果）。完整历史可在调用记录中查询，重启和撤销后仍可回查").example([]object{{"id": 1, "label": "平板阅读器", "createdAt": 1767225600, "recent": []object{{"keyId": 1, "at": int64(1767225700123), "route": "GET /api/books/{id}/cover", "status": 200, "result": "ok"}}}})
	g.add("GET me/api-keys/calls", sessionOnly, "查询本人密钥调用记录", "keyId before from until", nil, 200, "仅登录会话可查。保留 90 天，含已撤销密钥，按完成时间倒序每页最多 50 条。items 含 keyId、at（Unix 毫秒）、route（方法与模板）、status 和 result。如有下一页，将 next 作为 before 传回并保持筛选条件。").example(object{"items": []object{{"keyId": 1, "at": int64(1767225700123), "route": "GET /api/libraries", "status": 200, "result": "ok"}}})
	g.add("POST me/api-keys", sessionOnly, "创建 API 密钥", "", object{"label": "平板阅读器"}, 201, "id、label、createdAt 和一次性明文 key。名称为 1–128 字节")
	g.add("DELETE me/api-keys/{id}", sessionOnly, "撤销 API 密钥", "", nil, 204, "密钥立即失效，既有调用记录保留至到期")
}

func describeCollections(paths *apiPaths) {
	g := apiGroup{paths, "系列与合集"}
	g.add("GET series/reading", member, "查询目录系列阅读进度", seriesQuery, nil, 200, "completed、total、bookId、page 和封面信息")
	g.add("PUT series/reading", member, "整组标为已读或未读", seriesQuery, true, 204, "true 为已读，false 重置")
	g.add("GET series/metadata", member, "读取目录系列资料", seriesQuery, nil, 200, "简介、语言、题材、阅读方向、别名与外部链接等")
	g.add("PUT series/metadata", adminOnly, "替换目录系列资料", seriesQuery, object{"summary": "简介", "language": "zh", "genres": []string{"冒险"}}, 200, "保存后的完整系列资料")
	g.add("GET series/file", download, "下载整个目录系列", seriesQuery, nil, 200, "application/zip | 按卷序打包的 ZIP")
	g.add("GET work-series", member, "检索自动系列合集", filterQuery, nil, 200, "items 为自动合集摘要，total 为总数").example(object{"items": []object{{"id": "COLLECTION_ID", "name": "星海", "count": 2, "editions": 3, "cover": sampleCard()}}, "total": 1})
	g.add("GET work-series/{id}", member, "自动合集成员与版本", "page pageSize editions", nil, 200, "id、name、tags、editions、items 和 total，默认按版本簇去重").example(object{"id": "COLLECTION_ID", "name": "星海", "tags": []string{"题材:科幻"}, "editions": 2, "items": []object{sampleCard()}, "total": 1})
	g.add("GET manual-series", member, "检索手动合集", filterQuery, nil, 200, "items 为手动合集摘要，total 为总数")
	g.add("GET manual-series/{id}", member, "读取手动合集成员", "page pageSize", nil, 200, "id、name、tags、items 和 total，管理员另有 revision 和 books")
	g.add("POST manual-series", adminOnly, "创建或更新手动合集", "", object{"name": "精选", "books": []string{"BOOK_ID"}}, 200, "返回 id，更新时附带 id 与 revision").conflict()
	g.add("DELETE manual-series/{id}", adminOnly, "删除手动合集", "revision!", nil, 204, "已删除合集").conflict()
	g.add("GET collections", member, "读取目录合集", "id q tag[] excludeTag[]", nil, 200, "可见目录合集数组，可按编号或标签筛选")
	g.add("GET collections/summaries", member, "获取目录合集筛选项", "library series", nil, 200, "编号与名称数组")
	g.add("POST collections", adminOnly, "创建或更新目录合集", "", object{"name": "精选", "series": []object{{"libraryId": "LIBRARY_ID", "series": "系列名称"}}}, 200, "保存后的合集。更新时附带 id 与 revision").conflict()
	g.add("DELETE collections/{id}", adminOnly, "删除目录合集", "revision!", nil, 204, "已删除目录合集").conflict()
	g = apiGroup{paths, "我的书单"}
	g.add("GET readlists", member, "列出自己的书单和他人的公开书单", "available", nil, 200, "数组含 id、name、revision、books（有序卷册编号）、owned（本人创建）、public（站内公开）。仅返回有权阅读的卷册。默认保留本人空书单及管理员本人书单的离线成员，available=true 只列有在线可读成员的书单和对应成员")
	g.add("GET readlists/summaries", member, "获取可见书单摘要", "library series id", nil, 200, "数组含 id、name、revision、owned、public、count 和可选 cover（首本可读卷册编号）。按书库或系列筛选时只统计范围内可读卷册，省略空书单").example([]object{{"id": 1, "name": "周末阅读", "revision": 1, "owned": true, "public": false, "count": 1, "cover": "BOOK_ID"}})
	g.add("GET readlists/{id}/members", member, "分页浏览书单成员", "page!", nil, 200, "按书单顺序每页 24 本。reading 为本人阅读位置，ids 为可见卷册编号，cards 为在线书卡。不可见的书单返回空页")
	g.add("GET readlists/{id}/navigation/{book}", member, "查询书单前后卷", "", nil, 200, "id、name、previous 和 next，跳过无权阅读或离线的卷册")
	g.add("GET readlists/{id}/cbl", member, "导出可读卷册的 ComicRack 书单", "", nil, 200, "application/xml | CBL 文件")
	g.add("POST readlists/cbl-preview", member, "预览 ComicRack 书单导入", "", upload("application/xml"), 200, "上传不超过 1 MiB 的 CBL 文件，返回解析及本人有权阅读的候选卷册")
	save := g.add("POST readlists", member, "创建书单或替换自己的书单内容", "", object{"name": "周末阅读", "books": []string{"BOOK_ID"}, "public": false}, 200, "返回保存后的书单。新建默认仅自己可见，public=true 向本站读者公开，不改变书库权限。更新时附带 id 和 revision，替换名称及全部成员，保持原公开状态。仅创建者可修改，书籍须可读且不重复")
	save["responses"].(object)["404"] = object{"description": "书单不存在或非本人创建"}
	save.conflict()
	g.add("PATCH readlists/{id}", member, "修改自己的书单名称或公开状态", "revision!", object{"name": "周末短篇", "public": true}, 204, "至少提交 name 或 public 之一，未提交的字段保持不变。非本人书单返回 404").conflict()
	g.add("DELETE readlists/{id}", member, "删除自己的书单", "revision!", nil, 204, "保留漫画及阅读进度。非本人书单返回 404").conflict()
	op := g.add("PATCH readlists/{id}/members", member, "修改自己书单的成员与顺序", "", object{"action": "append", "revision": 1, "books": []string{"BOOK_ID"}}, 200, "按选择顺序批量追加，忽略已在书单中的卷册，返回新增数量 added。非本人书单返回 404")
	op["responses"].(object)["204"] = object{"description": "单项操作已保存，book 指定卷册，action 可取 add、remove、up、down，上下移动以相邻可见成员为准"}
	op.conflict()
}

func scanScheduleSchema() object {
	clock := object{"type": "string", "pattern": "^([01][0-9]|2[0-3]):[0-5][0-9]$"}
	weekday := object{"type": "integer", "minimum": 1, "maximum": 7}
	fields := object{
		"minutes":  object{"type": "integer", "minimum": 1, "maximum": 525600},
		"time":     clock,
		"weekdays": object{"type": "array", "items": weekday, "uniqueItems": true, "minItems": 1, "maxItems": 7},
		"day":      object{"type": "integer", "minimum": 1, "maximum": 31},
		"week":     object{"type": "integer", "enum": []int{-1, 1, 2, 3, 4, 5}},
		"weekday":  weekday,
	}
	variant := func(mode string, names ...string) object {
		props := object{"mode": object{"type": "string", "enum": []string{mode}}}
		for _, name := range names {
			props[name] = fields[name]
		}
		return object{"type": "object", "properties": props, "required": append([]string{"mode"}, names...), "additionalProperties": false}
	}
	return object{"oneOf": []object{
		variant("off"), variant("interval", "minutes"), variant("daily", "time"),
		variant("weekly", "time", "weekdays"), variant("monthly", "time", "day"),
		variant("monthly", "time", "week", "weekday"),
	}}
}

func describeAdministration(paths *apiPaths) {
	g := apiGroup{paths, "书库管理"}
	g.add("GET filesystem", adminOnly, "浏览服务器目录", "prefix", nil, 200, "最多返回 50 个匹配目录")
	create := g.add("POST libraries", adminOnly, "创建书库并在后台扫描", "", object{"name": "漫画", "path": "/data/manga", "autoCollections": false, "imageSearch": false}, 201, "书库已登记，返回含 8 位 id 的书库配置，不含服务器路径。首轮全量扫描（kind=full）可能仍在排队或运行。用响应头 X-Scan-Job-Id 的编号查询 GET /api/tasks/status?jobId=编号。漫画分批上架，扫描失败可按库重试，无需重新创建。")
	create["description"] = "name 为唯一的非空名称，path 为服务器上可读取且与其他书库不重叠的绝对目录。autoCollections（整理合集）和 imageSearch（以图搜漫）默认关闭。imageSearch=true 时同一次全量扫描还会为正文页建索引，并在全局缓存上限及磁盘空间允许时保留内页缩略图。"
	create["requestBody"].(object)["content"].(object)["application/json"].(object)["schema"].(object)["required"] = []string{"name", "path"}
	create["responses"].(object)["400"] = object{"description": "请求体无效、书库重名、目录不可读或与已有书库重叠"}
	create["responses"].(object)["500"] = object{"description": "未能登记书库和扫描任务，可用 X-Request-ID 排查"}
	create["responses"].(object)["201"].(object)["headers"] = object{"X-Scan-Job-Id": object{"description": "本库首次全量扫描的任务编号", "schema": object{"type": "integer", "format": "int64", "minimum": 1}}}
	create.responseExample("201", object{"id": "A0000002", "name": "漫画", "primary": false, "autoCollections": false, "imageSearch": false})
	g.add("PATCH libraries/{id}", adminOnly, "修改书库名称、整理合集或以图搜漫", "", object{"name": "漫画", "autoCollections": true, "imageSearch": true}, 200, "返回更新后的书库信息。仅提交需要修改的项。imageSearch 从关闭改为开启会对该库发起全量扫描，随后随扫描更新正文页索引，在缓存容量允许时保留缩略图；关闭即退出搜图并停止该库建索引和内页补齐，保留已有缓存。").conflict()
	g.add("DELETE libraries/{id}", adminOnly, "移除书库", "", nil, 204, "已移除书库及关联记录，保留原文件").conflict()
	schedule := scanScheduleSchema()
	format := "全部书库共用，默认每周日 03:00。mode 为 off（关闭）、interval（minutes 整数 1～525600）、daily（time）、weekly（time 和非空且不重复的 weekdays 数组）或 monthly。monthly 必须传 time，并二选一：day（1～31，短月取月末），或 week（1～5 表示第几个，-1 表示最后一个）和 weekday；第五个不存在时跳过当月。weekday 和 weekdays 的星期编号为 1 周一至 7 周日。time 为服务器本地时间 HH:mm。只传对应模式的字段。"
	current := g.add("GET admin/scan-schedule", adminOnly, "读取全局定时扫描计划", "", nil, 200, format+"private, no-store。")
	current.example(object{"mode": "weekly", "time": "03:00", "weekdays": []int{7}})
	current["responses"].(object)["200"].(object)["content"].(object)["application/json"].(object)["schema"] = schedule
	plan := g.add("PUT admin/scan-schedule", adminOnly, "设置全局定时扫描计划", "", object{"mode": "monthly", "time": "08:05", "week": 2, "weekday": 2}, 204, "已保存。定时增量检查变动路径，无变化跳过。首次、通知不可用或丢失时核对相应书库的文件版本。")
	plan["requestBody"].(object)["content"].(object)["application/json"].(object)["schema"] = schedule
	plan["description"] = format
	plan["responses"].(object)["400"] = object{"description": "扫描计划无效，拒绝旧参数或多余字段"}
	g.add("GET libraries/{id}/offline", adminOnly, "预览离线卷册清理", "", nil, 200, "count 为离线数量，revision 用于确认清理").conflict()
	g.add("POST libraries/{id}/offline", adminOnly, "清理离线卷册记录", "", "REVISION", 200, "请求体为预览返回的 revision 字符串，返回 count").conflict()
	op := g.add("POST library/scan", adminOnly, "发起扫描、元数据刷新或分析", "library directory kind retryFailed", nil, 202, "返回后台任务 id，用 GET /api/tasks/status?jobId=编号 查询进度。默认增量扫描，变动卷自动更新已开启书库的搜图索引。kind=full 全量核对指定书库或全部书库，复用有效索引，补齐缺失卷。普通和全量扫描可能暂缓读取固实 RAR 深处的 ComicInfo.xml。指定单库时可用 kind=metadata 刷新元数据、analysis 重新分析已上架卷册或 deep 深度扫描；这三种操作都会尝试读取延后的资料。书目先发布，正文页处理完成后同一任务结束。retryFailed=true 同时重试范围内的搜图失败项。指定 directory 仅支持增量扫描；目录不存在、无法读取或经过符号链接会使任务失败，不会扩大扫描范围")
	op["responses"].(object)["404"] = object{"description": "书库不存在"}
	op["responses"].(object)["409"] = object{"description": "已有扫描任务，请稍后重试"}
	op = g.add("POST tasks/cancel", adminOnly, "停止指定后台任务", "jobId!", nil, 202, "仅停止该编号的排队或运行任务。已提交的书目及索引保留。当前文件操作可能需要等待，最终状态见 GET /api/tasks/status。后续定时和启动扫描不受影响。")
	delete(op["responses"].(object)["202"].(object), "content")
	op["responses"].(object)["409"] = object{"description": "任务不存在或已结束"}
	op = g.add("GET tasks", adminOnly, "查询后台任务", "page before", nil, 200, "按 id 降序返回任务数组，默认最近 50 条。按 Accept-Encoding 返回 gzip 或原文。用 before 接续读取时不含该编号，也可用 page 按页查询。两者同时传入返回 400。超出范围返回空数组。响应头 X-Total-Count 给出全部任务条数。单库任务含 libraryId，指定子目录时含 directory。state 为 running、done、warning、failed、canceled（主动停止）或 interrupted（服务中断）。warning 表示存在异常，查看 report.errors。kind 省略表示增量扫描，full 为全量扫描，deep 为深度扫描，metadata 为刷新元数据，analysis 为重新分析。progress.phase=waitingScan 等待目录扫描，waitingPages 等待正文处理；imageIndex 是扫描中的以图搜漫阶段，processed/total 为已处理卷数/待处理卷数，pages 为已尝试读取页数。分批上架时，progress.discovered 为已发现的候选卷数，published 为已上架卷数，零值省略。report.books、opened 保留书目数量和实际解析的归档数，indexed 和 pages 为本次处理的搜图卷数和成功索引页数，零值省略。")
	op["responses"].(object)["200"].(object)["headers"] = object{"X-Total-Count": object{"description": "任务总数", "schema": object{"type": "integer", "minimum": 0}}}
	op.example([]object{{"id": 3, "libraryId": "A0000001", "libraryName": "漫画", "directory": "作者/星海", "state": "done", "started": int64(1800000000000), "finished": int64(1800000000150), "report": object{"directories": 1, "books": 2, "opened": 1, "errors": []string{}}}})
	op = g.add("GET tasks/status", adminOnly, "查询单个任务进度", "jobId", nil, 200, "省略编号返回最新任务及 activeLibraries（当前书库编号到 true 的映射，用于更新历史任务的移除标记）。此时 running 按运行中任务编号返回进度（尚无进度为 null），scanRunning 表示目录扫描或维护名额被占用，只有正文处理时为 false。running 同时包括等待或处理正文的扫描。state、kind 和 progress 与任务列表一致。结束后 books 为书库册数，opened 为打开的归档数，unindexed 为其中此前未索引的数量。要查看具体异常请读取任务列表。private, no-store")
	op["responses"].(object)["204"] = object{"description": "没有任务或指定的任务不存在"}
	op.example(object{"id": 3, "kind": "full", "state": "running", "progress": object{"phase": "archives", "processed": 3, "total": 8, "discovered": 8, "published": 1}, "books": 0, "opened": 0, "unindexed": 0})
	g.add("GET admin/overview", adminOnly, "获取服务器概览", "", nil, 200, "书库数（含空库）、在线卷册数、目录系列数、原始页数、文件总字节数和账号数（含停用）。支持管理员 API 密钥。").example(object{"libraries": 2, "books": 100, "series": 8, "pages": 3200, "bytes": 987654321, "users": 3})
	check := g.add("GET admin/update", adminSession, "检查程序更新", "refresh=1 progress", nil, 200, "progress=1 只返回运行版 current、更新方式 mode（manual 手动、source 源码或 compose 镜像）、状态 state 和可选的目标版 target，不访问 GitHub。状态为 idle（空闲）、running（准备）、verifying（验证中）、rolling_back（恢复中）、succeeded（成功）、failed（未切换）、rolled_back（已恢复）或 recovery_failed（需人工处理）。普通检查另返回最新正式版 latest、是否有新版 available、所有比当前版新的正式版 releases，按版本降序，每项含 version 和发行说明 notes（可能为空）。无新版返回 []。成功缓存 6 小时，失败 1 分钟；refresh=1 立即检查。private, no-store。")
	check.example(object{"current": "1.6.0", "latest": "1.7.0", "available": true, "mode": "source", "state": "idle",
		"releases": []object{
			{"version": "1.7.0", "notes": "### 新增\n\n- 点击版本号检查更新。"},
			{"version": "1.6.1", "notes": "### 性能优化\n\n- 大幅 JPEG 漫画生成封面更快。"},
		}})
	start := g.add("POST admin/update", adminSession, "启动程序更新", "", object{"version": "1.7.0"}, 202, "已受理，响应体为空。轮询 GET /api/admin/update?progress=1，等待 succeeded 并核对 target、current 和 /version；rolled_back 表示已恢复旧版和主库。")
	start["description"] = "使用 application/json，只传二次确认的最新正式版 version（X.Y.Z）。核对 GitHub 后交给独立更新服务。停服保存主库快照并切换源码或镜像；如新版启动验收失败，会尝试恢复旧程序和主库。"
	delete(start["responses"].(object)["202"].(object), "content")
	start["responses"].(object)["409"] = object{"description": "未启用在线更新、已有更新进行中，或确认的版本不再是可升级的最新正式版"}
	for _, operation := range []object{check, start} {
		operation["responses"].(object)["503"] = object{"description": "服务正在重启验收或恢复，稍后再查询状态"}
	}
	check["responses"].(object)["502"] = object{"description": "无法完整核对 GitHub 正式版本列表"}
	start["responses"].(object)["502"] = object{"description": "无法核对 GitHub 正式版或未能确认更新服务受理，请先查询进度"}
	previewStorage := object{"limitMiB": int64(4096), "availableBytes": nullableInt64(8 << 30), "state": "ready"}
	dashboard := g.add("GET admin/dashboard", adminOnly, "查看服务器看板", "window from until", nil, 200,
		"管理员快照，private, no-store。时间戳为 Unix 毫秒，容量除 limitMiB 外均为字节。libraries 含服务端目录 path 及已发布的卷册、目录系列、原始页数和文件大小。cache 含磁盘图片库大小、预热状态与 previewStorage（内页缩略图容量和写入状态，同 GET /api/admin/image-cache）。tasks 至多 50 项，正在处理正文的扫描置顶，其余按最近任务排列，指定子目录时含 directory，issues 是报错条数，运行中可带 progress，跨库扫描按当前书库显示进度。扫描的 kind 和 progress 同 GET /api/tasks。"+
			"process 含运行秒数、Go 堆对象、协程数和近 5 分钟的 10 秒采样。单核 CPU 为 100%，缺失指标省略。memory 对应最新样本，source 为 smaps 时返回匿名、可执行文件和其他映射，合计为该样本的 RSS。smaps_rollup 仅给总量，statm 为近似总量，unavailable 表示无数据。"+
			"indexes 是书目、标签和推荐索引的估算大小。memoryCache 含封面与阅读图片的缓冲区容量和空闲归档索引的估算大小。两者用于估算 Go 堆占比，不能与 RSS 相加。"+
			"traffic 从 minutes 首项 started 统计至 ended，接口汇总保留 90 天。bucketMinutes 为每段分钟数，30m 按分钟，24h 或指定范围按小时。from 和 until 需对齐整分钟。时间筛选只影响接口概况。routes 仅含匹配模板的 API 与阅读协议请求，排除看板和独立文档页。含失败、拒绝、取消、慢请求（≥500 ms）、写出正文字节及鉴权到处理器返回的平均和最长耗时（毫秒）。HEAD 归入对应 GET，正文为 0。"+
			"平均、最长和慢请求包含取消。p95Ms、p99Ms 为 latencySamples 次未取消请求的分桶估计（毫秒），无样本时为 0。canceledSamples 是有分类记录的取消次数，其中 slowCanceled 次达到慢请求阈值。升级前的记录只计入原指标。")
	dashboard.example(object{
		"updated":     int64(1800000020000),
		"libraries":   []object{{"id": "A0000001", "name": "漫画", "path": "/data/manga", "books": 8, "series": 2, "pages": 960, "bytes": int64(900000000)}},
		"cache":       object{"fileBytes": int64(3276800), "previewStorage": previewStorage, "warm": object{"running": false, "total": 8, "checked": 8, "ready": 8, "failed": 0}},
		"tasks":       []object{{"id": 3, "kind": "deep", "libraryId": "A0000001", "libraryName": "漫画", "state": "running", "started": int64(1800000019000), "finished": int64(0), "issues": 0, "progress": object{"phase": "archives", "libraryName": "漫画", "processed": 3, "total": 8}}},
		"indexes":     object{"catalogBytes": int64(65536), "tagBytes": int64(16384), "recommendationBytes": int64(131072)},
		"memoryCache": object{"cardBytes": int64(10240), "pageBytes": int64(131072), "archiveBytes": int64(32768)},
		"process": object{
			"uptimeSeconds": int64(20), "heapBytes": int64(4194304), "goroutines": 32,
			"memory":  object{"source": "smaps", "anonymousBytes": int64(8388608), "executableBytes": int64(5242880), "mappedBytes": int64(3145728)},
			"samples": []object{{"at": int64(1800000020000), "cpuPercent": 12.5, "rssBytes": int64(16777216)}},
		},
		"traffic": object{"bucketMinutes": 1, "ended": int64(1800000020000), "minutes": []object{{"started": int64(1800000000000), "count": 2, "failed": 0}}, "routes": []object{{"route": "GET /api/books", "count": 2, "failed": 0, "rejected": 0, "canceled": 0, "slow": 0, "bytes": int64(8152), "avgMs": 3.5, "maxMs": 4.2, "latencySamples": 2, "p95Ms": 4.2, "p99Ms": 4.2, "canceledSamples": 0, "slowCanceled": 0}}},
	})
	limits := object{"scan": 8, "background": 4, "transcodes": 8, "previews": 8}
	concurrency := object{"threads": 16, "automatic": true, "defaults": limits, "limits": limits,
		"effective": object{"scan": 4, "background": 2, "transcodes": 8, "previews": 8}, "backgroundReads": 2,
		"maximum": object{"scan": 16, "background": 16, "transcodes": 16, "previews": 16}}
	description := "threads 为可用逻辑线程数，defaults 为默认上限，limits 为设定上限，maximum 为可调上限，effective 为当前派发上限，backgroundReads 为当前后台读取上限（阅读期间收至 1）。" +
		"automatic 为自动调节：按实际文件响应时间调整目录扫描 scan 和后台图片处理 background，不影响阅读转码 transcodes 和预览加载 previews。扫描持续等待小块读取时，会在归档之间短暂让出磁盘，即使后台读取上限已为 1。未保存过设置时默认开启，旧设置保留固定模式。" +
		"后台图片处理默认上限为四分之一线程，扫描归档、补录摘要、搜图索引、内页补齐、封面预热和作品比对共用该后台读取额度。其余三项默认上限为一半线程，均向上取整。范围 1 至 threads，scan 最高 16。"
	g.add("GET admin/concurrency", adminOnly, "读取并发设置", "", nil, 200, description).example(concurrency)
	settings := object{"automatic": true, "scan": 8, "background": 4, "transcodes": 8, "previews": 8}
	g.add("PUT admin/concurrency", adminOnly, "调整并发上限", "", settings, 200, description+"四项并发数必填，automatic 可选，省略为固定模式。保存后对新任务和下一批扫描生效，不中断在途任务。").example(concurrency)
	cache := g.add("GET admin/image-cache", adminOnly, "查询图片缓存使用情况", "", nil, 200,
		"全库统计，private, no-store。covers（封面与书卡）、previews（内页缩略图）、reading（阅读转码）分别返回 count、bytes、hits 和 misses；fileBytes 是图片缓存的磁盘占用，不含搜图索引。"+
			"previewStorage.limitMiB 为所有书库共用的内页缩略图上限（MiB，0 不限），已用量为 previews.bytes。availableBytes 为图片库所在文件系统可用字节数，无法获取时为 null。state 为 ready（可写）、limit（达到上限）、lowSpace（可用空间不足）、writeFull（写入时磁盘或配额已满）或 unavailable（无法确认可用空间）。暂停新增时仍可读取已有缓存。"+
			"warm 为封面预热状态。previewWarm 中 enabled 表示至少一个书库已启用以图搜漫，running 表示正在补齐内页，total、checked、failed 分别为总卷数、已检查卷数和失败卷数，lowSpace 表示本次补齐因缓存容量或存储空间受限停止。")
	cache.example(object{
		"fileBytes":      int64(8388608),
		"previewStorage": previewStorage,
		"covers":         object{"count": 10, "bytes": int64(1048576), "hits": 6, "misses": 2},
		"previews":       object{"count": 90, "bytes": int64(4194304), "hits": 4, "misses": 0},
		"reading":        object{"count": 0, "bytes": int64(0), "hits": 0, "misses": 0},
		"warm":           object{"running": false, "total": 10, "checked": 10, "ready": 8, "failed": 0},
		"previewWarm":    object{"enabled": true, "lowSpace": false, "running": true, "total": 10, "checked": 4, "failed": 0},
	})
	setLimit := g.add("PUT admin/image-cache", adminOnly, "设置内页缩略图缓存上限", "", object{"limitMiB": int64(4096)}, 204, "已保存，响应体为空。降低上限只暂停超出额度的新写入，不删除已有缩略图，不触发扫描。")
	setLimit["description"] = "不传查询参数。请求体最多 256 字节，只传一个 limitMiB 整数，单位 MiB，范围 0～1073741824。默认 0 不限容量，仍需预留 1 GiB 磁盘空间。所有书库的阅读、选页、预热、作品比对和搜图共用此额度。封面、书卡和省流图不计入。"
	setLimit["requestBody"].(object)["content"].(object)["application/json"].(object)["schema"] = object{
		"type": "object", "required": []string{"limitMiB"}, "additionalProperties": false,
		"properties": object{"limitMiB": object{"type": "integer", "format": "int64", "minimum": 0, "maximum": reader.MaxPreviewLimitMiB}},
	}
	setLimit["responses"].(object)["400"] = object{"description": "limitMiB 缺失、重复、非整数或超出范围，或传入其他字段、查询参数或多余内容"}
	clearCache := g.add("POST admin/image-cache/clear", adminOnly, "清理图片缓存", "", object{"kind": "previews", "library": "LIBRARY_ID"}, 204, "kind 可取 covers、previews、reading 或 all。省略 library 操作全部书库。previews 和 all 会清理搜图建库保留的缩略图，不删除搜索索引。")
	clearCache["responses"].(object)["404"] = object{"description": "书库不存在"}
	warm := g.add("POST admin/image-cache/warm", adminOnly, "预热封面或补齐内页", "", object{"kind": "previews", "library": "LIBRARY_ID"}, 204, "已加入队列。省略 kind 预热封面，{} 即预热全部封面。kind=previews 只为已开启以图搜漫的书库补齐缺失的正文缩略图。省略 library 时覆盖全部已开启书库，指定未开启的书库返回 409。补齐会读取原文件，受全局内页缩略图缓存上限和可用空间约束。")
	warm["responses"].(object)["404"] = object{"description": "书库不存在"}
	warm["responses"].(object)["409"] = object{"description": "以图搜漫未启用或内页补齐任务忙"}
	g = apiGroup{paths, "读者管理"}
	created := g.add("POST users", adminOnly, "创建读者账号", "", object{"email": "reader@example.org", "password": "PASSWORD"}, 201, "仅创建普通读者。返回用户 id，用于查询账号、修改权限或删除读者。密码为 8–72 字节")
	created.responseExample("201", object{"id": 2})
	g.add("GET readers/{user}", adminOnly, "查询单个读者及权限", "", nil, 200, "返回邮箱、头像（可选 avatar，Base64 JPEG）、下载权限和书库访问权限，disabled 为 true 表示已停用。管理员及不存在的账号返回 404").example(object{"id": 2, "email": "reader@example.org", "admin": false, "download": true, "permissions": object{"A0000001": true}})
	g.add("GET readers", adminOnly, "列出读者及权限", "", nil, 200, "读者信息数组，avatar 为可选 Base64 JPEG。disabled 为 true 表示已停用，省略时为启用")
	g.add("PUT readers/{user}/disabled", adminOnly, "停用或启用读者", "", true, 204, "true 停用，立即注销会话，禁止登录及 API 密钥认证；false 恢复登录与密钥，保留权限和阅读记录。管理员或不存在的读者返回 404")
	g.add("DELETE readers/{user}", adminOnly, "删除读者", "", nil, 204, "永久删除账号、会话、密钥、权限、进度、阅读偏好、收藏、稍后阅读和该账号创建的全部书单（含公开书单）。设备调用审计仍按原期限保留。管理员或不存在的读者返回 404")
	g.add("PUT readers/{user}/download", adminOnly, "设置读者下载权限", "", true, 204, "true 允许下载，false 禁止下载")
	permissions := g.add("PATCH readers/{user}/libraries", adminOnly, "原子更新读者书库权限", "", object{"A0000001": true, "B0000002": false}, 204, "请求体为书库 ID 到布尔值的增量映射，true 允许访问，false 禁止访问；未指定的书库不变，空对象不修改。仅可修改读者，任一库号无效或保存失败时全部回滚；全选需明确列出当前库号，不自动授权未来书库")
	permissions["requestBody"].(object)["content"].(object)["application/json"].(object)["schema"] = object{"type": "object", "additionalProperties": object{"type": "boolean"}}
	g.add("PUT readers/{user}/password", adminOnly, "重置读者密码", "", object{"replacement": "NEW_PASSWORD"}, 204, "已重置密码").conflict()
}
