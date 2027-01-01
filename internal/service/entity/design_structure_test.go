package entity

import (
	"database/sql"
	"testing"

	"gorm.io/gorm/migrator"
)

func TestPreparedColumnMatchesArrays(t *testing.T) {
	tests := []struct {
		actual, expected string
		matches          bool
	}{
		{"bigint[]", "bigint[]", true},
		{"_int8", "bigint[]", true},
		{"character varying(64)[]", "varchar(64)[]", true},
		{"_varchar", "varchar(64)[]", true},
		{"character varying(32)[]", "varchar(64)[]", false},
		{"integer[]", "bigint[]", false},
	}
	for _, test := range tests {
		t.Run(test.actual+"/"+test.expected, func(t *testing.T) {
			column := migrator.ColumnType{DataTypeValue: sql.NullString{String: test.actual, Valid: true}}
			if got := preparedColumnMatches(column, Column{Name: "items", DDL: `"items" ` + test.expected}); got != test.matches {
				t.Fatalf("preparedColumnMatches = %v, want %v", got, test.matches)
			}
		})
	}
}
