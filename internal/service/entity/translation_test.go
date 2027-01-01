package entity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"modelorg-api/internal/config"
)

func TestTranslateDesignText(t *testing.T) {
	t.Run("MyMemory translation and code", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("q") != "设备巡检记录" || r.URL.Query().Get("langpair") != "zh-CN|en" {
				t.Errorf("unexpected request parameters")
			}
			_, _ = w.Write([]byte(`{"responseStatus":200,"responseData":{"translatedText":"Equipment Inspection Record"}}`))
		}))
		defer server.Close()
		result, err := TranslateDesignText(context.Background(), &config.Config{TranslationURL: server.URL, TranslationProvider: "mymemory"}, "设备巡检记录")
		if err != nil || result.Text != "Equipment Inspection Record" || result.Code != "equipment_inspection_record" {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
	t.Run("quota warning is an error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"responseStatus":429,"responseData":{"translatedText":"quota exhausted"}}`))
		}))
		defer server.Close()
		if _, err := TranslateDesignText(context.Background(), &config.Config{TranslationURL: server.URL}, "设备巡检记录"); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("LibreTranslate request", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || body["source"] != "zh" || body["target"] != "en" || body["q"] != "巡检" {
				t.Errorf("unexpected request")
			}
			_, _ = w.Write([]byte(`{"translatedText":"Inspection"}`))
		}))
		defer server.Close()
		result, err := TranslateDesignText(context.Background(), &config.Config{TranslationURL: server.URL, TranslationProvider: "libretranslate"}, "巡检")
		if err != nil || result.Code != "inspection" {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
}
