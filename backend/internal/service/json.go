package service

import (
	"encoding/json"
)

// marshalJSON 序列化响应体，用于幂等结果与审计明细。
func marshalJSON(v any) ([]byte, error) { return json.Marshal(v) }

// unmarshalJSON 反序列化幂等结果，用于重放原回执。
func unmarshalJSON(b []byte, v any) error { return json.Unmarshal(b, v) }
