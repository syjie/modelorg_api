package workflow

import (
	"fmt"
	"strings"

	"modelorg-api/internal/model"
)

// FillAssignee 填单设置中的分派对象（1 成员 / 2 角色标签 / 4 部门）。
type FillAssignee struct {
	Type      int    `json:"type"`
	TargetID  int64  `json:"targetId"`
	Name      string `json:"name,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

// FillPersonnel 人员权限与可见范围。
type FillPersonnel struct {
	Scope                          string         `json:"scope"`
	ScopeUserIDs                   []int64        `json:"scopeUserIds"`
	ScopeDepartmentIDs             []int64        `json:"scopeDepartmentIds"`
	ScopeAssigneeList              []FillAssignee `json:"scopeAssigneeList"`
	EnableRelevant                 bool           `json:"enableRelevant"`
	AllowFreeSelectRelevant        bool           `json:"allowFreeSelectRelevant"`
	DefaultRelevantUserIDs         []int64        `json:"defaultRelevantUserIds"`
	DefaultRelevantDepartmentIDs   []int64        `json:"defaultRelevantDepartmentIds"`
	DefaultRelevantAssigneeList    []FillAssignee `json:"defaultRelevantAssigneeList"`
	DetailView                     string         `json:"detailView"`
	DetailViewUserIDs              []int64        `json:"detailViewUserIds"`
	DetailViewDepartmentIDs        []int64        `json:"detailViewDepartmentIds"`
	DetailViewAssigneeList         []FillAssignee `json:"detailViewAssigneeList"`
	AppDetailDownload              bool           `json:"appDetailDownload"`
	AppDetailDownloadScope         string         `json:"appDetailDownloadScope"`
	AppDetailDownloadUserIDs       []int64        `json:"appDetailDownloadUserIds"`
	AppDetailDownloadDepartmentIDs []int64        `json:"appDetailDownloadDepartmentIds"`
	AppDetailDownloadAssigneeList  []FillAssignee `json:"appDetailDownloadAssigneeList"`
	AppDataReport                  bool           `json:"appDataReport"`
}

// FillRestrictions 填写限制开关。
type FillRestrictions struct {
	AllowDraft           bool `json:"allowDraft"`
	AllowAlbumUpload     bool `json:"allowAlbumUpload"`
	ImageWatermark       bool `json:"imageWatermark"`
	AllowDeleteSubmitted bool `json:"allowDeleteSubmitted"`
	AllowAnonymous       bool `json:"allowAnonymous"`
}

// FillSettings 填写时间、次数与限制。
type FillSettings struct {
	EffectiveTime  *[2]string       `json:"effectiveTime"`
	FillTimeLimit  string           `json:"fillTimeLimit"`
	TotalCount     int              `json:"totalCount"`
	PerUserLimit   int              `json:"perUserLimit"`
	DailyLimit     int              `json:"dailyLimit"`
	DailyLimitUnit string           `json:"dailyLimitUnit"`
	Restrictions   FillRestrictions `json:"restrictions"`
}

// FillSubmitSettings 提交后跳转设置。
type FillSubmitSettings struct {
	RedirectType string `json:"redirectType"`
	SystemPage   string `json:"systemPage"`
	RedirectURL  string `json:"redirectUrl"`
}

// FillPrintSettings 打印设置。
type FillPrintSettings struct {
	EnableAppDetailPrint bool `json:"enableAppDetailPrint"`
}

// FillRemindSettings 提醒设置。
type FillRemindSettings struct {
	NotifyRelevantOnSubmit   bool     `json:"notifyRelevantOnSubmit"`
	NotifyRelevantOnApproved bool     `json:"notifyRelevantOnApproved"`
	NotificationMethods      []string `json:"notificationMethods"`
}

// FillAdvancedSettings 高级设置。
type FillAdvancedSettings struct {
	AllowMentionToAddRelevant  bool `json:"allowMentionToAddRelevant"`
	ShowReadRecords            bool `json:"showReadRecords"`
	AllowSubmitterClosePending bool `json:"allowSubmitterClosePending"`
	AllowSubmitterCopyForm     bool `json:"allowSubmitterCopyForm"`
}

// FillConfig 完整填单设置（fill_json）。
type FillConfig struct {
	Personnel        FillPersonnel        `json:"personnel"`
	FillSettings     FillSettings         `json:"fillSettings"`
	SubmitSettings   FillSubmitSettings   `json:"submitSettings"`
	PrintSettings    FillPrintSettings    `json:"printSettings"`
	RemindSettings   FillRemindSettings   `json:"remindSettings"`
	AdvancedSettings FillAdvancedSettings `json:"advancedSettings"`
}

// DefaultFillConfig 返回与参考项目设计器一致的默认填单设置。
func DefaultFillConfig() *FillConfig {
	return &FillConfig{
		Personnel: FillPersonnel{
			Scope:                          "all",
			ScopeUserIDs:                   []int64{},
			ScopeDepartmentIDs:             []int64{},
			ScopeAssigneeList:              []FillAssignee{},
			EnableRelevant:                 true,
			AllowFreeSelectRelevant:        false,
			DefaultRelevantUserIDs:         []int64{},
			DefaultRelevantDepartmentIDs:   []int64{},
			DefaultRelevantAssigneeList:    []FillAssignee{},
			DetailView:                     "disabled",
			DetailViewUserIDs:              []int64{},
			DetailViewDepartmentIDs:        []int64{},
			DetailViewAssigneeList:         []FillAssignee{},
			AppDetailDownload:              false,
			AppDetailDownloadScope:         "all",
			AppDetailDownloadUserIDs:       []int64{},
			AppDetailDownloadDepartmentIDs: []int64{},
			AppDetailDownloadAssigneeList:  []FillAssignee{},
			AppDataReport:                  false,
		},
		FillSettings: FillSettings{
			EffectiveTime:  nil,
			FillTimeLimit:  "none",
			TotalCount:     0,
			PerUserLimit:   0,
			DailyLimit:     0,
			DailyLimitUnit: "day",
			Restrictions: FillRestrictions{
				AllowDraft:           true,
				AllowAlbumUpload:     true,
				ImageWatermark:       false,
				AllowDeleteSubmitted: false,
				AllowAnonymous:       false,
			},
		},
		SubmitSettings: FillSubmitSettings{
			RedirectType: "system",
			SystemPage:   "submitted",
			RedirectURL:  "",
		},
		PrintSettings: FillPrintSettings{
			EnableAppDetailPrint: true,
		},
		RemindSettings: FillRemindSettings{
			NotifyRelevantOnSubmit:   true,
			NotifyRelevantOnApproved: true,
			NotificationMethods:      []string{"site", "wecom"},
		},
		AdvancedSettings: FillAdvancedSettings{
			AllowMentionToAddRelevant:  true,
			ShowReadRecords:            false,
			AllowSubmitterClosePending: true,
			AllowSubmitterCopyForm:     true,
		},
	}
}

func nestedMap(m map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if sub, ok := asMap(m[key]); ok {
			return sub
		}
	}
	return nil
}

func assigneesFromAny(v any) []FillAssignee {
	items, ok := asSlice(v)
	if !ok {
		return []FillAssignee{}
	}
	out := make([]FillAssignee, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		m, ok := asMap(item)
		if !ok {
			continue
		}
		typ, ok := intOf(m["type"])
		if !ok || typ == 0 {
			typ = 1
		}
		if typ != 1 && typ != 2 && typ != 4 {
			continue
		}
		target, ok := int64Of(firstNonNil(m["targetId"], m["target_id"], m["id"]))
		if !ok || target <= 0 {
			continue
		}
		key := fmt.Sprintf("%d:%d", typ, target)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		itemOut := FillAssignee{
			Type:     typ,
			TargetID: target,
			Name:     firstString(m, "name", "label", "userName"),
		}
		if u, ok := stringOf(m["avatarUrl"]); ok {
			itemOut.AvatarURL = u
		}
		out = append(out, itemOut)
	}
	return out
}

func firstNonNil(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func assigneesFromIDs(ids []int64, typ int) []FillAssignee {
	out := make([]FillAssignee, 0, len(ids))
	for _, id := range uniquePositiveIDs(ids) {
		out = append(out, FillAssignee{Type: typ, TargetID: id})
	}
	return out
}

func idsFromAssignees(list []FillAssignee, typ int) []int64 {
	ids := make([]int64, 0, len(list))
	for _, item := range list {
		if item.Type == typ && item.TargetID > 0 {
			ids = append(ids, item.TargetID)
		}
	}
	return uniquePositiveIDs(ids)
}

func existingIDList(m map[string]any, keys ...string) ([]int64, bool) {
	for _, key := range keys {
		if v, exists := m[key]; exists {
			if _, ok := asSlice(v); ok {
				return parseIDList(v), true
			}
		}
	}
	return nil, false
}

func readBoolMap(m map[string]any, keys []string, def bool) bool {
	for _, key := range keys {
		if v, exists := m[key]; exists {
			if b, ok := boolOf(v); ok {
				return b
			}
		}
	}
	return def
}

func normalizeNotificationMethods(v any, fallback []string) []string {
	items, ok := asSlice(v)
	if !ok {
		if raw, ok := v.([]string); ok {
			items = make([]any, len(raw))
			for i := range raw {
				items[i] = raw[i]
			}
		} else {
			return append([]string{}, fallback...)
		}
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if s, ok := stringOf(item); ok {
			if _, exists := seen[s]; exists {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func normalizeEffectiveTime(v any) *[2]string {
	if v == nil {
		return nil
	}
	items, ok := asSlice(v)
	if !ok || len(items) == 0 {
		return nil
	}
	start := ""
	end := ""
	if len(items) > 0 && items[0] != nil {
		start = strings.TrimSpace(fmt.Sprintf("%v", items[0]))
	}
	if len(items) > 1 && items[1] != nil {
		end = strings.TrimSpace(fmt.Sprintf("%v", items[1]))
	}
	if start == "" && end == "" {
		return nil
	}
	return &[2]string{start, end}
}

// NormalizeFillConfig 归一化 fill_json，补齐缺省并兼容参考项目旧键。
func NormalizeFillConfig(raw map[string]any) *FillConfig {
	cfg := DefaultFillConfig()
	if len(raw) == 0 {
		return cfg
	}

	personnel := nestedMap(raw, "personnel")
	legacyDetail := nestedMap(raw, "detail_view")
	fill := nestedMap(raw, "fill")
	legacyResult := nestedMap(raw, "result_page")
	legacyPrint := nestedMap(raw, "print")
	legacyReminder := nestedMap(raw, "reminder")
	legacyAdvanced := nestedMap(raw, "advanced")

	if personnel != nil {
		if v := firstString(personnel, "scope", "fill_scope_type", "fillScopeType"); v != "" {
			cfg.Personnel.Scope = v
		}
		userIDs, hasUsers := existingIDList(personnel, "scopeUserIds", "fill_uids")
		deptIDs, hasDepts := existingIDList(personnel, "scopeDepartmentIds", "fill_dept_ids")
		list := assigneesFromAny(personnel["scopeAssigneeList"])
		if len(list) == 0 {
			if hasUsers {
				list = append(list, assigneesFromIDs(userIDs, 1)...)
			}
			if hasDepts {
				list = append(list, assigneesFromIDs(deptIDs, 4)...)
			}
		}
		if !hasUsers {
			userIDs = idsFromAssignees(list, 1)
		}
		if !hasDepts {
			deptIDs = idsFromAssignees(list, 4)
		}
		cfg.Personnel.ScopeUserIDs = userIDs
		cfg.Personnel.ScopeDepartmentIDs = deptIDs
		cfg.Personnel.ScopeAssigneeList = list

		cfg.Personnel.EnableRelevant = readBoolMap(personnel, []string{"enableRelevant", "enable_related_person"}, cfg.Personnel.EnableRelevant)
		cfg.Personnel.AllowFreeSelectRelevant = readBoolMap(personnel, []string{"allowFreeSelectRelevant", "allow_free_select_relevant"}, cfg.Personnel.AllowFreeSelectRelevant)

		relUserIDs, hasRelUsers := existingIDList(personnel, "defaultRelevantUserIds", "default_relevant_user_ids")
		relDeptIDs, hasRelDepts := existingIDList(personnel, "defaultRelevantDepartmentIds", "default_relevant_department_ids")
		relList := assigneesFromAny(personnel["defaultRelevantAssigneeList"])
		if len(relList) == 0 {
			if hasRelUsers {
				relList = append(relList, assigneesFromIDs(relUserIDs, 1)...)
			}
			if hasRelDepts {
				relList = append(relList, assigneesFromIDs(relDeptIDs, 4)...)
			}
		}
		if !hasRelUsers {
			relUserIDs = idsFromAssignees(relList, 1)
		}
		if !hasRelDepts {
			relDeptIDs = idsFromAssignees(relList, 4)
		}
		cfg.Personnel.DefaultRelevantUserIDs = relUserIDs
		cfg.Personnel.DefaultRelevantDepartmentIDs = relDeptIDs
		cfg.Personnel.DefaultRelevantAssigneeList = relList

		if v := firstString(personnel, "detailView"); v != "" {
			cfg.Personnel.DetailView = v
		}
		viewUserIDs, hasViewUsers := existingIDList(personnel, "detailViewUserIds")
		viewDeptIDs, hasViewDepts := existingIDList(personnel, "detailViewDepartmentIds")
		viewList := assigneesFromAny(personnel["detailViewAssigneeList"])
		if len(viewList) == 0 {
			if hasViewUsers {
				viewList = append(viewList, assigneesFromIDs(viewUserIDs, 1)...)
			}
			if hasViewDepts {
				viewList = append(viewList, assigneesFromIDs(viewDeptIDs, 4)...)
			}
		}
		if !hasViewUsers {
			viewUserIDs = idsFromAssignees(viewList, 1)
		}
		if !hasViewDepts {
			viewDeptIDs = idsFromAssignees(viewList, 4)
		}
		cfg.Personnel.DetailViewUserIDs = viewUserIDs
		cfg.Personnel.DetailViewDepartmentIDs = viewDeptIDs
		cfg.Personnel.DetailViewAssigneeList = viewList

		if v := firstString(personnel, "appDetailDownloadScope", "appDetailView"); v != "" {
			cfg.Personnel.AppDetailDownloadScope = v
		}
		downloadUserIDs, hasDownloadUsers := existingIDList(personnel, "appDetailDownloadUserIds", "appDetailViewUserIds")
		downloadDeptIDs, hasDownloadDepts := existingIDList(personnel, "appDetailDownloadDepartmentIds", "appDetailViewDepartmentIds")
		downloadList := assigneesFromAny(firstNonNil(personnel["appDetailDownloadAssigneeList"], personnel["appDetailViewAssigneeList"]))
		if len(downloadList) == 0 {
			if hasDownloadUsers {
				downloadList = append(downloadList, assigneesFromIDs(downloadUserIDs, 1)...)
			}
			if hasDownloadDepts {
				downloadList = append(downloadList, assigneesFromIDs(downloadDeptIDs, 4)...)
			}
		}
		if !hasDownloadUsers {
			downloadUserIDs = idsFromAssignees(downloadList, 1)
		}
		if !hasDownloadDepts {
			downloadDeptIDs = idsFromAssignees(downloadList, 4)
		}
		cfg.Personnel.AppDetailDownloadUserIDs = downloadUserIDs
		cfg.Personnel.AppDetailDownloadDepartmentIDs = downloadDeptIDs
		cfg.Personnel.AppDetailDownloadAssigneeList = downloadList
		cfg.Personnel.AppDetailDownload = readBoolMap(personnel, []string{"appDetailDownload", "enable_app_download"}, cfg.Personnel.AppDetailDownload)
		cfg.Personnel.AppDataReport = readBoolMap(personnel, []string{"appDataReport", "enable_app_report"}, cfg.Personnel.AppDataReport)
	}

	if legacyDetail != nil {
		switch firstString(legacyDetail, "view_type", "viewType") {
		case "none":
			if !hasMapKey(raw, "personnel") {
				cfg.Personnel.DetailView = "disabled"
			}
		case "all", "specific":
			if !hasMapKey(raw, "personnel") {
				cfg.Personnel.DetailView = firstString(legacyDetail, "view_type", "viewType")
			}
		}
		if !hasMapKey(raw, "personnel") {
			cfg.Personnel.DetailViewUserIDs = parseIDList(legacyDetail["viewer_uids"])
			cfg.Personnel.DetailViewDepartmentIDs = parseIDList(legacyDetail["viewer_dept_ids"])
			cfg.Personnel.AppDetailDownload = readBoolMap(legacyDetail, []string{"enable_app_download"}, false)
			if typ := firstString(legacyDetail, "app_download_type"); typ == "specific" {
				cfg.Personnel.AppDetailDownloadScope = "specific"
			}
			cfg.Personnel.AppDetailDownloadUserIDs = parseIDList(legacyDetail["app_download_uids"])
			cfg.Personnel.AppDetailDownloadDepartmentIDs = parseIDList(legacyDetail["app_download_dept_ids"])
			cfg.Personnel.AppDataReport = readBoolMap(legacyDetail, []string{"enable_app_report"}, false)
		}
	}

	fillSettings := nestedMap(raw, "fillSettings")
	if fillSettings != nil {
		if v, exists := fillSettings["effectiveTime"]; exists {
			cfg.FillSettings.EffectiveTime = normalizeEffectiveTime(v)
		}
		if v := firstString(fillSettings, "fillTimeLimit"); v != "" {
			cfg.FillSettings.FillTimeLimit = v
		}
		if n, ok := intOf(fillSettings["totalCount"]); ok {
			cfg.FillSettings.TotalCount = n
		}
		if n, ok := intOf(fillSettings["perUserLimit"]); ok {
			cfg.FillSettings.PerUserLimit = n
		}
		if n, ok := intOf(fillSettings["dailyLimit"]); ok {
			cfg.FillSettings.DailyLimit = n
		}
		if v := firstString(fillSettings, "dailyLimitUnit"); v != "" {
			cfg.FillSettings.DailyLimitUnit = v
		}
		restrictions := nestedMap(fillSettings, "restrictions")
		if restrictions != nil {
			cfg.FillSettings.Restrictions.AllowDraft = readBoolMap(restrictions, []string{"allowDraft"}, cfg.FillSettings.Restrictions.AllowDraft)
			cfg.FillSettings.Restrictions.AllowAlbumUpload = readBoolMap(restrictions, []string{"allowAlbumUpload", "allowMobileAlbum"}, cfg.FillSettings.Restrictions.AllowAlbumUpload)
			cfg.FillSettings.Restrictions.ImageWatermark = readBoolMap(restrictions, []string{"imageWatermark"}, cfg.FillSettings.Restrictions.ImageWatermark)
			cfg.FillSettings.Restrictions.AllowDeleteSubmitted = readBoolMap(restrictions, []string{"allowDeleteSubmitted"}, cfg.FillSettings.Restrictions.AllowDeleteSubmitted)
			cfg.FillSettings.Restrictions.AllowAnonymous = readBoolMap(restrictions, []string{"allowAnonymous"}, cfg.FillSettings.Restrictions.AllowAnonymous)
		}
		cfg.FillSettings.Restrictions.AllowDraft = readBoolMap(fillSettings, []string{"allowDraft"}, cfg.FillSettings.Restrictions.AllowDraft)
		cfg.FillSettings.Restrictions.AllowAlbumUpload = readBoolMap(fillSettings, []string{"allowAlbumUpload", "allowMobileAlbum"}, cfg.FillSettings.Restrictions.AllowAlbumUpload)
	}

	if fill != nil {
		start := firstString(fill, "valid_start_time")
		end := firstString(fill, "valid_end_time")
		if start != "" || end != "" {
			cfg.FillSettings.EffectiveTime = &[2]string{start, end}
		}
		if v := firstString(fill, "fill_time_limit"); v != "" {
			cfg.FillSettings.FillTimeLimit = v
		}
		if n, ok := intOf(fill["form_total_count"]); ok {
			cfg.FillSettings.TotalCount = n
		}
		if n, ok := intOf(fill["max_submit_per_user"]); ok {
			cfg.FillSettings.PerUserLimit = n
		}
		period := nestedMap(fill, "period_submit")
		if period != nil {
			if v := firstString(period, "period"); v != "" {
				cfg.FillSettings.DailyLimitUnit = v
			}
			if n, ok := intOf(period["count"]); ok {
				cfg.FillSettings.DailyLimit = n
			}
		}
		cfg.FillSettings.Restrictions.AllowDraft = readBoolMap(fill, []string{"allow_draft"}, cfg.FillSettings.Restrictions.AllowDraft)
		cfg.FillSettings.Restrictions.AllowAlbumUpload = readBoolMap(fill, []string{"allow_mobile_album", "allow_album_upload"}, cfg.FillSettings.Restrictions.AllowAlbumUpload)
		cfg.FillSettings.Restrictions.ImageWatermark = readBoolMap(fill, []string{"image_watermark"}, cfg.FillSettings.Restrictions.ImageWatermark)
		cfg.FillSettings.Restrictions.AllowDeleteSubmitted = readBoolMap(fill, []string{"allow_delete_submitted"}, cfg.FillSettings.Restrictions.AllowDeleteSubmitted)
		cfg.FillSettings.Restrictions.AllowAnonymous = readBoolMap(fill, []string{"allow_anonymous"}, cfg.FillSettings.Restrictions.AllowAnonymous)
	}

	submitSettings := nestedMap(raw, "submitSettings")
	if submitSettings != nil {
		if v := firstString(submitSettings, "redirectType"); v != "" {
			cfg.SubmitSettings.RedirectType = v
		}
		if v := firstString(submitSettings, "systemPage"); v != "" {
			cfg.SubmitSettings.SystemPage = v
		}
		if v, ok := stringOf(submitSettings["redirectUrl"]); ok {
			cfg.SubmitSettings.RedirectURL = v
		}
	}
	if legacyResult != nil {
		if v := firstString(legacyResult, "type"); v != "" {
			cfg.SubmitSettings.RedirectType = v
		}
		if v := firstString(legacyResult, "system_page"); v != "" {
			if v == "my_submit" {
				v = "submitted"
			}
			cfg.SubmitSettings.SystemPage = v
		}
		if v, ok := stringOf(legacyResult["url"]); ok {
			cfg.SubmitSettings.RedirectURL = v
		}
	}

	printSettings := nestedMap(raw, "printSettings")
	if printSettings != nil {
		cfg.PrintSettings.EnableAppDetailPrint = readBoolMap(printSettings, []string{"enableAppDetailPrint"}, cfg.PrintSettings.EnableAppDetailPrint)
	}
	if legacyPrint != nil {
		cfg.PrintSettings.EnableAppDetailPrint = readBoolMap(legacyPrint, []string{"enabled"}, cfg.PrintSettings.EnableAppDetailPrint)
	}

	remindSettings := nestedMap(raw, "remindSettings")
	if remindSettings != nil {
		cfg.RemindSettings.NotifyRelevantOnSubmit = readBoolMap(remindSettings, []string{"notifyRelevantOnSubmit"}, cfg.RemindSettings.NotifyRelevantOnSubmit)
		cfg.RemindSettings.NotifyRelevantOnApproved = readBoolMap(remindSettings, []string{"notifyRelevantOnApproved"}, cfg.RemindSettings.NotifyRelevantOnApproved)
		if v, exists := remindSettings["notificationMethods"]; exists {
			cfg.RemindSettings.NotificationMethods = normalizeNotificationMethods(v, cfg.RemindSettings.NotificationMethods)
		}
	}
	if legacyReminder != nil {
		if !hasMapKey(raw, "remindSettings") {
			cfg.RemindSettings.NotifyRelevantOnSubmit = readBoolMap(legacyReminder, []string{"related_notify_on_fill", "notify_relevant_on_submit"}, true)
			cfg.RemindSettings.NotifyRelevantOnApproved = readBoolMap(legacyReminder, []string{"related_notify_on_done", "notify_relevant_on_approved"}, true)
			if v, exists := legacyReminder["notification_methods"]; exists {
				cfg.RemindSettings.NotificationMethods = normalizeNotificationMethods(v, cfg.RemindSettings.NotificationMethods)
			}
		}
	}

	advancedSettings := nestedMap(raw, "advancedSettings")
	if advancedSettings != nil {
		cfg.AdvancedSettings.AllowMentionToAddRelevant = readBoolMap(advancedSettings, []string{"allowMentionToAddRelevant"}, cfg.AdvancedSettings.AllowMentionToAddRelevant)
		cfg.AdvancedSettings.ShowReadRecords = readBoolMap(advancedSettings, []string{"showReadRecords"}, cfg.AdvancedSettings.ShowReadRecords)
		cfg.AdvancedSettings.AllowSubmitterClosePending = readBoolMap(advancedSettings, []string{"allowSubmitterClosePending"}, cfg.AdvancedSettings.AllowSubmitterClosePending)
		cfg.AdvancedSettings.AllowSubmitterCopyForm = readBoolMap(advancedSettings, []string{"allowSubmitterCopyForm"}, cfg.AdvancedSettings.AllowSubmitterCopyForm)
	}
	if legacyAdvanced != nil && advancedSettings == nil {
		cfg.AdvancedSettings.AllowMentionToAddRelevant = readBoolMap(legacyAdvanced, []string{"forward_at_control"}, cfg.AdvancedSettings.AllowMentionToAddRelevant)
		cfg.AdvancedSettings.ShowReadRecords = readBoolMap(legacyAdvanced, []string{"read_display"}, cfg.AdvancedSettings.ShowReadRecords)
		cfg.AdvancedSettings.AllowSubmitterClosePending = readBoolMap(legacyAdvanced, []string{"close_form"}, cfg.AdvancedSettings.AllowSubmitterClosePending)
		cfg.AdvancedSettings.AllowSubmitterCopyForm = readBoolMap(legacyAdvanced, []string{"copy_form"}, cfg.AdvancedSettings.AllowSubmitterCopyForm)
	}

	return cfg
}

func hasMapKey(m map[string]any, key string) bool {
	_, ok := m[key]
	return ok
}

func hasAnyID(ids []int64, list []FillAssignee, typ int, target int64) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	for _, item := range list {
		if item.Type == typ && item.TargetID == target {
			return true
		}
	}
	return false
}

func fillPersonnelHasTarget(p FlatPersonnelCheck) bool {
	return len(p.Users) > 0 || len(p.Depts) > 0 || len(p.Assignees) > 0
}

// FlatPersonnelCheck 便于统一检查范围字段。
type FlatPersonnelCheck struct {
	Users     []int64
	Depts     []int64
	Assignees []FillAssignee
}

// ValidateFillConfig 校验填单设置枚举、范围与跳转配置。
func ValidateFillConfig(cfg *FillConfig) error {
	if cfg == nil {
		cfg = DefaultFillConfig()
	}
	switch cfg.Personnel.Scope {
	case "all", "specific":
	default:
		return fmt.Errorf("%w：personnel.scope 不合法 (%s)", ErrFillJSONInvalid, cfg.Personnel.Scope)
	}
	switch cfg.Personnel.DetailView {
	case "disabled", "all", "specific":
	default:
		return fmt.Errorf("%w：personnel.detailView 不合法 (%s)", ErrFillJSONInvalid, cfg.Personnel.DetailView)
	}
	switch cfg.Personnel.AppDetailDownloadScope {
	case "all", "specific":
	default:
		return fmt.Errorf("%w：personnel.appDetailDownloadScope 不合法 (%s)", ErrFillJSONInvalid, cfg.Personnel.AppDetailDownloadScope)
	}
	if cfg.Personnel.Scope == "specific" {
		if !fillPersonnelHasTarget(FlatPersonnelCheck{
			Users: cfg.Personnel.ScopeUserIDs, Depts: cfg.Personnel.ScopeDepartmentIDs, Assignees: cfg.Personnel.ScopeAssigneeList,
		}) {
			return fmt.Errorf("%w：fill_scope=specific 时必须配置用户或部门", ErrFillJSONInvalid)
		}
	}
	if cfg.Personnel.DetailView == "specific" {
		if !fillPersonnelHasTarget(FlatPersonnelCheck{
			Users: cfg.Personnel.DetailViewUserIDs, Depts: cfg.Personnel.DetailViewDepartmentIDs, Assignees: cfg.Personnel.DetailViewAssigneeList,
		}) {
			return fmt.Errorf("%w：detailView=specific 时必须配置用户或部门", ErrFillJSONInvalid)
		}
	}
	if cfg.Personnel.AppDetailDownload && cfg.Personnel.AppDetailDownloadScope == "specific" {
		if !fillPersonnelHasTarget(FlatPersonnelCheck{
			Users:     cfg.Personnel.AppDetailDownloadUserIDs,
			Depts:     cfg.Personnel.AppDetailDownloadDepartmentIDs,
			Assignees: cfg.Personnel.AppDetailDownloadAssigneeList,
		}) {
			return fmt.Errorf("%w：appDetailDownloadScope=specific 时必须配置用户或部门", ErrFillJSONInvalid)
		}
	}
	switch cfg.FillSettings.FillTimeLimit {
	case "none", "day", "week", "month":
	default:
		return fmt.Errorf("%w：fillTimeLimit 不合法 (%s)", ErrFillJSONInvalid, cfg.FillSettings.FillTimeLimit)
	}
	if cfg.FillSettings.TotalCount < 0 || cfg.FillSettings.PerUserLimit < 0 || cfg.FillSettings.DailyLimit < 0 {
		return fmt.Errorf("%w：填写次数限制不能为负数", ErrFillJSONInvalid)
	}
	if strings.TrimSpace(cfg.FillSettings.DailyLimitUnit) == "" || len([]rune(cfg.FillSettings.DailyLimitUnit)) > 16 {
		return fmt.Errorf("%w：dailyLimitUnit 不合法", ErrFillJSONInvalid)
	}
	switch cfg.SubmitSettings.RedirectType {
	case "system", "url":
	default:
		return fmt.Errorf("%w：submitSettings.redirectType 不合法 (%s)", ErrFillJSONInvalid, cfg.SubmitSettings.RedirectType)
	}
	switch cfg.SubmitSettings.SystemPage {
	case "home", "todo", "submitted", "quickStart", "fillPage", "formDetail":
	default:
		return fmt.Errorf("%w：submitSettings.systemPage 不合法 (%s)", ErrFillJSONInvalid, cfg.SubmitSettings.SystemPage)
	}
	if cfg.SubmitSettings.RedirectType == "url" && strings.TrimSpace(cfg.SubmitSettings.RedirectURL) == "" {
		return fmt.Errorf("%w：redirectType=url 时 redirectUrl 必填", ErrFillJSONInvalid)
	}
	for _, method := range cfg.RemindSettings.NotificationMethods {
		switch method {
		case "site", "wecom", "email":
		default:
			return fmt.Errorf("%w：notificationMethods 含不支持的值 (%s)", ErrFillJSONInvalid, method)
		}
	}
	return nil
}

func fillConfigToMap(cfg *FillConfig) (map[string]any, error) {
	if cfg == nil {
		cfg = DefaultFillConfig()
	}
	return mapFromStruct(cfg)
}

// fillConfigForDefinition 读取流程填单设置；空/旧配置回退到默认值。
func fillConfigForDefinition(def *model.FlowDefinition) *FillConfig {
	if def == nil {
		return DefaultFillConfig()
	}
	return NormalizeFillConfig(def.FillJSON)
}

func fillAllowsDraft(cfg *FillConfig) bool {
	if cfg == nil {
		return true
	}
	return cfg.FillSettings.Restrictions.AllowDraft
}

func fillScopeAllows(cfg *FillConfig, uid, deptID int64) bool {
	if cfg == nil || cfg.Personnel.Scope != "specific" {
		return true
	}
	if hasAnyID(cfg.Personnel.ScopeUserIDs, cfg.Personnel.ScopeAssigneeList, 1, uid) {
		return true
	}
	if deptID > 0 && hasAnyID(cfg.Personnel.ScopeDepartmentIDs, cfg.Personnel.ScopeAssigneeList, 4, deptID) {
		return true
	}
	return false
}

func enforceFillCreatePolicy(def *model.FlowDefinition, actor Actor, draft bool) error {
	cfg := fillConfigForDefinition(def)
	if draft && !fillAllowsDraft(cfg) {
		return ErrFillDraftDisabled
	}
	if !fillScopeAllows(cfg, actor.UID, actor.DeptID) {
		return ErrFillScopeDenied
	}
	return nil
}
