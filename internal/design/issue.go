package design

// Issue 是实体与流程设计检查共用的可定位问题。
type Issue struct {
	Rule       string `json:"rule"`
	Severity   string `json:"severity"`
	Step       string `json:"step"`
	EntityID   int64  `json:"entity_id,omitempty"`
	FieldID    int64  `json:"field_id,omitempty"`
	Field      string `json:"field,omitempty"`
	LayoutType string `json:"layout_type,omitempty"`
	RelationID int64  `json:"relation_id,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	Path       string `json:"path,omitempty"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// Result 是检查接口的统一返回结构。
type Result struct {
	Valid  bool           `json:"valid"`
	Issues []Issue        `json:"issues"`
	Counts map[string]int `json:"counts"`
}

const (
	SeverityError      = "error"
	SeverityWarning    = "warning"
	SeveritySuggestion = "suggestion"
)

// NormalizeResult 保证即使没有问题时 issues 也序列化为数组。
func NormalizeResult(issues []Issue) Result {
	issues = NormalizeIssues(issues)
	if issues == nil {
		issues = []Issue{}
	}
	counts := map[string]int{
		SeverityError:      0,
		SeverityWarning:    0,
		SeveritySuggestion: 0,
	}
	for _, issue := range issues {
		counts[issue.Severity]++
	}
	return Result{
		Valid:  counts[SeverityError] == 0,
		Issues: issues,
		Counts: counts,
	}
}
