package entity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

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
		if err != nil || result.Code != "equipment_inspection_record" {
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

func TestTranslateDesignTextFallback(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/mymemory":
			_, _ = w.Write([]byte(`{"responseStatus":429,"responseData":{"translatedText":"quota exhausted"}}`))
		case "/lingva/auto/en/工装归还/地点":
			if r.Method != http.MethodGet || r.URL.EscapedPath() != "/lingva/auto/en/%E5%B7%A5%E8%A3%85%E5%BD%92%E8%BF%98%2F%E5%9C%B0%E7%82%B9" {
				t.Errorf("unexpected Lingva request: %s", r.URL.EscapedPath())
			}
			_, _ = w.Write([]byte(`{"translation":"工装归还地点"}`))
		case "/libre":
			if r.Method != http.MethodPost {
				t.Errorf("expected POST for LibreTranslate")
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["q"] != "工装归还/地点" || body["api_key"] != "" {
				t.Errorf("unexpected fallback parameters")
			}
			_, _ = w.Write([]byte(`{"translatedText":"Tooling Return Location"}`))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.Error(w, "unexpected endpoint", http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	cfg := &config.Config{
		TranslationProvider:  "mymemory",
		TranslationURL:       server.URL + "/mymemory",
		TranslationAPIKey:    "primary-test-key",
		TranslationFallbacks: "lingva=" + server.URL + "/lingva,libretranslate=" + server.URL + "/libre,libretranslate=" + server.URL + "/unused",
	}
	result, err := TranslateDesignText(context.Background(), cfg, "工装归还/地点")
	if err != nil || result.Code != "tooling_return_location" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	// 第二次请求跳过已达到限额的首选服务。
	result, err = TranslateDesignText(context.Background(), cfg, "工装归还/地点")
	if err != nil || result.Code != "tooling_return_location" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/mymemory", "/lingva/auto/en/工装归还/地点", "/libre", "/lingva/auto/en/工装归还/地点", "/libre"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%v, want %v", calls, want)
	}
}

func TestTranslateDesignTextOfficialProviders(t *testing.T) {
	t.Run("Azure", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var data []map[string]string
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil || len(data) != 1 || data[0]["Text"] != "设备巡检" ||
				r.Method != http.MethodPost || r.URL.Query().Get("api-version") != "3.0" || r.URL.Query().Get("to") != "en" ||
				r.Header.Get("Ocp-Apim-Subscription-Key") != "test-key" || r.Header.Get("Ocp-Apim-Subscription-Region") != "test-region" {
				t.Errorf("unexpected Azure request")
			}
			_, _ = w.Write([]byte(`[{"translations":[{"text":"Equipment Inspection","to":"en"}]}]`))
		}))
		defer server.Close()
		result, err := TranslateDesignText(context.Background(), &config.Config{
			TranslationProvider: "azure", TranslationURL: server.URL, TranslationAPIKey: "test-key", TranslationAzureRegion: "test-region",
		}, "设备巡检")
		if err != nil || result.Code != "equipment_inspection" {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
	t.Run("DeepL", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var data struct {
				Text   []string `json:"text"`
				Target string   `json:"target_lang"`
			}
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil || len(data.Text) != 1 || data.Text[0] != "设备巡检" ||
				r.Method != http.MethodPost || data.Target != "EN-US" || r.Header.Get("Authorization") != "DeepL-Auth-Key test-key" {
				t.Errorf("unexpected DeepL request")
			}
			_, _ = w.Write([]byte(`{"translations":[{"text":"Equipment Inspection"}]}`))
		}))
		defer server.Close()
		result, err := TranslateDesignText(context.Background(), &config.Config{
			TranslationProvider: "deepl", TranslationURL: server.URL, TranslationAPIKey: "test-key",
		}, "设备巡检")
		if err != nil || result.Code != "equipment_inspection" {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
}

