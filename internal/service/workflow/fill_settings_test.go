package workflow

import (
	"errors"
	"reflect"
	"testing"

	"modelorg-api/internal/model"
)

func TestDefaultFillConfig(t *testing.T) {
	cfg := DefaultFillConfig()
	if cfg.Personnel.Scope != "all" || !cfg.Personnel.EnableRelevant || cfg.Personnel.DetailView != "disabled" ||
		cfg.Personnel.AppDetailDownloadScope != "all" || cfg.Personnel.AppDetailDownload || cfg.Personnel.AppDataReport {
		t.Fatalf("personnel defaults mismatch: %+v", cfg.Personnel)
	}
	if cfg.FillSettings.FillTimeLimit != "none" || cfg.FillSettings.DailyLimitUnit != "day" ||
		cfg.FillSettings.EffectiveTime != nil {
		t.Fatalf("fill settings defaults mismatch: %+v", cfg.FillSettings)
	}
	if !cfg.FillSettings.Restrictions.AllowDraft || !cfg.FillSettings.Restrictions.AllowAlbumUpload ||
		cfg.FillSettings.Restrictions.ImageWatermark || cfg.FillSettings.Restrictions.AllowDeleteSubmitted ||
		cfg.FillSettings.Restrictions.AllowAnonymous {
		t.Fatalf("restriction defaults mismatch: %+v", cfg.FillSettings.Restrictions)
	}
	if cfg.SubmitSettings.RedirectType != "system" || cfg.SubmitSettings.SystemPage != "submitted" ||
		cfg.SubmitSettings.RedirectURL != "" {
		t.Fatalf("submit defaults mismatch: %+v", cfg.SubmitSettings)
	}
	if !cfg.PrintSettings.EnableAppDetailPrint {
		t.Fatal("enableAppDetailPrint default should be true")
	}
	if !cfg.RemindSettings.NotifyRelevantOnSubmit || !cfg.RemindSettings.NotifyRelevantOnApproved ||
		!reflect.DeepEqual(cfg.RemindSettings.NotificationMethods, []string{"site", "wecom"}) {
		t.Fatalf("remind defaults mismatch: %+v", cfg.RemindSettings)
	}
	if !cfg.AdvancedSettings.AllowMentionToAddRelevant || cfg.AdvancedSettings.ShowReadRecords ||
		!cfg.AdvancedSettings.AllowSubmitterClosePending || !cfg.AdvancedSettings.AllowSubmitterCopyForm {
		t.Fatalf("advanced defaults mismatch: %+v", cfg.AdvancedSettings)
	}
	if err := ValidateFillConfig(cfg); err != nil {
		t.Fatalf("default fill config should validate: %v", err)
	}
}

func TestFillConfigRoundTrip(t *testing.T) {
	cfg := DefaultFillConfig()
	cfg.Personnel.Scope = "specific"
	cfg.Personnel.ScopeUserIDs = []int64{3}
	cfg.Personnel.ScopeAssigneeList = []FillAssignee{{Type: 4, TargetID: 9, Name: "研发部"}}
	cfg.FillSettings.TotalCount = 8
	cfg.FillSettings.EffectiveTime = &[2]string{"2026-01-01", "2026-12-31"}
	cfg.SubmitSettings.RedirectType = "url"
	cfg.SubmitSettings.RedirectURL = "https://example.com/done"
	cfg.RemindSettings.NotificationMethods = []string{"site", "email"}

	raw, err := fillConfigToMap(cfg)
	if err != nil {
		t.Fatalf("fillConfigToMap error = %v", err)
	}
	got := NormalizeFillConfig(raw)
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("round trip mismatch:\ngot  %+v\nwant %+v", got, cfg)
	}
	if err := ValidateFillConfig(got); err != nil {
		t.Fatalf("round tripped config should validate: %v", err)
	}
}

