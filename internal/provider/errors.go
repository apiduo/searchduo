package provider

// ErrorKind 是上游失败的内部分类。北向只映射为固定消息，不原文透传。
type ErrorKind string

const (
	ErrAuth        ErrorKind = "authentication"
	ErrRateLimit   ErrorKind = "rate_limit"
	ErrQuota       ErrorKind = "quota_exhausted"
	ErrTimeout     ErrorKind = "timeout"
	ErrNetwork     ErrorKind = "network"
	ErrUpstream5xx ErrorKind = "upstream_5xx"
	ErrInvalidResp ErrorKind = "invalid_response"
	ErrDataQuality ErrorKind = "data_quality"
	ErrCanceled    ErrorKind = "canceled"
)

// Error 携带分类与仅供内部日志使用的细节（Msg 绝不进入北向响应）。
type Error struct {
	Kind ErrorKind
	Msg  string
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.Msg }

func NewError(kind ErrorKind, msg string) error { return &Error{Kind: kind, Msg: msg} }

// KindOf 提取错误分类；非 Error 一律归为 network。
func KindOf(err error) ErrorKind {
	if err == nil {
		return ""
	}
	if pe, ok := err.(*Error); ok {
		return pe.Kind
	}
	return ErrNetwork
}