func TestTranslationSources(t *testing.T) {
	for _, key := range []string{"TRANSLATION_PROVIDER", "TRANSLATION_URL", "TRANSLATION_API_KEY", "TRANSLATION_FALLBACKS", "TRANSLATION_AZURE_API_KEY", "TRANSLATION_AZURE_REGION", "TRANSLATION_DEEPL_API_KEY"} {
		t.Setenv(key, "")
	}
	sources, err := translationSources(config.Load())
	if err != nil || len(sources) != 4 || sources[0].provider != "index-translate" || sources[1].provider != "xiaoapi-qqfy" ||
		sources[2].provider != "xiaoapi-youdao" || sources[3].provider != "mymemory" {
		t.Fatalf("unexpected default sources: %+v, err=%v", sources, err)
	}
	t.Setenv("TRANSLATION_AZURE_API_KEY", "azure-test-key")
	t.Setenv("TRANSLATION_DEEPL_API_KEY", "deepl-test-key")
	sources, err = translationSources(config.Load())
	if err != nil || len(sources) != 6 || sources[1].provider != "azure" || sources[2].provider != "deepl" ||
		sources[1].apiKey != "azure-test-key" || sources[2].apiKey != "deepl-test-key" || sources[3].apiKey != "" {
		t.Fatal("expected optional sources before anonymous fallbacks with isolated credentials")
	}
	t.Setenv("TRANSLATION_FALLBACKS", "off")
	sources, err = translationSources(config.Load())
	if err != nil || len(sources) != 1 {
		t.Fatal("expected fallbacks to be disabled")
	}
	t.Setenv("TRANSLATION_FALLBACKS", "")
	t.Setenv("TRANSLATION_AZURE_API_KEY", "")
	t.Setenv("TRANSLATION_DEEPL_API_KEY", "")
	t.Setenv("TRANSLATION_URL", "https://api.mymemory.translated.net/get")
	sources, err = translationSources(config.Load())
	if err != nil || len(sources) != 4 || sources[0].provider != "mymemory" || sources[1].provider != "index-translate" {
		t.Fatal("expected legacy MyMemory configuration to include the new public providers")
	}
	t.Setenv("TRANSLATION_PROVIDER", "libretranslate")
	t.Setenv("TRANSLATION_URL", "http://localhost:5000/translate")
	sources, err = translationSources(config.Load())
	if err != nil || len(sources) != 1 {
		t.Fatal("expected private source without default public fallbacks")
	}
}

func TestTranslateDesignTextIndex(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data struct {
			Model    string              `json:"model"`
			Messages []map[string]string `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil || data.Model != "Index-Translate-35B-A3B" ||
			len(data.Messages) != 1 || data.Messages[0]["role"] != "user" ||
			data.Messages[0]["content"] != "请将以下文本翻译为英语，直接输出翻译结果，不要进行任何解释。\n\n设备巡检记录" || r.Method != http.MethodPost {
			t.Error("unexpected Index-Translate request")
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"Equipment Inspection Record","refusal":null}}]}`))
	}))
	defer server.Close()
	result, err := TranslateDesignText(context.Background(), &config.Config{
		TranslationProvider: "index-translate", TranslationURL: server.URL,
	}, "设备巡检记录")
	if err != nil || result.Code != "equipment_inspection_record" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestTranslateDesignTextXiaoAPI(t *testing.T) {
	for _, test := range []struct {
		provider string
		engine   string
		response string
	}{
		{"xiaoapi-qqfy", "qqfy", `{"code":200,"text":"设备巡检记录","msg":"Equipment inspection record"}`},
		{"xiaoapi-youdao", "youdao", `{"code":200,"text":"Equipment inspection record","msg":"设备巡检记录"}`},
	} {
		t.Run(test.provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				if r.Method != http.MethodGet || query.Get("type") != test.engine || query.Get("from") != "中文" ||
					query.Get("to") != "英文" || query.Get("msg") != "设备巡检记录" {
					t.Error("unexpected XiaoAPI request")
				}
				_, _ = w.Write([]byte(test.response))
			}))
			defer server.Close()
			result, err := TranslateDesignText(context.Background(), &config.Config{
				TranslationProvider: test.provider, TranslationURL: server.URL,
			}, "设备巡检记录")
			if err != nil || result.Code != "equipment_inspection_record" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func TestTranslateDesignTextFallbackAfterTimeout(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 等待本次请求被取消，验证其超时不会占用备用服务的时间。
		<-r.Context().Done()
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"translation":"Equipment Inspection"}`))
	}))
	defer fallback.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := TranslateDesignText(ctx, &config.Config{
		TranslationURL:       primary.URL,
		TranslationFallbacks: "lingva=" + fallback.URL + "/api/v1",
	}, "设备巡检")
	if err != nil || result.Code != "equipment_inspection" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestTranslateDesignTextNoUsableSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	cfg := &config.Config{
		TranslationURL:       server.URL,
		TranslationFallbacks: "lingva=" + server.URL + "/api/v1",
	}
	if _, err := TranslateDesignText(context.Background(), cfg, "设备巡检"); err == nil {
		t.Fatal("expected error when all sources fail")
	}
	cfg.TranslationURL = "off"
	if _, err := TranslateDesignText(context.Background(), cfg, "设备巡检"); err == nil {
		t.Fatal("expected error when translation is disabled")
	}
	if result, err := TranslateDesignText(context.Background(), cfg, "Equipment Inspection"); err != nil || result.Code != "equipment_inspection" {
		t.Fatalf("local naming result=%+v err=%v", result, err)
	}
}
