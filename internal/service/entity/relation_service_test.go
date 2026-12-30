package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestRelationCandidateOrdersConfiguredSortFirst(t *testing.T) {
	fields := map[string]model.EntityField{
		"title":  {Field: "title", Type: "input", Status: model.FieldStatusEnabled},
		"amount": {Field: "amount", Type: "number", Status: model.FieldStatusEnabled},
	}
	policy := RuntimeFieldPolicy{Access: map[string]string{
		"title": FieldAccessRead, "amount": FieldAccessRead,
	}}
	orders, err := relationCandidateOrders(
		fields,
		policy,
		"title",
		map[string]any{"field": "amount", "direction": "desc"},
	)
	if err != nil {
		t.Fatalf("relationCandidateOrders error = %v", err)
	}
	if len(orders) != 2 || orders[0] != `"amount" DESC` || orders[1] != "id DESC" {
		t.Fatalf("orders = %#v", orders)
	}
}
