// Package jsoncodec decodes JSON metadata without converting numbers to float64.
package jsoncodec

import (
	"bytes"
	"encoding/json"
	"io"
)

// Unmarshal decodes JSON with json.Number preserved for untyped values.
func Unmarshal(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(dst)
}

// NewDecoder returns a decoder that preserves untyped JSON numbers.
func NewDecoder(reader io.Reader) *json.Decoder {
	decoder := json.NewDecoder(reader)
	decoder.UseNumber()
	return decoder
}
