package handler

import (
	"log"
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func UserList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		result, err := system.UserPageQuery(db, page, limit)
		if err != nil {
			log.Printf("user list error: %v", err)
			response.Error(c, 500, "查询失败")
			return
		}
		response.OK(c, result)
	}
}
