package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
)

// JSONMap 同时接受 JSON 对象与 JSON 字符串形式对象的元数据块。
type JSONMap map[string]any

// UnmarshalJSON 兼容对象、null 以及字符串编码的 JSON 对象。
func (m *JSONMap) UnmarshalJSON(data []byte) error {
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		*m = nil
		return nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		raw = bytes.TrimSpace([]byte(text))
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			*m = nil
			return nil
		}
	}
	var obj map[string]any
	if err := jsoncodec.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("JSON 对象格式不正确：%w", err)
	}
	*m = obj
	return nil
}

// JSONList 同时接受 JSON 数组与 JSON 字符串形式数组的元数据块。
type JSONList []map[string]any

// UnmarshalJSON 兼容数组、null 以及字符串编码的 JSON 数组。
func (l *JSONList) UnmarshalJSON(data []byte) error {
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		*l = nil
		return nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		raw = bytes.TrimSpace([]byte(text))
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			*l = nil
			return nil
		}
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("JSON 数组格式不正确：%w", err)
	}
	out := make([]map[string]any, 0, len(items))
	for i, item := range items {
		trimmed := bytes.TrimSpace(item)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return fmt.Errorf("第 %d 项不是对象", i+1)
		}
		var obj map[string]any
		if err := jsoncodec.Unmarshal(trimmed, &obj); err != nil {
			return fmt.Errorf("第 %d 项不是合法对象：%w", i+1, err)
		}
		out = append(out, obj)
	}
	*l = out
	return nil
}

func asMap(v any) (map[string]any, bool) {
	switch x := v.(type) {
	case map[string]any:
		return x, true
	case JSONMap:
		return map[string]any(x), true
	case model.JSONObject:
		return map[string]any(x), true
	case json.RawMessage:
		var out map[string]any
		if err := jsoncodec.Unmarshal(x, &out); err == nil {
			return out, true
		}
	}
	return nil, false
}

func asSlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []map[string]any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out, true
	case JSONList:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out, true
	case model.JSONArray:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out, true
	}
	return nil, false
}

func stringOf(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(s), true
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := stringOf(m[key]); ok && s != "" {
			return s
		}
	}
	return ""
}

func int64Of(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		if x != float64(int64(x)) {
			return 0, false
		}
		return int64(x), true
	case float32:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func intOf(v any) (int, bool) {
	n, ok := int64Of(v)
	return int(n), ok
}

func floatOf(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func boolOf(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		return b, err == nil
	case float64:
		if x == 1 {
			return true, true
		}
		if x == 0 {
			return false, true
		}
		return false, false
	case int:
		if x == 1 {
			return true, true
		}
		if x == 0 {
			return false, true
		}
		return false, false
	default:
		return false, false
	}
}

func cloneJSONValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[k] = cloneJSONValue(vv)
		}
		return out
	case JSONMap:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[k] = cloneJSONValue(vv)
		}
		return out
	case model.JSONObject:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[k] = cloneJSONValue(vv)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = cloneJSONValue(x[i])
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i := range x {
			out[i], _ = cloneJSONValue(x[i]).(map[string]any)
		}
		return out
	case model.JSONArray:
		out := make([]map[string]any, len(x))
		for i := range x {
			out[i], _ = cloneJSONValue(x[i]).(map[string]any)
		}
		return out
	case []string:
		out := make([]string, len(x))
		copy(out, x)
		return out
	case []int64:
		out := make([]int64, len(x))
		copy(out, x)
		return out
	default:
		return x
	}
}

func mapFromStruct(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := jsoncodec.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func uniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func parseIDList(v any) []int64 {
	items, ok := asSlice(v)
	if !ok {
		return []int64{}
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		if id, ok := int64Of(item); ok && id > 0 {
			ids = append(ids, id)
		}
	}
	return uniquePositiveIDs(ids)
}
