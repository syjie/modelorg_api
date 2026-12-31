package handler

import (
	"net/http"
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// RegisterSignatureRoutes exposes the current user's archive and protected
// record snapshots through the authenticated API.
func RegisterSignatureRoutes(group *gin.RouterGroup, db *gorm.DB) {
	group.GET("/auth/signature", func(c *gin.Context) {
		result, err := entity.GetPersonalSignature(db, cur(c).UID)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	})
	group.PUT("/auth/signature", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		var input entity.PersonalSignatureInput
		if err := bindJSONUseNumber(c, &input); err != nil || input.ExpectedRevision < 0 {
			response.Error(c, 400, "签名笔画或修订号无效")
			return
		}
		result, err := entity.SavePersonalSignature(db, cur(c).UID, input)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	})
	group.DELETE("/auth/signature", func(c *gin.Context) {
		revision, err := strconv.ParseInt(c.Query("expected_revision"), 10, 64)
		if err != nil || revision < 0 {
			response.Error(c, 400, "签名修订号无效")
			return
		}
		result, err := entity.DeletePersonalSignature(db, cur(c).UID, revision)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	})
	group.GET("/signatures/:id", func(c *gin.Context) {
		u := cur(c)
		var result any
		var err error
		if raw := c.Query("instance_id"); raw != "" {
			instanceID, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil || instanceID < 1 {
				response.Error(c, 400, "流程实例标识无效")
				return
			}
			result, err = workflow.ReadInstanceSignature(db, flowActor(c), instanceID, pathID(c))
		} else {
			result, err = entity.ReadRecordSignature(db, pathID(c), systemActor(c), u.DeptID)
		}
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	})
}
