package entity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"modelorg-api/internal/config"
)

// TranslationResult 返回由英文译文生成的 API Name 建议。
type TranslationResult struct {
	Code string `json:"code"`
}

var nonCode = regexp.MustCompile(`[^a-z0-9]+`)

// TranslateDesignText 翻译设计元数据，中英文输入均可生成编码建议。
func TranslateDesignText(ctx context.Context, cfg *config.Config, text string) (TranslationResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 255 {
		return TranslationResult{}, errors.New("请输入 1–255 个字符")
	}
	translated := text
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		if cfg.TranslationURL == "" || cfg.TranslationURL == "off" {
			return TranslationResult{}, errors.New("尚未配置翻译服务，请手动填写编码")
		}
		if cfg.TranslationProvider == "libretranslate" {
			var err error
			translated, err = translateLibre(ctx, cfg, text)
			if err != nil {
				return TranslationResult{}, err
			}
		} else if cfg.TranslationProvider == "" || cfg.TranslationProvider == "mymemory" {
			// MyMemory 单次最多 500 字节，按完整字符分段。
			var parts []string
			for len(text) > 0 {
				end := len(text)
				if end > 500 {
					end = 500
					for end > 0 && text[end]&0xc0 == 0x80 {
						end--
					}
				}
				part, err := translateSegment(ctx, cfg, text[:end])
				if err != nil {
					return TranslationResult{}, err
				}
				parts = append(parts, part)
				text = text[end:]
			}
			translated = strings.Join(parts, " ")
		} else {
			return TranslationResult{}, errors.New("翻译服务类型配置错误")
		}
		if translated == "" || strings.ContainsFunc(translated, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			return TranslationResult{}, errors.New("未获得有效英文译文，请手动填写编码")
		}
	}
	code := strings.Trim(nonCode.ReplaceAllString(strings.ToLower(translated), "_"), "_")
	if len(code) > 53 {
		code = strings.TrimRight(code[:53], "_")
	}
	if len(code) < 2 || code[0] < 'a' || code[0] > 'z' {
		return TranslationResult{}, errors.New("无法生成有效英文编码，请手动填写")
	}
	return TranslationResult{Code: code}, nil
}

func translateSegment(ctx context.Context, cfg *config.Config, text string) (string, error) {
	u, err := url.Parse(cfg.TranslationURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("翻译服务地址配置错误")
	}
	q := u.Query()
	q.Set("q", text)
	q.Set("langpair", "zh-CN|en")
	if cfg.TranslationAPIKey != "" {
		q.Set("key", cfg.TranslationAPIKey)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("翻译服务暂时不可用，请稍后重试")
	}
	defer resp.Body.Close()
	var data struct {
		ResponseStatus int `json:"responseStatus"`
		ResponseData   struct {
			TranslatedText string `json:"translatedText"`
		} `json:"responseData"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data) != nil || data.ResponseStatus != 200 {
		return "", errors.New("翻译服务暂时不可用或额度已用完，请手动填写编码")
	}
	translated := strings.TrimSpace(html.UnescapeString(data.ResponseData.TranslatedText))
	if translated == "" || strings.ContainsFunc(translated, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return "", errors.New("未获得有效英文译文，请手动填写编码")
	}
	return translated, nil
}

func translateLibre(ctx context.Context, cfg *config.Config, text string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"q": text, "source": "zh", "target": "en", "format": "text", "api_key": cfg.TranslationAPIKey,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TranslationURL, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("翻译服务地址配置错误")
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("翻译服务暂时不可用，请稍后重试")
	}
	defer resp.Body.Close()
	var data struct {
		TranslatedText string `json:"translatedText"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data) != nil {
		return "", errors.New("翻译服务暂时不可用或额度已用完，请手动填写编码")
	}
	return strings.TrimSpace(data.TranslatedText), nil
}