func TestNormalizeFillConfigModernAndAliases(t *testing.T) {
	raw := map[string]any{
		"personnel": map[string]any{
			"scope":                      "specific",
			"scopeUserIds":               []any{float64(3)},
			"scopeAssigneeList":          []any{map[string]any{"type": float64(2), "targetId": float64(5)}, map[string]any{"type": float64(4), "targetId": "9", "name": "研发部"}},
			"enableRelevant":             false,
			"detailView":                 "specific",
			"detailViewDepartmentIds":    []any{float64(8)},
			"appDetailView":              "specific",
			"appDetailViewUserIds":       []any{float64(7)},
			"appDetailViewDepartmentIds": []any{float64(6)},
			"appDataReport":              true,
		},
		"fillSettings": map[string]any{
			"effectiveTime":  []any{"2026-01-01", "2026-12-31"},
			"fillTimeLimit":  "month",
			"totalCount":     float64(10),
			"perUserLimit":   float64(2),
			"dailyLimit":     float64(3),
			"dailyLimitUnit": "week",
			"restrictions": map[string]any{
				"allowDraft":       false,
				"allowAlbumUpload": false,
				"allowAnonymous":   true,
			},
		},
		"submitSettings": map[string]any{
			"redirectType": "url",
			"redirectUrl":  "https://example.com",
			"systemPage":   "home",
		},
		"printSettings": map[string]any{"enableAppDetailPrint": false},
		"remindSettings": map[string]any{
			"notifyRelevantOnSubmit": false,
			"notificationMethods":    []any{"site", "site", "email"},
		},
		"advancedSettings": map[string]any{"showReadRecords": true},
	}

	cfg := NormalizeFillConfig(raw)
	if cfg.Personnel.Scope != "specific" || cfg.Personnel.EnableRelevant {
		t.Fatalf("personnel = %+v", cfg.Personnel)
	}
	if !reflect.DeepEqual(cfg.Personnel.ScopeUserIDs, []int64{3}) ||
		!reflect.DeepEqual(cfg.Personnel.ScopeDepartmentIDs, []int64{9}) {
		t.Fatalf("scope ids = users %v depts %v", cfg.Personnel.ScopeUserIDs, cfg.Personnel.ScopeDepartmentIDs)
	}
	if len(cfg.Personnel.ScopeAssigneeList) != 2 || cfg.Personnel.ScopeAssigneeList[0].Type != 2 {
		t.Fatalf("scope assignees = %+v", cfg.Personnel.ScopeAssigneeList)
	}
	if !reflect.DeepEqual(cfg.Personnel.DetailViewUserIDs, []int64{}) ||
		!reflect.DeepEqual(cfg.Personnel.DetailViewDepartmentIDs, []int64{8}) {
		t.Fatalf("detail view ids = users %v depts %v", cfg.Personnel.DetailViewUserIDs, cfg.Personnel.DetailViewDepartmentIDs)
	}
	if cfg.Personnel.AppDetailDownloadScope != "specific" ||
		!reflect.DeepEqual(cfg.Personnel.AppDetailDownloadUserIDs, []int64{7}) ||
		!reflect.DeepEqual(cfg.Personnel.AppDetailDownloadDepartmentIDs, []int64{6}) ||
		len(cfg.Personnel.AppDetailDownloadAssigneeList) != 2 {
		t.Fatalf("app download config = %+v", cfg.Personnel)
	}
	if cfg.FillSettings.EffectiveTime == nil || *cfg.FillSettings.EffectiveTime != [2]string{"2026-01-01", "2026-12-31"} {
		t.Fatalf("effectiveTime = %+v", cfg.FillSettings.EffectiveTime)
	}
	if cfg.FillSettings.TotalCount != 10 || cfg.FillSettings.PerUserLimit != 2 || cfg.FillSettings.DailyLimit != 3 ||
		cfg.FillSettings.DailyLimitUnit != "week" || cfg.FillSettings.Restrictions.AllowDraft ||
		cfg.FillSettings.Restrictions.AllowAlbumUpload || !cfg.FillSettings.Restrictions.AllowAnonymous {
		t.Fatalf("fillSettings = %+v", cfg.FillSettings)
	}
	if cfg.SubmitSettings.RedirectType != "url" || cfg.SubmitSettings.RedirectURL != "https://example.com" ||
		cfg.SubmitSettings.SystemPage != "home" {
		t.Fatalf("submitSettings = %+v", cfg.SubmitSettings)
	}
	if cfg.PrintSettings.EnableAppDetailPrint {
		t.Fatal("print enableAppDetailPrint should be false")
	}
	if cfg.RemindSettings.NotifyRelevantOnSubmit ||
		!reflect.DeepEqual(cfg.RemindSettings.NotificationMethods, []string{"site", "email"}) {
		t.Fatalf("remindSettings = %+v", cfg.RemindSettings)
	}
	if !cfg.AdvancedSettings.ShowReadRecords || !cfg.AdvancedSettings.AllowSubmitterCopyForm {
		t.Fatalf("advancedSettings = %+v", cfg.AdvancedSettings)
	}
	if err := ValidateFillConfig(cfg); err != nil {
		t.Fatalf("normalized config should validate: %v", err)
	}
}

