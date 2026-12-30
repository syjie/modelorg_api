package handler

import (
	"errors"
	"io"

	"modelorg-api/internal/pkg/jsoncodec"

	"github.com/gin-gonic/gin"
)

func bindJSONUseNumber(c *gin.Context, dst any) error {
	return jsoncodec.NewDecoder(c.Request.Body).Decode(dst)
}

func bindOptionalJSONUseNumber(c *gin.Context, dst any) error {
	if err := bindJSONUseNumber(c, dst); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func decodeJSONStringUseNumber(raw string, dst any) error {
	return jsoncodec.Unmarshal([]byte(raw), dst)
}
