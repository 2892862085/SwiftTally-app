// Package mcp 实现外部 MCP（Model Context Protocol）接入。
//
// 契约：端点 /mcp，协议版本 2025-11-25，9 个工具各有 scope 门禁。
// 工具只能读或起草，不能直接入账；起草只建 15 分钟草稿。
package mcp

// ProtocolVersion 是契约指定的协议版本。
const ProtocolVersion = "2025-11-25"

// ToolScope 是每个工具所需的授权范围。
var ToolScope = map[string]string{
	"books_list":       "books:read",
	"entry_options":    "drafts:write",
	"entries_search":   "entries:read",
	"spending_summary": "reports:read",
	"budget_status":    "reports:read",
	"goals_list":       "goals:read",
	"savings_simulate": "plans:simulate",
	"entry_prepare":    "drafts:write",
	"draft_status":     "drafts:write",
}

// Tool 是工具的元数据。
type Tool struct {
	Name         string         `json:"name"`
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Annotations  map[string]any `json:"annotations,omitempty"`
}

// Tools 返回全部工具定义。
func Tools() []Tool {
	return []Tool{
		{
			Name:        "books_list",
			Title:       "查看获授权账本",
			Description: "仅列连接有权访问的账本别名、ID、币种和时区。",
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"books": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":       idSchema(),
								"alias":    aliasSchema(),
								"currency": map[string]any{"type": "string", "enum": []string{"CNY"}},
								"timezone": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
							},
							"additionalProperties": false,
							"required":             []string{"id", "alias", "currency", "timezone"},
						},
						"maxItems": 500,
					},
				},
				"additionalProperties": false,
				"required":             []string{"books"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "entry_options",
			Title:       "查询草稿候选项",
			Description: "返回分类、脱敏账户和成员别名。共同本账户列表为空，始终不含余额。",
			InputSchema: objectSchema(
				map[string]any{"book_id": idSchema()},
				[]string{"book_id"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"categories": aliasListSchema(),
					"accounts":   aliasListSchema(),
					"members":    aliasListSchema(),
				},
				"additionalProperties": false,
				"required":             []string{"categories", "accounts", "members"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "entries_search",
			Title:       "按条件查询明细",
			Description: "日期跨度不超过 93 天，每页最多 50 条。隐去原图、备注、商户原文和订单号。",
			InputSchema: objectSchema(map[string]any{
				"book_id":     idSchema(),
				"from":        map[string]any{"type": "string", "format": "date"},
				"to":          map[string]any{"type": "string", "format": "date"},
				"category_id": idSchema(),
				"kind":        map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"cursor":      map[string]any{"type": "string", "minLength": 1, "maxLength": 512},
				"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
			}, []string{"book_id", "from", "to"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"items": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":           idSchema(),
								"occurred_at":  map[string]any{"type": "string", "format": "date-time"},
								"kind":         map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
								"amount_minor": amountSchema(1),
								"category_id":  idSchema(),
							},
							"additionalProperties": false,
							"required":             []string{"id", "occurred_at", "kind", "amount_minor"},
						},
						"maxItems": 50,
					},
					"next_cursor": map[string]any{"type": "string", "minLength": 1, "maxLength": 512},
				},
				"additionalProperties": false,
				"required":             []string{"items"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "spending_summary",
			Title:       "分析消费和月均",
			Description: "返回汇总与报告引用。月均按结束日前完整自然月计算，不返回债务明细。",
			InputSchema: objectSchema(map[string]any{
				"book_id":  idSchema(),
				"from":     map[string]any{"type": "string", "format": "date"},
				"to":       map[string]any{"type": "string", "format": "date"},
				"group_by": map[string]any{"type": "string", "enum": []string{"category", "day", "month"}},
				"window":   map[string]any{"type": "string", "enum": []string{"3", "6", "12", "all"}},
			}, []string{"book_id", "from", "to"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"net_expense_minor": amountSchema(-9007199254740991),
					"income_minor":      amountSchema(0),
					"average_minor":     amountSchema(-9007199254740991),
					"included_count":    map[string]any{"type": "integer", "minimum": 0, "maximum": 9007199254740991},
					"changes": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"key":          map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
								"amount_minor": amountSchema(-9007199254740991),
							},
							"additionalProperties": false,
							"required":             []string{"key", "amount_minor"},
						},
						"maxItems": 500,
					},
					"report_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 96},
				},
				"additionalProperties": false,
				"required":             []string{"net_expense_minor", "income_minor", "included_count", "changes"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "budget_status",
			Title:       "查询月度预算",
			Description: "只返回预算与预算内待付，隐藏私人账户余额。",
			InputSchema: objectSchema(map[string]any{
				"book_id": idSchema(),
				"month": map[string]any{
					"type": "string", "minLength": 1, "maxLength": 7,
					"pattern": `^\d{4}-(0[1-9]|1[0-2])$`,
				},
			}, []string{"book_id", "month"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit_minor":     amountSchema(0),
					"remaining_minor": amountSchema(-9007199254740991),
					"pending_minor":   amountSchema(0),
					"daily_minor":     amountSchema(0),
					"gap_minor":       amountSchema(0),
				},
				"additionalProperties": false,
				"required":             []string{"limit_minor", "remaining_minor", "pending_minor", "daily_minor"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "goals_list",
			Title:       "查看可见目标",
			Description: "只展示获授权目标进度和主动公开的承诺。",
			InputSchema: objectSchema(
				map[string]any{"book_id": idSchema()},
				[]string{"book_id"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"goals": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":             idSchema(),
								"name":           aliasSchema(),
								"reserved_minor": amountSchema(0),
								"gap_minor":      amountSchema(0),
							},
							"additionalProperties": false,
							"required":             []string{"id", "name", "reserved_minor", "gap_minor"},
						},
						"maxItems": 500,
					},
				},
				"additionalProperties": false,
				"required":             []string{"goals"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "savings_simulate",
			Title:       "试算目标",
			Description: "只返回简化试算和缺项，不返回候选写入权限。共同场景只用已公开承诺。",
			InputSchema: objectSchema(map[string]any{
				"book_id":      idSchema(),
				"goal_id":      idSchema(),
				"target_minor": amountSchema(1),
				"deadline":     map[string]any{"type": "string", "format": "date"},
			}, []string{"book_id", "goal_id"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scenarios": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"mode":            map[string]any{"type": "string", "enum": []string{"easy", "on_time", "early"}},
								"suggested_minor": amountSchema(0),
								"shortfall_minor": amountSchema(0),
								"reaches_on":      map[string]any{"type": "string", "format": "date"},
							},
							"additionalProperties": false,
							"required":             []string{"mode", "suggested_minor", "shortfall_minor"},
						},
						"maxItems": 500,
					},
					"missing": stringListSchema(),
				},
				"additionalProperties": false,
				"required":             []string{"scenarios", "missing"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
		{
			Name:        "entry_prepare",
			Title:       "起草一笔收支",
			Description: "只建 15 分钟草稿。个人收支需账户，情侣支出用 payer 与 split。缺关键字段先追问，复用 request_id 不能改变内容。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"book_id":      idSchema(),
					"request_id":   map[string]any{"type": "string", "minLength": 1, "maxLength": 96, "pattern": `^[A-Za-z0-9_-]{8,96}$`},
					"kind":         map[string]any{"type": "string", "enum": []string{"expense", "income"}},
					"amount_minor": amountSchema(1),
					"currency":     map[string]any{"type": "string", "enum": []string{"CNY"}},
					"occurred_at":  map[string]any{"type": "string", "format": "date-time"},
					"account_id":   idSchema(),
					"category_id":  idSchema(),
					"new_category": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":      aliasSchema(),
							"parent_id": idSchema(),
						},
						"additionalProperties": false,
						"required":             []string{"name"},
					},
					"payer":            map[string]any{"type": "string", "enum": []string{"self", "partner"}},
					"split":            map[string]any{"type": "string", "enum": []string{"equal", "custom"}},
					"self_share_minor": amountSchema(0),
				},
				"additionalProperties": false,
				"required":             []string{"book_id", "request_id", "kind", "amount_minor", "currency", "occurred_at"},
				"oneOf": []any{
					map[string]any{"required": []string{"category_id"}},
					map[string]any{"required": []string{"new_category"}},
				},
				"allOf": []any{
					map[string]any{
						"oneOf": []any{
							map[string]any{
								"required": []string{"account_id"},
								"not": map[string]any{"anyOf": []any{
									map[string]any{"required": []string{"payer"}},
									map[string]any{"required": []string{"split"}},
								}},
							},
							map[string]any{
								"required":   []string{"payer", "split"},
								"properties": map[string]any{"kind": map[string]any{"const": "expense"}},
							},
						},
					},
				},
			},
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"draft_id":         idSchema(),
					"status":           map[string]any{"type": "string", "enum": []string{"pending_review"}},
					"self_share_minor": amountSchema(0),
					"receivable_minor": amountSchema(0),
					"review_path": map[string]any{
						"type": "string", "minLength": 1, "maxLength": 255,
						"pattern": `^/b/[A-Za-z0-9_-]+/review/[A-Za-z0-9_-]+$`,
					},
					"expires_at": map[string]any{"type": "string", "format": "date-time"},
					"warnings":   stringListSchema(),
				},
				"additionalProperties": false,
				"required":             []string{"draft_id", "status", "review_path", "expires_at"},
			},
			Annotations: map[string]any{"readOnlyHint": false},
		},
		{
			Name:        "draft_status",
			Title:       "查询草稿回执",
			Description: "只查由当前连接创建且权限仍有效的草稿。正式入账后才能提供流水编号。",
			InputSchema: objectSchema(map[string]any{
				"book_id":  idSchema(),
				"draft_id": idSchema(),
			}, []string{"book_id", "draft_id"}),
			OutputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{
						"type": "string",
						"enum": []string{"pending_review", "awaiting_approval", "posted", "cancelled", "expired"},
					},
					"entry_id": idSchema(),
				},
				"additionalProperties": false,
				"required":             []string{"status"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
		},
	}
}

func idSchema() map[string]any {
	return map[string]any{
		"type": "string", "minLength": 1, "maxLength": 96,
		"pattern": `^[A-Za-z0-9_-]+$`,
	}
}

func aliasSchema() map[string]any {
	return map[string]any{"type": "string", "minLength": 1, "maxLength": 48}
}

func amountSchema(min int64) map[string]any {
	return map[string]any{
		"type": "integer", "minimum": min, "maximum": int64(9007199254740991),
	}
}

func objectSchema(props map[string]any, required []string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
		"required":             required,
	}
}

func aliasListSchema() map[string]any {
	return map[string]any{
		"type": "array",
		"items": map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"id": idSchema(), "alias": aliasSchema()},
			"additionalProperties": false,
			"required":             []string{"id", "alias"},
		},
		"maxItems": 500,
	}
}

func stringListSchema() map[string]any {
	return map[string]any{
		"type": "array",
		"items": map[string]any{
			"type": "string", "minLength": 1, "maxLength": 128,
		},
		"maxItems": 500,
	}
}
