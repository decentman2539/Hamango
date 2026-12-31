package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	obs "hamango/internal/observability"
)

type specContent struct{ plain, compressed []byte }

// Generated once, independent of the host, credentials and catalog contents.
// The browser searches this same contract locally.
var nativeSpec = sync.OnceValue(func() specContent {
	paths := &apiPaths{routes: make(map[string]map[string]object)}
	describeCatalog(paths)
	describePersonal(paths)
	describeCollections(paths)
	describeAdministration(paths)
	doc := object{
		"openapi": "3.0.3",
		"info":    object{"title": "Hamango API", "version": "1.9.0", "description": "原生接口。分页从 1 开始，书卡列表默认每页 24 条，支持 pageSize 的接口可按需调整；正文列表每页 24 条。读取范围由当前账号决定。多值筛选重复传参。"},
		"components": object{"securitySchemes": object{
			"apiKey":  object{"type": "apiKey", "in": "header", "name": "X-API-Key"},
			"session": object{"type": "apiKey", "in": "cookie", "name": sessionCookieName},
		}},
		"security": []object{{"apiKey": []string{}}, {"session": []string{}}},
		"paths":    paths.routes,
	}
	data, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	data = append(data, '\n')
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := z.Write(data); err != nil {
		panic(err)
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return specContent{data, buf.Bytes()}
})

func serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	defer func() { obs.Note(r.Context(), obs.Elapsed("json_ms", started)) }()
	useGzip, ok := negotiateJSON(w, r, true)
	if !ok {
		return
	}
	jsonHeaders(w, useGzip)
	spec := nativeSpec()
	body := spec.plain
	if useGzip {
		body = spec.compressed
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

type object map[string]any

func (op object) conflict() {
	op["responses"].(object)["409"] = object{"description": "资源已变化或当前状态冲突，请重新查询"}
}

type apiPaths struct {
	routes map[string]map[string]object
	order  int
}

func (op object) example(value any) {
	op.responseExample("200", value)
}

func (op object) responseExample(status string, value any) {
	response := op["responses"].(object)[status].(object)
	response["content"] = object{"application/json": object{"example": value, "schema": exampleSchema(value)}}
}

const (
	public       = "公开"
	sessionOnly  = "仅登录会话"
	member       = "读者"
	adminOnly    = "管理员"
	adminSession = "管理员登录会话"
	download     = "下载权限"
)

type apiGroup struct {
	paths *apiPaths
	name  string
}

type parameter struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
	Schema      object `json:"schema"`
	Example     any    `json:"example,omitempty"`
}

func pathParam(path, name string) parameter {
	p := parameter{Name: name, In: "path", Required: true, Schema: object{"type": "string"}}
	switch name {
	case "kind":
		if strings.Contains(path, "/marks/") {
			p.Description = "favorite 收藏，later 稍后阅读"
			p.Example = "favorite"
			p.Schema["enum"] = []string{"favorite", "later"}
		} else {
			p.Description = "collections 目录合集，readlists 可见书单"
			p.Example = "collections"
			p.Schema["enum"] = []string{"collections", "readlists"}
		}
	case "user":
		p.Description = "读者编号"
	case "candidate":
		p.Description = "候选封面编号"
	case "library":
		p.Description = "8 位书库标识"
	case "book":
		p.Description = "卷册 ID"
	case "page", "first", "second":
		p.Description = "从 1 开始的原文件页码"
		p.Example = 1
		p.Schema = object{"type": "integer", "minimum": 1}
	case "id":
		switch {
		case strings.HasPrefix(path, "/api/libraries/"):
			p.Description = "8 位书库标识"
		case strings.HasPrefix(path, "/api/me/api-keys/"):
			p.Description = "当前账号的密钥编号"
		case strings.HasPrefix(path, "/api/books/"), strings.Contains(path, "/marks/"):
			p.Description = "卷册 ID，可从 GET /api/books 获取"
		case strings.HasPrefix(path, "/api/readlists/"):
			p.Description = "可见书单编号"
		default:
			p.Description = "合集 ID，取自对应合集列表"
		}
	}
	if name == "user" || name == "candidate" || name == "id" && (strings.HasPrefix(path, "/api/readlists/") || strings.HasPrefix(path, "/api/collections/") || strings.HasPrefix(path, "/api/me/api-keys/")) {
		p.Schema = object{"type": "integer", "format": "int64", "minimum": 1}
	}
	return p
}

var queryDescriptions = map[string]string{
	"refresh":     "1 立即重新检查正式版，不传使用缓存。不可重复或与 progress 同时传入",
	"progress":    "1 只查询本地更新状态，不访问 GitHub。不可重复或与 refresh 同时传入",
	"exact":       "true 固定原页，选第 1 页时不裁切、不自动顺延。默认 false",
	"fileVersion": "可传卷册详情返回的文件版本，已变化则返回 409",
	"v":           "卷册详情返回的文件版本，必须与当前文件一致",
	"pages":       "用逗号分隔 1～64 个严格递增的原文件页码，从 1 开始，不可重复或越界。省略则返回全卷",
	"other":       "另一本可读卷册的 ID，须与路径中的卷册不同",
	"reader":      "1 附加条漫尺寸识别结果 webtoon",
	"pageSize":    "每页条数，1–" + strconv.Itoa(maxGridSize) + "，默认 " + strconv.Itoa(defaultGridSize) + "。连续翻页时保持此值一致",
	"keyId":       "本人的密钥编号，可查询已撤销的密钥，默认全部", "before": "上一页返回的 next，读取更早的记录",
	"jobId": "扫描任务编号（正整数）",
	"from":  "起始 Unix 毫秒，含该时刻。须与 until 一起使用，最多 25 小时", "until": "结束 Unix 毫秒，不含该时刻。须与 from 一起使用",
	"window":    "30m 最近 30 个自然分钟，24h 最近 24 个自然小时，含当前时段。默认 30m，与 from、until 互斥",
	"source":    "须同时指定一个 library。按库内相对文件路径精确匹配，区分大小写，含扩展名，如 星海/01.cbz。用 / 分隔，不含空段、点路径段、反斜杠或盘符。可重复传入最多 24 条，取并集，再与其他筛选取交集",
	"directory": "须同时指定一个 library，仅普通扫描可用。递归扫描一个相对子目录，如 作者/星海。用 / 分隔，不含空段、点路径段、反斜杠或盘符。省略时扫描整个所选范围",
	"library":   "8 位书库标识，省略时使用可见书库", "series": "目录系列名称", "page": "分页页码，从 1 开始，默认每页 24 条", "q": "标题或名称片段", "tag": "包含标签，多个标签取交集", "excludeTag": "排除标签，与包含标签合计最多 64 个",
	"genre": "题材", "releaseYear": "发行年份", "ageRating": "年龄分级", "language": "语言", "publisher": "出版社", "seriesStatus": "系列出版状态", "format": "文件格式，如 zip、pdf、epub", "writer": "作者", "creator": "创作者，格式为 角色:姓名", "state": "阅读状态 unread、reading、read", "complete": "是否收齐，true 或 false", "sort": "排序，如 title、newest、file-size-desc", "collection": "目录合集编号", "readList": "可见书单编号", "excludeList": "排除指定可见书单内的卷册，传入书单编号", "expand": "metadata 附带当页完整元数据与标签", "mixed": "true 混排散本", "initial": "首字母 A–Z 或 #",
	"order": "popular 按热度排序", "after": "上一页返回的游标", "id": "资源编号", "limit": "返回 1–24 本，默认 8 本", "overview": "1 附加进度、收藏、稍后阅读和下载权限", "size": "card 返回小封面", "thumbnail": "1 返回整页缩略图；strip 为长图按阅读顺序拼合 2～4 段取景，普通页完整显示，预热也可指定。EPUB 除外", "convert": "png 转换为 PNG", "quality": "ZIP/CBZ 可选 save（省流）或 large（只优化大图），省略为原图。仅优化适用的静态 JPEG 和 PNG，无法安全转换或节省不足时返回原图", "warm": "1 预热附近缩略图，返回 204",
	"location": "true 使用 {page, block} 位置对象", "recorded": "true 未读返回 0", "type": "book 卷册或 series 系列，仅收藏可用", "libraryId": "与 series 一起指定目录系列", "editions": "all 包含同一作品的所有版本", "revision": "当前版本号，冲突时重新获取", "available": "true 仅返回可用书单", "prefix": "服务器目录前缀", "group": "重复组标识", "retryFailed": "true 重试失败项", "kind": "默认增量扫描，full 全量扫描；deep 深度扫描、metadata 元数据、analysis 分析需要指定书库", "name": "上传文件名，含扩展名", "catalog": "1 同时返回书库和版本",
}

// Query declarations use ! for required values and [] for repeated keys.
// Examples are literals from the contract, never values from an account.
func queryParam(token string) parameter {
	raw, example, _ := strings.Cut(token, "=")
	raw, required := strings.CutSuffix(raw, "!")
	name, repeated := strings.CutSuffix(raw, "[]")
	schema := object{"type": "string"}
	switch name {
	case "refresh", "progress":
		schema["enum"] = []string{"1"}
	case "keyId", "jobId", "before", "from", "until":
		schema = object{"type": "integer", "format": "int64", "minimum": 1}
	case "window":
		schema = object{"type": "string", "enum": []string{"30m", "24h"}, "default": "30m"}
	case "pageSize":
		schema = object{"type": "integer", "minimum": 1, "maximum": maxGridSize, "default": defaultGridSize}
	case "page", "limit", "revision", "readList", "collection", "excludeList":
		schema = object{"type": "integer", "minimum": 1}
	case "exact", "location", "recorded", "mixed", "available", "complete", "retryFailed":
		schema = object{"type": "boolean"}
	}
	if repeated {
		schema = object{"type": "array", "items": schema}
		if name == "source" {
			schema["maxItems"] = maxSourceFilters
		}
	}
	p := parameter{Name: name, In: "query", Required: required, Description: queryDescriptions[name], Schema: schema}
	if example != "" {
		p.Example = example
	}
	return p
}

func (g apiGroup) add(route, access, title, query string, body any, status int, result string) object {
	method, path, _ := strings.Cut(route, " ")
	path = "/api/" + path
	if g.paths.routes[path] == nil {
		g.paths.routes[path] = map[string]object{}
	}
	params := []parameter{}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, "{") {
			params = append(params, pathParam(path, strings.Trim(part, "{}")))
		}
	}
	for _, param := range strings.Fields(query) {
		p := queryParam(param)
		if p.Name == "page" && strings.HasSuffix(path, "/cover") {
			p.Description = "预览指定原文件页的完整缩略图，仅管理员可用"
		}
		if p.Name == "page" && path == "/api/tasks" {
			p.Description = "任务页码，默认 1，每页 50 条，与 before 互斥"
		}
		if p.Name == "before" && path == "/api/tasks" {
			p.Description = "上一批末条任务的 id，只返回更早的记录，与 page 互斥"
		}
		if p.Name == "id" && (path == "/api/collections" || path == "/api/readlists/summaries") {
			p.Schema = object{"type": "integer", "format": "int64", "minimum": 1}
		}
		params = append(params, p)
	}
	responses := object{}
	g.paths.order++
	op := object{"x-order": g.paths.order, "summary": title, "tags": []string{g.name}, "x-access": access, "parameters": params, "responses": responses}
	switch access {
	case public:
		op["security"] = []object{}
	case sessionOnly, adminSession:
		op["security"] = []object{{"session": []string{}}}
	}
	if body != nil {
		content := object{}
		if binary, ok := body.(upload); ok {
			content[string(binary)] = object{"schema": object{"type": "string", "format": "binary"}}
		} else {
			content["application/json"] = object{"example": body, "schema": exampleSchema(body)}
		}
		op["requestBody"] = object{"required": true, "content": content}
	}
	if len(params) > 0 || body != nil {
		responses["400"] = object{"description": "参数或请求体无效"}
	}
	if access != public {
		responses["401"] = object{"description": "未登录或凭证失效"}
	}
	if access == adminOnly || access == adminSession || access == download {
		responses["403"] = object{"description": "权限不足"}
	}
	if strings.Contains(path, "{") {
		responses["404"] = object{"description": "资源不存在或不可见"}
	}
	switch route {
	case "GET tasks", "GET admin/dashboard", "GET openapi.json", "GET libraries/{id}/removed",
		"GET admin/concurrency", "PUT admin/concurrency", "GET admin/scan-schedule", "GET books/{id}/similarity":
		responses["406"] = object{"description": "不接受 gzip 或 identity 编码"}
	}
	if method == "GET" && (path == "/api/books" || path == "/api/series" || strings.HasSuffix(path, "/pages/{page}")) {
		responses["304"] = object{"description": "If-None-Match 命中，可复用本地缓存"}
	}
	responses["500"] = object{"description": "服务处理失败，可用 X-Request-ID 排查"}
	response := object{"description": result}
	if status != 204 {
		media := "application/json"
		schema := object{}
		if kind, description, ok := strings.Cut(result, " | "); ok {
			media = kind
			response["description"] = description
			schema = object{"type": "string", "format": "binary"}
		}
		response["content"] = object{media: object{"schema": schema}}
	}
	responses[strconv.Itoa(status)] = response
	g.paths.routes[path][strings.ToLower(method)] = op
	return op
}

type upload string
type nullableString string
type nullableInt64 int64

func exampleSchema(value any) object {
	switch v := value.(type) {
	case nullableString:
		return object{"type": "string", "nullable": true}
	case nullableInt64:
		return object{"type": "integer", "format": "int64", "nullable": true}
	case object:
		props := object{}
		for name, field := range v {
			props[name] = exampleSchema(field)
		}
		return object{"type": "object", "properties": props}
	case []string:
		return object{"type": "array", "items": object{"type": "string"}}
	case []int:
		return object{"type": "array", "items": object{"type": "integer"}}
	case []object:
		if len(v) == 0 {
			return object{"type": "array", "items": object{"type": "object"}}
		}
		return object{"type": "array", "items": exampleSchema(v[0])}
	case int64:
		return object{"type": "integer", "format": "int64"}
	case int:
		return object{"type": "integer"}
	case float64:
		return object{"type": "number"}
	case bool:
		return object{"type": "boolean"}
	default:
		return object{"type": "string"}
	}
}
