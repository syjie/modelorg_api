package design

import (
	"sort"
	"strconv"
	"strings"
)

var issueStepOrder = map[string]int{
	"base":        0,
	"fields":      1,
	"relations":   2,
	"layout":      3,
	"permissions": 4,
	"form":        5,
	"fill":        6,
	"node":        7,
	"flow":        8,
	"cross":       9,
	"runtime":     10,
}

// NormalizeIssues 去重并按严重度、配置顺序、画布位置和稳定对象标识排序。
func NormalizeIssues(issues []Issue) []Issue {
	seen := make(map[string]struct{}, len(issues))
	result := make([]Issue, 0, len(issues))
	for _, issue := range issues {
		key := strings.Join([]string{
			issue.Rule,
			issue.Step,
			strconv.FormatInt(issue.EntityID, 10),
			issue.LayoutType,
			strconv.FormatInt(issue.RelationID, 10),
			issue.NodeID,
			strconv.FormatInt(issue.FieldID, 10),
			issue.Field,
			issue.Path,
		}, "\x00")
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, issue)
	}
	severityOrder := map[string]int{
		SeverityError:      0,
		SeverityWarning:    1,
		SeveritySuggestion: 2,
	}
	stepRank := func(step string) int {
		if rank, exists := issueStepOrder[step]; exists {
			return rank
		}
		return len(issueStepOrder)
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.Severity != right.Severity {
			return severityOrder[left.Severity] < severityOrder[right.Severity]
		}
		if leftRank, rightRank := stepRank(left.Step), stepRank(right.Step); leftRank != rightRank {
			return leftRank < rightRank
		}
		if naturalCompare(left.Path, right.Path) != 0 {
			return naturalCompare(left.Path, right.Path) < 0
		}
		if naturalCompare(left.NodeID, right.NodeID) != 0 {
			return naturalCompare(left.NodeID, right.NodeID) < 0
		}
		if left.Rule != right.Rule {
			return left.Rule < right.Rule
		}
		if naturalCompare(left.Field, right.Field) != 0 {
			return naturalCompare(left.Field, right.Field) < 0
		}
		if left.FieldID != right.FieldID {
			return left.FieldID < right.FieldID
		}
		if left.RelationID != right.RelationID {
			return left.RelationID < right.RelationID
		}
		if left.LayoutType != right.LayoutType {
			return left.LayoutType < right.LayoutType
		}
		return left.EntityID < right.EntityID
	})
	return result
}

func naturalCompare(left, right string) int {
	for left != "" && right != "" {
		leftNumber := left[0] >= '0' && left[0] <= '9'
		rightNumber := right[0] >= '0' && right[0] <= '9'
		if !leftNumber || !rightNumber {
			if left[0] < right[0] {
				return -1
			}
			if left[0] > right[0] {
				return 1
			}
			left, right = left[1:], right[1:]
			continue
		}
		leftEnd, rightEnd := 0, 0
		for leftEnd < len(left) && left[leftEnd] >= '0' && left[leftEnd] <= '9' {
			leftEnd++
		}
		for rightEnd < len(right) && right[rightEnd] >= '0' && right[rightEnd] <= '9' {
			rightEnd++
		}
		leftDigits := strings.TrimLeft(left[:leftEnd], "0")
		rightDigits := strings.TrimLeft(right[:rightEnd], "0")
		if leftDigits == "" {
			leftDigits = "0"
		}
		if rightDigits == "" {
			rightDigits = "0"
		}
		if len(leftDigits) != len(rightDigits) {
			if len(leftDigits) < len(rightDigits) {
				return -1
			}
			return 1
		}
		if leftDigits != rightDigits {
			if leftDigits < rightDigits {
				return -1
			}
			return 1
		}
		left, right = left[leftEnd:], right[rightEnd:]
	}
	if len(left) < len(right) {
		return -1
	}
	if len(left) > len(right) {
		return 1
	}
	return 0
}
