package model

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"

	"modelorg-api/internal/pkg/jsoncodec"
)

// JSONObject is JSON metadata whose untyped numeric values keep exact text.
type JSONObject map[string]any

// Value serializes the metadata for a JSONB database column.
func (value JSONObject) Value() (driver.Value, error) {
	if value == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return string(encoded), nil
}

// Scan decodes a JSONB database value while preserving json.Number values.
func (value *JSONObject) Scan(source any) error {
	var data []byte
	switch typed := source.(type) {
	case nil:
		*value = nil
		return nil
	case []byte:
		data = typed
	case string:
		data = []byte(typed)
	default:
		return fmt.Errorf("unsupported JSON object source %T", source)
	}
	var decoded map[string]any
	if err := jsoncodec.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*value = JSONObject(decoded)
	return nil
}

// JSONArray is JSON metadata represented as object rows whose untyped numeric
// values keep exact text.
type JSONArray []map[string]any

// Value serializes the metadata array for a JSONB database column.
func (value JSONArray) Value() (driver.Value, error) {
	if value == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return string(encoded), nil
}

// Scan decodes a JSONB database value while preserving json.Number values.
func (value *JSONArray) Scan(source any) error {
	var data []byte
	switch typed := source.(type) {
	case nil:
		*value = nil
		return nil
	case []byte:
		data = typed
	case string:
		data = []byte(typed)
	default:
		return fmt.Errorf("unsupported JSON array source %T", source)
	}
	var decoded []map[string]any
	if err := jsoncodec.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*value = JSONArray(decoded)
	return nil
}
