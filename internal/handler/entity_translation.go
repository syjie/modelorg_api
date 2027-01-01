package handler

import (
	"modelorg-api/internal/config"
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
)

// EntityTranslation 为实体设计提供临时英文译文建议。
func EntityTranslation(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Text string `json:"text"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误")
			return
		}
		result, err := entity.TranslateDesignText(c.Request.Context(), cfg, req.Text)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		response.OK(c, result)
	}
}
