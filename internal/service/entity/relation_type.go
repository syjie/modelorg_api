package entity

import "strings"

// RelationTypeMasterDetail 是主从关系写入和运行时的规范类型。
const RelationTypeMasterDetail = "master_detail"

// MasterDetailRelationTypes 返回需要兼容读取的历史主从关系类型。
func MasterDetailRelationTypes() []string {
	return []string{RelationTypeMasterDetail, "masterDetail", "subform"}
}

// IsMasterDetailRelationType 判断关系类型是否为规范或历史主从写法。
func IsMasterDetailRelationType(relType string) bool {
	return normalizeRelationType(relType) == RelationTypeMasterDetail
}

func normalizeRelationType(relType string) string {
	switch strings.TrimSpace(relType) {
	case "masterDetail", RelationTypeMasterDetail, "subform":
		return RelationTypeMasterDetail
	default:
		return strings.TrimSpace(relType)
	}
}
