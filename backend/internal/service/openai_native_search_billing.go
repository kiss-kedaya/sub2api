package service

import (
	"strings"
	"unsafe"
	"weak"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// 内置检索工具（web_search / web_search_preview / x_search / tool_search）的按次
// 计费口径（issue #491）。
//
// 历史实现把“统计次数”和“写入计费结果”都锁死在 Grok 账号上，导致 OpenAI /
// Anthropic / DeepSeek 等通道虽然同样在上游调用内置检索，SearchCount 却恒为 0，
// 整批按次费用漏收。这里把判定收敛成一个与平台无关的口径：
//
//  1. 上游确实执行了内置检索工具（Responses output 里的 *_search_call，或
//     function_call / custom_tool_call 且名字是检索工具名）；
//  2. 该名字不是客户端自己声明的函数工具——function_call 表示“模型要求客户端
//     调用这个函数”，网关既没有执行也没有向上游付费，绝不能按内置工具收费。
const (
	openAINativeSearchSkipFunctionToolsContextKey = "openai_native_search_skip_function_tools"
	openAINativeSearchSkipFunctionToolsBodyKey    = "openai_native_search_skip_function_tools_body"
)

// openAINativeSearchBillingApplies 报告本次请求是否把上游 Responses/Messages
// 回包里的内置检索条目写进按次计费的 SearchCount。
//
// DeepSeek 自 2026-11-18 起模型内置联网搜索/网页阅读（Responses web_search_call /
// Anthropic server_tool_use）不再单独按次收费，仅按回传上下文 Token 计费；
// 只有独立 /v1/tools/{search,fetch} 与网关代跑的 forwardDeepSeekHostedSearch
// （显式标记 FixedToolBilling=true）才产生按次工具费。因此 DeepSeek 账号
// 不参与被动检索次数计费。
func openAINativeSearchBillingApplies(account *Account) bool {
	return account != nil && account.Platform != PlatformDeepseek
}

// anthropicNativeSearchCount 返回 Anthropic /v1/messages 路径应纳入按次计费的
// 内置检索次数。DeepSeek 原生 /v1/messages（含 /anthropic）内置搜索/阅读网页
// 不单独收工具费，故归零；Claude 等仍按上游上报的 web_search_requests 计费。
func anthropicNativeSearchCount(account *Account, webSearchRequests int) int {
	if webSearchRequests <= 0 || (account != nil && account.Platform == PlatformDeepseek) {
		return 0
	}
	return webSearchRequests
}

// isDeepSeekUnbilledNativeSearch 报告本次 DeepSeek 请求携带的 SearchCount/FetchCount
// 是否来自模型原生内置工具（而非网关实际调用 /v1/tools/{search,fetch} 并显式打标
// FixedToolBilling=true 的按次收费调用）。
func isDeepSeekUnbilledNativeSearch(account *Account, group *Group, fixedToolBilling bool) bool {
	if fixedToolBilling {
		return false
	}
	return (account != nil && account.Platform == PlatformDeepseek) ||
		(group != nil && group.Platform == PlatformDeepseek)
}

type openAINativeSearchBodyIdentity struct {
	ptr    weak.Pointer[byte]
	length int
}

func makeOpenAINativeSearchBodyIdentity(body []byte) openAINativeSearchBodyIdentity {
	if len(body) == 0 {
		return openAINativeSearchBodyIdentity{}
	}
	return openAINativeSearchBodyIdentity{
		ptr:    weak.Make(unsafe.SliceData(body)),
		length: len(body),
	}
}

func (id openAINativeSearchBodyIdentity) matches(body []byte) bool {
	if id.length != len(body) {
		return false
	}
	if id.length == 0 {
		return true
	}
	return id.ptr.Value() == unsafe.SliceData(body)
}

// rememberOpenAINativeSearchSkipFunctionTools 记录客户端在请求里自己声明的函数
// 工具名（小写）。上游回包里的同名 function_call 属于客户端工具调用，不能算成
// 上游内置工具，否则会和客户端自己的实现重复收费。
func rememberOpenAINativeSearchSkipFunctionTools(c *gin.Context, body []byte) {
	if c == nil {
		return
	}
	if prev, ok := c.Get(openAINativeSearchSkipFunctionToolsBodyKey); ok {
		if prevID, ok := prev.(openAINativeSearchBodyIdentity); ok && prevID.matches(body) {
			return
		}
	}
	names := declaredClientFunctionToolNames(c, body)
	if len(names) == 0 {
		c.Set(openAINativeSearchSkipFunctionToolsContextKey, map[string]struct{}{})
	} else {
		c.Set(openAINativeSearchSkipFunctionToolsContextKey, names)
	}
	c.Set(openAINativeSearchSkipFunctionToolsBodyKey, makeOpenAINativeSearchBodyIdentity(body))
}

// openAINativeSearchSkipFunctionTools 取回 rememberOpenAINativeSearchSkipFunctionTools
// 记录的客户端函数工具名。
func openAINativeSearchSkipFunctionTools(c *gin.Context) map[string]struct{} {
	if c == nil {
		return nil
	}
	value, ok := c.Get(openAINativeSearchSkipFunctionToolsContextKey)
	if !ok {
		return nil
	}
	names, _ := value.(map[string]struct{})
	return names
}

// declaredClientFunctionToolNames 从请求体里收集客户端声明的函数/自定义工具名。
//
// 同时支持三种协议写法：
//   - Responses:  tools[].name（type 为 function / custom 或缺失）
//   - Chat:       tools[].function.name
//   - 旧版 Chat:  functions[].name
//
// 内置工具（例如 {"type":"web_search_preview"}）没有 name，不会被收集。
//
// 内存：返回的 map 会挂在 gin.Context 上活到请求结束（流式请求可能几十秒到几分钟）。
// 这里必须同时做到两件事，否则一个 map 就会把整份请求体拖到请求结束：
//   - 不能用 gjson.ParseBytes——它会把整个请求体复制成 string，而 tool.Get("name").String()
//     返回的是该 string 的子串；ToLower/TrimSpace 在无需改动时不复制，map key 就把整份
//     复制品钉住（生产 heap profile：298 个存活复制品、551 MB）。改用零拷贝只读视图。
//   - 视图上取到的 name 仍指向请求体本身，key 必须 strings.Clone 成独立的小字符串，
//     既不钉住请求体，也不会因为请求体之后被改写而变形。
func extractJSONScalarAsGJSONString(raw string) string {
	if raw == "" || raw == "null" {
		return ""
	}
	if raw[0] == '"' && len(raw) >= 2 && raw[len(raw)-1] == '"' && strings.IndexByte(raw[1:len(raw)-1], '\\') < 0 {
		return raw[1 : len(raw)-1]
	}
	return gjson.Parse(raw).String()
}

func declaredClientFunctionToolNames(c *gin.Context, body []byte) map[string]struct{} {
	if len(body) == 0 {
		return nil
	}
	top := RequestBodyTop(c, body)
	if !top.Valid() {
		return nil
	}
	var names map[string]struct{}
	add := func(name string) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return
		}
		if names == nil {
			names = make(map[string]struct{}, 4)
		} else if _, dup := names[name]; dup {
			return
		}
		names[strings.Clone(name)] = struct{}{}
	}
	collectToolResult := func(tool gjson.Result) {
		if !tool.IsObject() {
			return
		}
		kind := strings.ToLower(strings.TrimSpace(tool.Get("type").String()))
		switch kind {
		case "", "function", "custom":
		default:
			// 内置工具（web_search / web_search_preview / image_generation ...）
			// 只按类型声明，没有可冲突的客户端函数名。
			return
		}
		add(tool.Get("name").String())
		add(tool.Get("function.name").String())
	}
	collectFunctionResult := func(fn gjson.Result) {
		add(fn.Get("name").String())
		add(fn.Get("function.name").String())
	}
	collectFunctionObjectName := func(fnRaw string) {
		if fnRaw == "" || fnRaw[0] != '{' {
			return
		}
		var nameRaw string
		var hasName bool
		if ok := jsonForEachMember(fnRaw, func(k, v string) bool {
			if k == "name" {
				nameRaw = v
				hasName = true
				return false
			}
			return true
		}); !ok {
			add(gjson.Parse(fnRaw).Get("name").String())
			return
		}
		if hasName {
			add(extractJSONScalarAsGJSONString(nameRaw))
		}
	}
	collectToolsRaw := func(raw string) {
		if raw == "" {
			return
		}
		if raw[0] == '{' {
			gjson.Parse(raw).ForEach(func(_, tool gjson.Result) bool {
				collectToolResult(tool)
				return true
			})
			return
		}
		if raw[0] != '[' {
			return
		}
		walkOK := jsonForEachElement(raw, func(elem string) bool {
			if elem == "" || elem[0] != '{' {
				return true
			}
			var typeRaw, nameRaw, fnRaw string
			var hasType, hasName, hasFn bool
			if ok := jsonForEachMember(elem, func(k, v string) bool {
				switch k {
				case "type":
					if !hasType {
						typeRaw = v
						hasType = true
					}
				case "name":
					if !hasName {
						nameRaw = v
						hasName = true
					}
				case "function":
					if !hasFn {
						fnRaw = v
						hasFn = true
					}
				}
				return !hasType || !hasName || !hasFn
			}); !ok {
				collectToolResult(gjson.Parse(elem))
				return true
			}
			if hasType {
				kind := strings.ToLower(strings.TrimSpace(extractJSONScalarAsGJSONString(typeRaw)))
				switch kind {
				case "", "function", "custom":
				default:
					return true
				}
			}
			if hasName {
				add(extractJSONScalarAsGJSONString(nameRaw))
			}
			if hasFn {
				collectFunctionObjectName(fnRaw)
			}
			return true
		})
		if !walkOK {
			gjson.Parse(raw).ForEach(func(_, tool gjson.Result) bool {
				collectToolResult(tool)
				return true
			})
		}
	}
	collectFunctionsRaw := func(raw string) {
		if raw == "" {
			return
		}
		if raw[0] == '{' {
			gjson.Parse(raw).ForEach(func(_, fn gjson.Result) bool {
				collectFunctionResult(fn)
				return true
			})
			return
		}
		if raw[0] != '[' {
			return
		}
		walkOK := jsonForEachElement(raw, func(elem string) bool {
			if elem == "" || elem[0] != '{' {
				return true
			}
			var nameRaw, fnRaw string
			var hasName, hasFn bool
			if ok := jsonForEachMember(elem, func(k, v string) bool {
				switch k {
				case "name":
					if !hasName {
						nameRaw = v
						hasName = true
					}
				case "function":
					if !hasFn {
						fnRaw = v
						hasFn = true
					}
				}
				return !hasName || !hasFn
			}); !ok {
				collectFunctionResult(gjson.Parse(elem))
				return true
			}
			if hasName {
				add(extractJSONScalarAsGJSONString(nameRaw))
			}
			if hasFn {
				collectFunctionObjectName(fnRaw)
			}
			return true
		})
		if !walkOK {
			gjson.Parse(raw).ForEach(func(_, fn gjson.Result) bool {
				collectFunctionResult(fn)
				return true
			})
		}
	}

	if top.idx != nil {
		if tools := top.Get("tools"); tools.Exists() {
			collectToolsRaw(tools.Raw)
		}
		if functions := top.Get("functions"); functions.Exists() {
			collectFunctionsRaw(functions.Raw)
		}
	} else {
		s := jsonView(body)
		i := jsonSkipSpace(s, 0)
		if i >= len(s) || s[i] != '{' {
			return nil
		}
		var toolsRaw, functionsRaw string
		var seenTools, seenFunctions bool
		walkOK := jsonForEachMember(s, func(key, val string) bool {
			switch key {
			case "tools":
				if !seenTools {
					seenTools = true
					toolsRaw = val
				}
			case "functions":
				if !seenFunctions {
					seenFunctions = true
					functionsRaw = val
				}
			}
			return !seenTools || !seenFunctions
		})
		if walkOK {
			if seenTools {
				collectToolsRaw(toolsRaw)
			}
			if seenFunctions {
				collectFunctionsRaw(functionsRaw)
			}
		} else {
			root := parseRawJSONView(body)
			if !root.IsObject() {
				return nil
			}
			seenTools, seenFunctions = false, false
			root.ForEach(func(key, value gjson.Result) bool {
				switch key.Str {
				case "tools":
					if !seenTools {
						seenTools = true
						collectToolsRaw(value.Raw)
					}
				case "functions":
					if !seenFunctions {
						seenFunctions = true
						collectFunctionsRaw(value.Raw)
					}
				}
				return !seenTools || !seenFunctions
			})
		}
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// isClientDeclaredFunctionTool 判断某个 function_call / custom_tool_call 的名字
// 是否命中客户端自己声明的函数工具。
func isClientDeclaredFunctionTool(name string, skip map[string]struct{}) bool {
	if len(skip) == 0 {
		return false
	}
	_, ok := skip[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// openAIWSTerminalEventMayContainNativeSearch 报告某个 WebSocket Responses 事件
// 是否可能携带完整 output 数组（内置检索条目只在这些事件里出现）。
//
// 单独抽出来是为了让 WS 热路径只在终止事件上解析 JSON，而不是逐帧解析。
func openAIWSTerminalEventMayContainNativeSearch(eventType string) bool {
	switch eventType {
	case "response.output_item.done", "response.completed", "response.done":
		return true
	default:
		return false
	}
}