func TestNormalizeFillConfigLegacyKeys(t *testing.T) {
	raw := map[string]any{
		"detail_view": map[string]any{
			"view_type":           "specific",
			"viewer_uids":         []any{float64(1)},
			"enable_app_download": true,
			"app_download_type":   "specific",
			"app_download_uids":   []any{float64(2)},
			"enable_app_report":   true,
		},
		"fill": map[string]any{
			"valid_start_time":       "2026-01-01",
			"valid_end_time":         "2026-01-31",
			"fill_time_limit":        "week",
			"form_total_count":       float64(5),
			"max_submit_per_user":    float64(2),
			"period_submit":          map[string]any{"period": "month", "count": float64(4)},
			"allow_draft":            false,
			"allow_mobile_album":     false,
			"image_watermark":        true,
			"allow_delete_submitted": true,
			"allow_anonymous":        true,
		},
		"result_page": map[string]any{"type": "url", "url": "https://legacy.example", "system_page": "my_submit"},
		"print":       map[string]any{"enabled": false},
		"reminder": map[string]any{
			"related_notify_on_fill": false,
			"notification_methods":   []any{"email"},
		},
		"advanced": map[string]any{
			"forward_at_control": false,
			"read_display":       true,
			"close_form":         false,
			"copy_form":          false,
		},
	}

	cfg := NormalizeFillConfig(raw)
	if cfg.Personnel.DetailView != "specific" ||
		!reflect.DeepEqual(cfg.Personnel.DetailViewUserIDs, []int64{1}) ||
		!cfg.Personnel.AppDetailDownload || cfg.Personnel.AppDetailDownloadScope != "specific" ||
		!reflect.DeepEqual(cfg.Personnel.AppDetailDownloadUserIDs, []int64{2}) ||
		!cfg.Personnel.AppDataReport {
		t.Fatalf("legacy detail_view mapping = %+v", cfg.Personnel)
	}
	if cfg.FillSettings.EffectiveTime == nil || *cfg.FillSettings.EffectiveTime != [2]string{"2026-01-01", "2026-01-31"} {
		t.Fatalf("legacy effective time = %+v", cfg.FillSettings.EffectiveTime)
	}
	if cfg.FillSettings.FillTimeLimit != "week" || cfg.FillSettings.TotalCount != 5 ||
		cfg.FillSettings.PerUserLimit != 2 || cfg.FillSettings.DailyLimit != 4 ||
		cfg.FillSettings.DailyLimitUnit != "month" {
		t.Fatalf("legacy fill mapping = %+v", cfg.FillSettings)
	}
	if cfg.FillSettings.Restrictions.AllowDraft || cfg.FillSettings.Restrictions.AllowAlbumUpload ||
		!cfg.FillSettings.Restrictions.ImageWatermark || !cfg.FillSettings.Restrictions.AllowDeleteSubmitted ||
		!cfg.FillSettings.Restrictions.AllowAnonymous {
		t.Fatalf("legacy restrictions = %+v", cfg.FillSettings.Restrictions)
	}
	if cfg.SubmitSettings.RedirectType != "url" || cfg.SubmitSettings.RedirectURL != "https://legacy.example" ||
		cfg.SubmitSettings.SystemPage != "submitted" {
		t.Fatalf("legacy submit mapping = %+v", cfg.SubmitSettings)
	}
	if cfg.PrintSettings.EnableAppDetailPrint {
		t.Fatal("legacy print mapping should disable detail print")
	}
	if cfg.RemindSettings.NotifyRelevantOnSubmit || !cfg.RemindSettings.NotifyRelevantOnApproved ||
		!reflect.DeepEqual(cfg.RemindSettings.NotificationMethods, []string{"email"}) {
		t.Fatalf("legacy remind mapping = %+v", cfg.RemindSettings)
	}
	if cfg.AdvancedSettings.AllowMentionToAddRelevant || !cfg.AdvancedSettings.ShowReadRecords ||
		cfg.AdvancedSettings.AllowSubmitterClosePending || cfg.AdvancedSettings.AllowSubmitterCopyForm {
		t.Fatalf("legacy advanced mapping = %+v", cfg.AdvancedSettings)
	}
}

