package domain

// 错误码。HTTP 状态与业务码的对应关系见 API 文档「错误处理」一节。
const (
	// 400
	CodeMalformed = "MALFORMED"

	// 401
	CodeSessionExpired     = "SESSION_EXPIRED"
	CodeInvalidCredentials = "INVALID_CREDENTIALS"

	// 403
	CodeScopeDenied    = "SCOPE_DENIED"
	CodeConsentRevoked = "CONSENT_REVOKED"
	CodeSelfApproval   = "SELF_APPROVAL"

	// 404
	CodeNotVisible = "NOT_VISIBLE"

	// 409
	CodeEmailTaken         = "EMAIL_TAKEN"
	CodeKeyReused          = "KEY_REUSED"
	CodeInProgress         = "IN_PROGRESS"
	CodeVersionConflict    = "VERSION_CONFLICT"
	CodeDueChanged         = "DUE_CHANGED"
	CodeStalePlan          = "STALE_PLAN"
	CodeSettlementChanged  = "SETTLEMENT_CHANGED"
	CodeDisputed           = "DISPUTED"
	CodeCategoryArchived   = "CATEGORY_ARCHIVED"
	CodeCategoryInUse      = "CATEGORY_IN_USE"
	CodeStalePreview       = "STALE_PREVIEW"
	CodeStaleApproval      = "STALE_APPROVAL"
	CodeDependencyConflict = "DEPENDENCY_CONFLICT"
	CodeInviteExpired      = "INVITE_EXPIRED"
	CodeBookFull           = "BOOK_FULL"
	CodeDraftExpired       = "DRAFT_EXPIRED"
	CodeDuplicateSuspected = "DUPLICATE_SUSPECTED"
	CodeCandidateExpired   = "CANDIDATE_EXPIRED"
	CodeExportNotReady     = "EXPORT_NOT_READY"
	CodeCursorExpired      = "CURSOR_EXPIRED"

	// 422
	CodeValidationFailed   = "VALIDATION_FAILED"
	CodeSplitMismatch      = "SPLIT_MISMATCH"
	CodeRefundTooLarge     = "REFUND_TOO_LARGE"
	CodeRepaymentMismatch  = "REPAYMENT_MISMATCH"
	CodeReserveShort       = "RESERVE_SHORT"
	CodeAllocationExceeded = "ALLOCATION_EXCEEDED"
	CodeAmountOutOfRange   = "AMOUNT_OUT_OF_RANGE"
	CodeBudgetOverflow     = "BUDGET_OVERFLOW"
	CodeInvalidBillCycle   = "INVALID_BILL_CYCLE"
	CodeFinancedTooLarge   = "FINANCED_TOO_LARGE"

	// 429 / 503
	CodeRateLimited = "RATE_LIMITED"
	CodeTemporary   = "TEMPORARY"
)

// httpStatusByCode 是业务码到 HTTP 状态码的固定映射。
var httpStatusByCode = map[string]int{
	CodeMalformed: 400,

	CodeSessionExpired:     401,
	CodeInvalidCredentials: 401,

	CodeScopeDenied:    403,
	CodeConsentRevoked: 403,
	CodeSelfApproval:   403,

	CodeNotVisible: 404,

	CodeEmailTaken:         409,
	CodeKeyReused:          409,
	CodeInProgress:         409,
	CodeVersionConflict:    409,
	CodeDueChanged:         409,
	CodeStalePlan:          409,
	CodeSettlementChanged:  409,
	CodeDisputed:           409,
	CodeCategoryArchived:   409,
	CodeCategoryInUse:      409,
	CodeStalePreview:       409,
	CodeStaleApproval:      409,
	CodeDependencyConflict: 409,
	CodeInviteExpired:      409,
	CodeBookFull:           409,
	CodeDraftExpired:       409,
	CodeDuplicateSuspected: 409,
	CodeCandidateExpired:   409,
	CodeExportNotReady:     409,
	CodeCursorExpired:      409,

	CodeValidationFailed:   422,
	CodeSplitMismatch:      422,
	CodeRefundTooLarge:     422,
	CodeRepaymentMismatch:  422,
	CodeReserveShort:       422,
	CodeAllocationExceeded: 422,
	CodeAmountOutOfRange:   422,
	CodeBudgetOverflow:     422,
	CodeInvalidBillCycle:   422,
	CodeFinancedTooLarge:   422,

	CodeRateLimited: 429,
	CodeTemporary:   503,
}

// HTTPStatusFor 返回业务码对应的 HTTP 状态码，未知码按 500 处理。
func HTTPStatusFor(code string) int {
	if s, ok := httpStatusByCode[code]; ok {
		return s
	}
	return 500
}

// FieldError 是错误体中 fields 数组的一项，指向具体字段与允许上限。
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// LimitMinor 在涉及金额上限时给出可用上限（分），供前端提示。
	LimitMinor *int64 `json:"limit_minor,omitempty"`
}

// AppError 是契约统一的 Error 结构。
//
//	{
//	  "code": "REPAYMENT_MISMATCH",
//	  "message": "实付与分期分配合计不一致",
//	  "request_id": "req_demo_2027",
//	  "fields": [{"field": "/allocations", "code": "SUM_MISMATCH", "message": "..."}]
//	}
type AppError struct {
	Code      string       `json:"code"`
	Message   string       `json:"message"`
	RequestID string       `json:"request_id"`
	Fields    []FieldError `json:"fields,omitempty"`
	// CurrentVersion 在版本冲突类错误中回传服务端最新版本。
	CurrentVersion *int64 `json:"current_version,omitempty"`
	// RetryAfter 用于 429/503，指示等待秒数。
	RetryAfter int `json:"-"`
}

func (e *AppError) Error() string { return e.Code + ": " + e.Message }

// HTTPStatus 返回该错误的 HTTP 状态码。
func (e *AppError) HTTPStatus() int { return HTTPStatusFor(e.Code) }

// NewError 构造不含字段明细的业务错误。
func NewError(code, message string) *AppError {
	return &AppError{Code: code, Message: message}
}

// WithField 追加一项字段错误。
func (e *AppError) WithField(field, code, message string) *AppError {
	e.Fields = append(e.Fields, FieldError{Field: field, Code: code, Message: message})
	return e
}

// WithLimit 追加一项带金额上限的字段错误。
func (e *AppError) WithLimit(field, code, message string, limitMinor int64) *AppError {
	lim := limitMinor
	e.Fields = append(e.Fields, FieldError{
		Field: field, Code: code, Message: message, LimitMinor: &lim,
	})
	return e
}

// WithCurrentVersion 记录服务端最新版本，用于 VERSION_CONFLICT / DUE_CHANGED。
func (e *AppError) WithCurrentVersion(v int64) *AppError {
	e.CurrentVersion = &v
	return e
}

// 常用错误构造器。

// ErrNotVisible 表示资源不存在或当前身份不可见。
// 契约要求跨本资源不得泄露是否存在，因此统一用 NOT_VISIBLE 而非 403。
func ErrNotVisible(message string) *AppError {
	return NewError(CodeNotVisible, message)
}

// ErrScopeDenied 表示权限不足。
func ErrScopeDenied(message string) *AppError {
	return NewError(CodeScopeDenied, message)
}

// ErrVersionConflict 表示对象版本已变化。
func ErrVersionConflict(message string, current int64) *AppError {
	return NewError(CodeVersionConflict, message).WithCurrentVersion(current)
}

// ErrValidation 构造带字段明细的校验错误。
func ErrValidation(message string) *AppError {
	return NewError(CodeValidationFailed, message)
}
