package capability

import (
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type operationEffect uint8

const (
	effectUnknown operationEffect = iota
	effectRead
	effectWrite
)

var readActions = wordSet("get show view list read find search fetch lookup retrieve inspect describe check")
var writeActions = wordSet("add create update edit delete remove write send replace revoke reset disable enable start stop publish upload cancel set patch put rename move")
var hanReadActions = []string{"只查询", "只查看", "只读", "查询", "查看", "列出", "读取", "获取", "搜索", "查找", "检索"}
var hanWriteActions = []string{"创建", "新建", "删除", "清除", "修改", "更新", "发送", "发布", "上传", "取消", "写入", "移动"}

func actionEffect(word string) operationEffect {
	switch {
	case readActions[word]:
		return effectRead
	case writeActions[word]:
		return effectWrite
	default:
		return effectUnknown
	}
}

// Use an explicit action at the start of the request. Ambiguous or mixed
// requests keep their original lexical ranking.
func requestedEffect(query string) operationEffect {
	query = strings.ToLower(strings.TrimSpace(query))
	for _, prefix := range []string{"请帮我", "麻烦帮我", "帮我", "请"} {
		if strings.HasPrefix(query, prefix) {
			query = strings.TrimSpace(strings.TrimPrefix(query, prefix))
			break
		}
	}
	intent := effectUnknown
	for _, word := range hanReadActions {
		if strings.HasPrefix(query, word) {
			intent = effectRead
			break
		}
	}
	if intent == effectUnknown {
		for _, word := range hanWriteActions {
			if strings.HasPrefix(query, word) {
				intent = effectWrite
				break
			}
		}
	}
	words := searchActionWords(query)
	if intent == effectUnknown {
		for _, word := range words {
			if isSearchNegation(word) {
				return effectUnknown
			}
			if !searchStop[word] {
				intent = actionEffect(word)
				break
			}
		}
	}
	if intent == effectUnknown {
		return effectUnknown
	}
	// A trailing negative constraint such as “without deleting” does not
	// turn a read request into a write request.
	for _, word := range words {
		if isSearchNegation(word) {
			break
		}
		if action := actionEffect(word); action != effectUnknown && action != intent {
			return effectUnknown
		}
	}
	for _, marker := range []string{"不要", "不得", "不用", "不允许", "无需", "不修改", "不删除"} {
		if before, _, ok := strings.Cut(query, marker); ok {
			query = before
		}
	}
	opposite := hanWriteActions
	if intent == effectWrite {
		opposite = hanReadActions
	}
	for _, word := range opposite {
		if strings.Contains(query, word) {
			return effectUnknown
		}
	}
	return intent
}

func searchActionWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && r != '\''
	})
}

func isSearchNegation(word string) bool {
	return word == "not" || word == "don't" || word == "never" || word == "without"
}

// These effects are query-ranking evidence. Only explicit local configuration
// supplies the independent strict read-only filter.
func capabilityEffect(cap Capability, cfg ProviderConfig) operationEffect {
	_, op, _ := strings.Cut(cap.ID, ".")
	if cfg.TrustedReadOnly(op) {
		return effectRead
	}
	nameEffect := effectUnknown
	if words := searchTokens(op); len(words) > 0 {
		nameEffect = actionEffect(words[0])
	}
	if nameEffect == effectWrite {
		return effectWrite
	}
	switch a := cap.Annotations.(type) {
	case *mcp.ToolAnnotations:
		if cap.Protocol == "mcp" && a != nil && a.ReadOnlyHint {
			return effectRead
		}
	case map[string]any:
		if cap.Protocol == "mcp" && a["readOnlyHint"] == true {
			return effectRead
		}
		if cap.Protocol == "openapi" {
			switch a["method"] {
			case "GET", "HEAD":
				return effectRead
			case "DELETE", "PATCH", "PUT":
				return effectWrite
			}
		}
	}
	return nameEffect
}

func rankForEffect(score float64, requested, candidate operationEffect) float64 {
	switch {
	case requested == effectUnknown || candidate == effectUnknown:
		return score
	case requested == candidate:
		return score * 1.15
	default:
		return score * .65
	}
}
