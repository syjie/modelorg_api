package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type designerQueryTimer struct {
	logger.Interface
	nanos atomic.Int64
}

func (timer *designerQueryTimer) Trace(_ context.Context, start time.Time, _ func() (string, int64), _ error) {
	timer.nanos.Add(time.Since(start).Nanoseconds())
}

func TestDesignerScaleAgainstPostgres(t *testing.T) {
	runDetailSamples(t, true)
}

func measureDesignerScale(t *testing.T, tx *gorm.DB, actor Actor, id int64, input FlowSimulationInput) {
	fields := input.FormJSON["rule"].([]any)
	var rules []any
	for i := 0; i < 98; i++ {
		field := fmt.Sprintf("sample_%d", i)
		fields = append(fields, map[string]any{"field": field, "title": field, "type": "input"})
		if i > 0 && i <= 50 {
			rules = append(rules, map[string]any{"id": fmt.Sprintf("show_%d", i), "name": field, "enabled": true, "priority": i,
				"when": map[string]any{"all": []any{map[string]any{"field": "sample_0", "op": "eq", "value": "yes"}}},
				"then": []any{map[string]any{"target": field, "action": "visible", "value": true}}})
		}
	}
	input.FormJSON["rule"] = fields
	input.FormJSON["designer"] = map[string]any{"rules": rules}
	input.FormData = map[string]any{"sample_0": "yes"}
	input.Details[0].Rows[99].Fields["amount"] = "50.01"
	nodes := input.FlowJSON
	for i := 0; i < 26; i++ {
		key := fmt.Sprintf("approval_%d", i)
		nodes[len(nodes)-2]["nodeTo"] = []string{key}
		nodes = slices.Insert(nodes, len(nodes)-1, map[string]any{"nodeType": 4, "nodeId": key, "nodeName": key, "nodeTo": []string{"end"}, "nodeProperty": nodes[2]["nodeProperty"]})
	}
	input.FlowJSON = nodes
	timer := &designerQueryTimer{Interface: tx.Logger}
	db := tx.Session(&gorm.Session{Logger: timer})
	for _, mode := range []string{"validate", "simulate"} {
		var payload any = input
		if mode == "validate" {
			payload = input.DesignCheckInput
		}
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var elapsed atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			var request FlowSimulationInput
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			var result any
			if mode == "validate" {
				validation, err := ValidateFlowDesign(db, actor, id, request.DesignCheckInput)
				if err != nil || !validation.Valid {
					http.Error(w, fmt.Sprintf("%v %+v", err, validation.Issues), 500)
					return
				}
				result = validation
			} else {
				simulation, err := SimulateFlow(db, actor, id, request)
				if err != nil || simulation.StopReason != "awaiting_action" {
					http.Error(w, fmt.Sprintf("%v %+v", err, simulation), 500)
					return
				}
				result = simulation
			}
			encoded, err := json.Marshal(result)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			elapsed.Store(time.Since(start).Nanoseconds())
			if _, err = w.Write(encoded); err != nil {
				t.Error(err)
			}
		}))
		defer server.Close()
		var total, network, query, compute []int64
		for i := 0; i < 35; i++ {
			timer.nanos.Store(0)
			start := time.Now()
			resp, err := server.Client().Post(server.URL, "application/json", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("%s %v %.800s", mode, err, data)
			}
			duration := time.Since(start).Nanoseconds()
			if i < 5 {
				continue
			}
			total = append(total, duration)
			network = append(network, duration-elapsed.Load())
			query = append(query, timer.nanos.Load())
			compute = append(compute, elapsed.Load()-timer.nanos.Load())
		}
		p95 := func(values []int64) time.Duration { slices.Sort(values); return time.Duration(values[28]) }
		t.Logf("%s P95 total=%s HTTP=%s queries=%s application=%s", mode, p95(total), p95(network), p95(query), p95(compute))
	}
}
