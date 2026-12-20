package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const RequestIDKey = "pulse_request_id"

// RequestID 中间件为每个请求生成并回写请求 ID，日志只记录受控摘要。
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := strings.TrimSpace(c.GetHeader("X-Request-Id"))
		if rid == "" || len(rid) > 64 {
			rid = newRequestID()
		}
		c.Set(RequestIDKey, rid)
		c.Header("X-Request-Id", rid)
		c.Next()
	}
}

type ErrorBody struct {
	Code      string `json:"code"`
	RequestID string `json:"request_id,omitempty"`
	Message   string `json:"message"`
	Field     string `json:"field,omitempty"`
}

// Error 输出统一安全错误结构，不包含内部错误或请求载荷。
func Error(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, ErrorBody{
		Code:      code,
		RequestID: RequestIDOf(c),
		Message:   message,
	})
}

func ErrorField(c *gin.Context, status int, code, field, message string) {
	c.AbortWithStatusJSON(status, ErrorBody{
		Code:      code,
		RequestID: RequestIDOf(c),
		Message:   message,
		Field:     field,
	})
}

func RequestIDOf(c *gin.Context) string {
	if v, ok := c.Get(RequestIDKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// ListParams 解析稳定游标分页参数：limit 默认 50，最大 200。
type ListParams struct {
	Limit      int
	CursorTime *time.Time
	CursorID   string
}

type cursorPayload struct {
	T   time.Time `json:"t"`
	ID  string    `json:"id"`
	Dir string    `json:"d,omitempty"`
}

func ParseList(c *gin.Context) (ListParams, error) {
	p := ListParams{Limit: 50}
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return p, errInvalid("limit 必须是正整数")
		}
		if n > 200 {
			n = 200
		}
		p.Limit = n
	}
	if raw := c.Query("cursor"); raw != "" {
		t, id, err := DecodeCursor(raw)
		if err != nil {
			return p, errInvalid("cursor 无效")
		}
		p.CursorTime = &t
		p.CursorID = id
	}
	return p, nil
}

func EncodeCursor(t time.Time, id string) string {
	b, _ := json.Marshal(cursorPayload{T: t.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor 解码不透明游标。
func DecodeCursor(raw string) (time.Time, string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, "", err
	}
	var cp cursorPayload
	if err := json.Unmarshal(decoded, &cp); err != nil || cp.T.IsZero() || cp.ID == "" {
		return time.Time{}, "", errInvalid("cursor 无效")
	}
	return cp.T, cp.ID, nil
}

type invalidParamError struct{ msg string }

func (e invalidParamError) Error() string { return e.msg }

func errInvalid(msg string) error { return invalidParamError{msg: msg} }

// IsInvalidParam 判断分页参数错误。
func IsInvalidParam(err error) bool {
	_, ok := err.(invalidParamError)
	return ok
}

// DecodeJSON 读取受限大小 JSON 请求体并严格拒绝未知字段。
func DecodeJSON(c *gin.Context, dst any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

// AuditMeta 输出受控审计元数据，禁止写入凭据或载荷。
func AuditMeta(c *gin.Context, extra map[string]any) map[string]any {
	m := map[string]any{}
	for k, v := range extra {
		m[k] = v
	}
	if rid := RequestIDOf(c); rid != "" {
		m["request_id"] = rid
	}
	return m
}
