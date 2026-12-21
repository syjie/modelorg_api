package system

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

const (
	logListDefaultLimit = 20
	logListMaxLimit     = 100
)

var (
	// ErrInvalidLogEvent 日志事件筛选值不合法。
	ErrInvalidLogEvent = errors.New("event 只能是 add/update/delete")
	// ErrInvalidLogTime 日志时间筛选参数不合法。
	ErrInvalidLogTime = errors.New("时间格式不合法")
	// ErrInvalidLogTimeRange 日志时间范围不合法。
	ErrInvalidLogTimeRange = errors.New("开始时间不能晚于结束时间")
)

// logTimeLocation 日志日期解析使用东八区（与数据库连接时区一致）。
var logTimeLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

// LogDTO 审计日志返回结构。
type LogDTO struct {
	ID           int64     `json:"id"`
	Table        string    `json:"table"`
	PKID         int64     `json:"pk_id"`
	Event        string    `json:"event"`
	Field        string    `json:"field"`
	OldValue     string    `json:"old_value"`
	NewValue     string    `json:"new_value"`
	CreateUID    int64     `json:"create_uid"`
	OperatorName string    `json:"operator_name"`
	CreateTime   time.Time `json:"create_time"`
}

// LogPage 审计日志分页返回结构。
type LogPage struct {
	Total int64    `json:"total"`
	List  []LogDTO `json:"list"`
}

// LogListQuery 审计日志分页筛选条件；Start/End 支持 YYYY-MM-DD 与 RFC3339。
type LogListQuery struct {
	Page    int
	Limit   int
	Table   string
	Event   string
	UID     *int64
	PKID    *int64
	Keyword string
	Start   string
	End     string
}

// ParseLogTime 解析日志时间筛选值；日期形式按东八区解析，endOfDay 为 true 时取当日末尾。
func ParseLogTime(raw string, endOfDay bool) (time.Time, error) {
	return parseLogTime(raw, logTimeLocation, endOfDay)
}

func parseLogTime(raw string, loc *time.Location, endOfDay bool) (time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, fmt.Errorf("%w：时间为空", ErrInvalidLogTime)
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, nil
	}
	day, err := time.ParseInLocation("2006-01-02", value, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w：%s", ErrInvalidLogTime, value)
	}
	if !endOfDay {
		return day, nil
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 23, 59, 59, 999999999, loc), nil
}

func resolveOperatorName(uid int64, users map[int64]model.User) string {
	if uid <= 0 {
		return "系统"
	}
	if user, ok := users[uid]; ok {
		if name := strings.TrimSpace(user.Nickname); name != "" {
			return name
		}
		if name := strings.TrimSpace(user.Username); name != "" {
			return name
		}
	}
	return "用户#" + strconv.FormatInt(uid, 10)
}

func logToDTO(log model.SystemLog, users map[int64]model.User) LogDTO {
	return LogDTO{
		ID:           log.ID,
		Table:        log.Table,
		PKID:         log.PKID,
		Event:        log.Event,
		Field:        log.Field,
		OldValue:     log.OldValue,
		NewValue:     log.NewValue,
		CreateUID:    log.CreateUID,
		OperatorName: resolveOperatorName(log.CreateUID, users),
		CreateTime:   log.CreateTime,
	}
}

func normalizeLogQuery(q LogListQuery) (LogListQuery, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Limit < 1 {
		q.Limit = logListDefaultLimit
	}
	if q.Limit > logListMaxLimit {
		q.Limit = logListMaxLimit
	}
	q.Table = strings.TrimSpace(q.Table)
	q.Event = strings.TrimSpace(q.Event)
	if q.Event != "" &&
		q.Event != model.LogEventAdd &&
		q.Event != model.LogEventUpdate &&
		q.Event != model.LogEventDelete {
		return q, ErrInvalidLogEvent
	}
	q.Keyword = strings.TrimSpace(q.Keyword)
	return q, nil
}

func loadLogOperatorNames(db *gorm.DB, logs []model.SystemLog) (map[int64]model.User, error) {
	users := make(map[int64]model.User)
	ids := make([]int64, 0)
	seen := make(map[int64]struct{})
	for _, log := range logs {
		if log.CreateUID <= 0 {
			continue
		}
		if _, ok := seen[log.CreateUID]; ok {
			continue
		}
		seen[log.CreateUID] = struct{}{}
		ids = append(ids, log.CreateUID)
	}
	if len(ids) == 0 {
		return users, nil
	}
	var rows []model.User
	if err := db.Select("id", "username", "nickname").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, user := range rows {
		users[user.ID] = user
	}
	return users, nil
}

// ListLogs 分页查询审计日志（仅超管；按时间倒序并批量补齐操作人名称）。
func ListLogs(db *gorm.DB, actor Actor, q LogListQuery) (LogPage, error) {
	result := LogPage{List: make([]LogDTO, 0)}
	if err := requireSuper(actor); err != nil {
		return result, err
	}
	normalized, err := normalizeLogQuery(q)
	if err != nil {
		return result, err
	}

	var start, end *time.Time
	if strings.TrimSpace(normalized.Start) != "" {
		t, parseErr := parseLogTime(normalized.Start, logTimeLocation, false)
		if parseErr != nil {
			return result, parseErr
		}
		start = &t
	}
	if strings.TrimSpace(normalized.End) != "" {
		t, parseErr := parseLogTime(normalized.End, logTimeLocation, true)
		if parseErr != nil {
			return result, parseErr
		}
		end = &t
	}
	if start != nil && end != nil && start.After(*end) {
		return result, ErrInvalidLogTimeRange
	}

	build := func() *gorm.DB {
		query := db.Model(&model.SystemLog{})
		if normalized.Table != "" {
			query = query.Where("table_name = ?", normalized.Table)
		}
		if normalized.Event != "" {
			query = query.Where("event = ?", normalized.Event)
		}
		if normalized.UID != nil {
			query = query.Where("create_uid = ?", *normalized.UID)
		}
		if normalized.PKID != nil {
			query = query.Where("pk_id = ?", *normalized.PKID)
		}
		if normalized.Keyword != "" {
			like := "%" + strings.ToLower(normalized.Keyword) + "%"
			query = query.Where(
				"(LOWER(table_name) LIKE ? OR LOWER(field) LIKE ? OR LOWER(COALESCE(old_value, '')) LIKE ? OR LOWER(COALESCE(new_value, '')) LIKE ?)",
				like, like, like, like,
			)
		}
		if start != nil {
			query = query.Where("create_time >= ?", *start)
		}
		if end != nil {
			query = query.Where("create_time <= ?", *end)
		}
		return query
	}

	if err := build().Count(&result.Total).Error; err != nil {
		return result, err
	}
	var logs []model.SystemLog
	if err := build().
		Select(
			"id",
			"table_name",
			"pk_id",
			"event",
			"field",
			"COALESCE(old_value, '') AS old_value",
			"COALESCE(new_value, '') AS new_value",
			"create_uid",
			"create_time",
		).
		Order("create_time DESC, id DESC").
		Offset((normalized.Page - 1) * normalized.Limit).
		Limit(normalized.Limit).
		Find(&logs).Error; err != nil {
		return result, err
	}
	users, err := loadLogOperatorNames(db, logs)
	if err != nil {
		return result, err
	}
	result.List = make([]LogDTO, 0, len(logs))
	for _, log := range logs {
		result.List = append(result.List, logToDTO(log, users))
	}
	return result, nil
}
