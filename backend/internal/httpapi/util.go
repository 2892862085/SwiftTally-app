package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
)

// hashInviteCode 计算邀请码摘要。服务端只保留邀请码摘要。
func hashInviteCode(code string) string {
	h := sha256.Sum256([]byte("swifttally-invite:" + code))
	return hex.EncodeToString(h[:])
}

// randomCode 生成随机邀请码。
func randomCode(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "invite_fallback"
	}
	return hex.EncodeToString(b[:])
}

// newJSONEncoder 创建不转义 HTML 的 JSON 编码器。
func newJSONEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}

// unmarshalJSONInto 反序列化 JSON 字符串到目标值，失败时保持零值。
func unmarshalJSONInto(s string, v any) error {
	if s == "" {
		return nil
	}
	return json.Unmarshal([]byte(s), v)
}

// marshalJSONString 序列化为 JSON 字符串，失败时返回 "[]"。
func marshalJSONString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}