func TestValidateFillConfig(t *testing.T) {
	if err := ValidateFillConfig(nil); err != nil {
		t.Fatalf("nil config should fall back to defaults: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*FillConfig)
	}{
		{name: "bad scope", mutate: func(c *FillConfig) { c.Personnel.Scope = "dept" }},
		{name: "bad detail view", mutate: func(c *FillConfig) { c.Personnel.DetailView = "dept" }},
		{name: "bad download scope", mutate: func(c *FillConfig) { c.Personnel.AppDetailDownloadScope = "dept" }},
		{name: "specific scope without target", mutate: func(c *FillConfig) { c.Personnel.Scope = "specific" }},
		{name: "specific detail without target", mutate: func(c *FillConfig) { c.Personnel.DetailView = "specific" }},
		{
			name: "specific download without target",
			mutate: func(c *FillConfig) {
				c.Personnel.AppDetailDownload = true
				c.Personnel.AppDetailDownloadScope = "specific"
			},
		},
		{name: "bad fill time limit", mutate: func(c *FillConfig) { c.FillSettings.FillTimeLimit = "year" }},
		{name: "negative total", mutate: func(c *FillConfig) { c.FillSettings.TotalCount = -1 }},
		{name: "negative per user", mutate: func(c *FillConfig) { c.FillSettings.PerUserLimit = -1 }},
		{name: "negative daily", mutate: func(c *FillConfig) { c.FillSettings.DailyLimit = -1 }},
		{name: "empty daily unit", mutate: func(c *FillConfig) { c.FillSettings.DailyLimitUnit = " " }},
		{name: "bad redirect type", mutate: func(c *FillConfig) { c.SubmitSettings.RedirectType = "external" }},
		{
			name: "url redirect missing url",
			mutate: func(c *FillConfig) {
				c.SubmitSettings.RedirectType = "url"
				c.SubmitSettings.RedirectURL = " "
			},
		},
		{name: "bad system page", mutate: func(c *FillConfig) { c.SubmitSettings.SystemPage = "unknown" }},
		{
			name:   "bad notification method",
			mutate: func(c *FillConfig) { c.RemindSettings.NotificationMethods = []string{"sms"} },
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultFillConfig()
			tt.mutate(cfg)
			if err := ValidateFillConfig(cfg); !errors.Is(err, ErrFillJSONInvalid) {
				t.Fatalf("error = %v, want ErrFillJSONInvalid", err)
			}
		})
	}

	emptyMethods := DefaultFillConfig()
	emptyMethods.RemindSettings.NotificationMethods = []string{}
	if err := ValidateFillConfig(emptyMethods); err != nil {
		t.Fatalf("empty notificationMethods should be allowed: %v", err)
	}

	specific := DefaultFillConfig()
	specific.Personnel.Scope = "specific"
	specific.Personnel.ScopeAssigneeList = []FillAssignee{{Type: 4, TargetID: 9}}
	if err := ValidateFillConfig(specific); err != nil {
		t.Fatalf("specific scope with assignee should validate: %v", err)
	}
}

func TestFillConfigRuntimePolicy(t *testing.T) {
	cfg := DefaultFillConfig()
	if !fillAllowsDraft(cfg) || !fillScopeAllows(cfg, 100, 200) {
		t.Fatal("default config should allow draft and all scopes")
	}
	cfg.FillSettings.Restrictions.AllowDraft = false
	if fillAllowsDraft(cfg) {
		t.Fatal("allowDraft=false should disable drafts")
	}
	cfg.Personnel.Scope = "specific"
	cfg.Personnel.ScopeUserIDs = []int64{7}
	cfg.Personnel.ScopeDepartmentIDs = []int64{9}
	cfg.Personnel.ScopeAssigneeList = []FillAssignee{{Type: 1, TargetID: 11}, {Type: 4, TargetID: 12}}
	if !fillScopeAllows(cfg, 7, 99) {
		t.Fatal("specific user scope should allow listed user")
	}
	if !fillScopeAllows(cfg, 100, 9) {
		t.Fatal("specific dept scope should allow listed dept")
	}
	if !fillScopeAllows(cfg, 11, 99) || !fillScopeAllows(cfg, 100, 12) {
		t.Fatal("assignee list should allow listed user/dept")
	}
	if fillScopeAllows(cfg, 99, 99) {
		t.Fatal("unlisted user should be denied")
	}

	def := flowDefWithFill(cfg)
	if err := enforceFillCreatePolicy(def, Actor{UID: 99, DeptID: 99}, true); !errors.Is(err, ErrFillDraftDisabled) {
		t.Fatalf("draft disabled error = %v, want ErrFillDraftDisabled", err)
	}
	if err := enforceFillCreatePolicy(def, Actor{UID: 99, DeptID: 99}, false); !errors.Is(err, ErrFillScopeDenied) {
		t.Fatalf("scope denied error = %v, want ErrFillScopeDenied", err)
	}
	if err := enforceFillCreatePolicy(def, Actor{UID: 7, DeptID: 99}, false); err != nil {
		t.Fatalf("allowed user error = %v", err)
	}
}

func flowDefWithFill(cfg *FillConfig) *model.FlowDefinition {
	raw, _ := fillConfigToMap(cfg)
	def := &model.FlowDefinition{}
	def.FillJSON = raw
	return def
}
