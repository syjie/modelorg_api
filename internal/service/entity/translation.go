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
	"sync"
	"time"
	"unicode"

	"modelorg-api/internal/config"
)

// TranslationResult 返回由英文译文生成的 API Name 建议。
type TranslationResult struct {
	Code string `json:"code"`
}

var (
	nonCode             = regexp.MustCompile(`[^a-z0-9]+`)
	errTranslationQuota = errors.New("翻译服务额度已用完或请求过于频繁，请稍后重试")
	translationClient   = &http.Client{Timeout: 10 * time.Second}
	translationCooldown sync.Map
)

type translationSource struct {
	provider string
	url      string
	apiKey   string
	region   string
}

// TranslateDesignText 翻译设计元数据，中英文输入均可生成编码建议。
func TranslateDesignText(ctx context.Context, cfg *config.Config, text string) (TranslationResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 255 {
		return TranslationResult{}, errors.New("请输入 1–255 个字符")
	}
	if !containsChinese(text) {
		return translationCode(text)
	}
	if cfg.TranslationURL == "" || cfg.TranslationURL == "off" {
		return TranslationResult{}, errors.New("尚未配置翻译服务，请手动填写编码")
	}
	sources, err := translationSources(cfg)
	if err != nil {
		return TranslationResult{}, err
	}

	// 顺序尝试，给后续接口预留时间，避免单个不可用接口耗尽总超时。
	deadline, _ := ctx.Deadline()
	var lastErr error
	for i, source := range sources {
		if ctx.Err() != nil {
			break
		}
		if until, ok := translationCooldown.Load(source); ok {
			if time.Now().Before(until.(time.Time)) {
				lastErr = errTranslationQuota
				continue
			}
			translationCooldown.CompareAndDelete(source, until)
		}
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(sources)-i))
		translated, err := source.translate(attemptCtx, text)
		cancelAttempt()
		if err == nil {
			var result TranslationResult
			result, err = translationCode(translated)
			if err == nil {
				return result, nil
			}
		}
		if errors.Is(err, errTranslationQuota) {
			// 短时间跳过已限流的接口，后续请求直接使用备用服务。
			translationCooldown.Store(source, time.Now().Add(time.Minute))
		}
		lastErr = err
	}
	if lastErr != nil {
		return TranslationResult{}, lastErr
	}
	return TranslationResult{}, errors.New("翻译服务暂时不可用，请稍后重试")
}

func containsChinese(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

func translationCode(translated string) (TranslationResult, error) {
	if translated == "" || containsChinese(translated) {
		return TranslationResult{}, errors.New("未获得有效英文译文，请手动填写编码")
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

func translationSources(cfg *config.Config) ([]translationSource, error) {
	provider := cfg.TranslationProvider
	if provider == "" {
		provider = "mymemory"
	}
	sources := []translationSource{{provider: provider, url: cfg.TranslationURL, apiKey: cfg.TranslationAPIKey, region: cfg.TranslationAzureRegion}}
	if cfg.TranslationFallbacks == "off" {
		return sources, nil
	}
	// 免费额度版官方 API 配置密钥后也自动参与回退。
	if cfg.TranslationAzureKey != "" {
		sources = append(sources, translationSource{
			provider: "azure", url: "https://api.cognitive.microsofttranslator.com/translate",
			apiKey: cfg.TranslationAzureKey, region: cfg.TranslationAzureRegion,
		})
	}
	if cfg.TranslationDeepLKey != "" {
		sources = append(sources, translationSource{
			provider: "deepl", url: "https://api-free.deepl.com/v2/translate", apiKey: cfg.TranslationDeepLKey,
		})
	}
	if cfg.TranslationFallbacks != "" {
		for _, entry := range strings.Split(cfg.TranslationFallbacks, ",") {
			provider, address, ok := strings.Cut(strings.TrimSpace(entry), "=")
			if !ok || address == "" {
				return nil, errors.New("备用翻译服务地址配置错误")
			}
			sources = append(sources, translationSource{provider: strings.TrimSpace(provider), url: strings.TrimSpace(address)})
		}
	}
	return sources, nil
}

func (source translationSource) translate(ctx context.Context, text string) (string, error) {
	switch source.provider {
	case "index-translate":
		return translateIndex(ctx, source, text)
	case "xiaoapi-qqfy":
		return translateXiaoAPI(ctx, source, text, "qqfy")
	case "xiaoapi-youdao":
		return translateXiaoAPI(ctx, source, text, "youdao")
	case "mymemory":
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
			part, err := translateSegment(ctx, source, text[:end])
			if err != nil {
				return "", err
			}
			parts = append(parts, part)
			text = text[end:]
		}
		return strings.Join(parts, " "), nil
	case "libretranslate":
		return translateLibre(ctx, source, text)
	case "lingva":
		return translateLingva(ctx, source, text)
	case "azure":
		return translateAzure(ctx, source, text)
	case "deepl":
		return translateDeepL(ctx, source, text)
	default:
		return "", errors.New("翻译服务类型配置错误")
	}
}

func translateIndex(ctx context.Context, source translationSource, text string) (string, error) {
	body, err := json.Marshal(struct {
		Model       string              `json:"model"`
		Messages    []map[string]string `json:"messages"`
		MaxTokens   int                 `json:"max_tokens"`
		Temperature float64             `json:"temperature"`
	}{
		Model:       "Index-Translate-35B-A3B",
		Messages:    []map[string]string{{"role": "user", "content": "请将以下文本翻译为英语，直接输出翻译结果，不要进行任何解释。\n\n" + text}},
		MaxTokens:   512,
		Temperature: 0,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, source.url, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Index-Translate-Client/1.0")
	var data struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	if len(data.Choices) == 0 || data.Choices[0].FinishReason != "stop" || data.Choices[0].Message.Refusal != "" {
		return "", errors.New("未获得有效英文译文，请手动填写编码")
	}
	return strings.TrimSpace(data.Choices[0].Message.Content), nil
}

func translateXiaoAPI(ctx context.Context, source translationSource, text, engine string) (string, error) {
	endpoint, err := url.Parse(source.url)
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" {
		return "", errors.New("翻译服务地址配置错误")
	}
	query := endpoint.Query()
	query.Set("type", engine)
	query.Set("from", "中文")
	query.Set("to", "英文")
	query.Set("msg", text)
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	var data struct {
		Code    int    `json:"code"`
		ErrCode int    `json:"errcode"`
		Text    string `json:"text"`
		Msg     string `json:"msg"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	if data.ErrCode == 11005 {
		return "", errTranslationQuota
	}
	if data.Code != 200 {
		return "", errors.New("翻译服务暂时不可用，请稍后重试")
	}
	// 实测接口与文档中的 text、msg 含义相反，通过原文回显识别实际译文。
	if strings.TrimSpace(data.Text) == text {
		return strings.TrimSpace(data.Msg), nil
	}
	if strings.TrimSpace(data.Msg) == text {
		return strings.TrimSpace(data.Text), nil
	}
	return "", errors.New("未获得有效英文译文，请手动填写编码")
}

func translateSegment(ctx context.Context, source translationSource, text string) (string, error) {
	u, err := url.Parse(source.url)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("翻译服务地址配置错误")
	}
	q := u.Query()
	q.Set("q", text)
	q.Set("langpair", "zh-CN|en")
	if source.apiKey != "" {
		q.Set("key", source.apiKey)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	var data struct {
		ResponseStatus int `json:"responseStatus"`
		ResponseData   struct {
			TranslatedText string `json:"translatedText"`
		} `json:"responseData"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	if data.ResponseStatus == http.StatusTooManyRequests {
		return "", errTranslationQuota
	}
	if data.ResponseStatus != 200 {
		return "", errors.New("翻译服务暂时不可用或额度已用完，请手动填写编码")
	}
	translated := strings.TrimSpace(html.UnescapeString(data.ResponseData.TranslatedText))
	if translated == "" || containsChinese(translated) {
		return "", errors.New("未获得有效英文译文，请手动填写编码")
	}
	return translated, nil
}

func translateLibre(ctx context.Context, source translationSource, text string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"q": text, "source": "zh", "target": "en", "format": "text", "api_key": source.apiKey,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, source.url, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("翻译服务地址配置错误")
	}
	req.Header.Set("Content-Type", "application/json")
	var data struct {
		TranslatedText string `json:"translatedText"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	return strings.TrimSpace(data.TranslatedText), nil
}

func translateLingva(ctx context.Context, source translationSource, text string) (string, error) {
	base, err := url.Parse(source.url)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return "", errors.New("翻译服务地址配置错误")
	}
	endpoint := base.JoinPath("auto", "en", url.PathEscape(text))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	var data struct {
		Translation string `json:"translation"`
		Error       string `json:"error"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	if data.Error != "" {
		return "", errors.New("翻译服务暂时不可用或额度已用完，请手动填写编码")
	}
	return strings.TrimSpace(data.Translation), nil
}

func translateAzure(ctx context.Context, source translationSource, text string) (string, error) {
	endpoint, err := url.Parse(source.url)
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" {
		return "", errors.New("翻译服务地址配置错误")
	}
	query := endpoint.Query()
	query.Set("api-version", "3.0")
	query.Set("from", "zh-Hans")
	query.Set("to", "en")
	endpoint.RawQuery = query.Encode()
	body, err := json.Marshal([]map[string]string{{"Text": text}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Ocp-Apim-Subscription-Key", source.apiKey)
	if source.region != "" {
		req.Header.Set("Ocp-Apim-Subscription-Region", source.region)
	}
	var data []struct {
		Translations []struct {
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	if len(data) == 0 || len(data[0].Translations) == 0 {
		return "", errors.New("未获得有效英文译文，请手动填写编码")
	}
	return strings.TrimSpace(data[0].Translations[0].Text), nil
}

func translateDeepL(ctx context.Context, source translationSource, text string) (string, error) {
	body, err := json.Marshal(struct {
		Text   []string `json:"text"`
		Target string   `json:"target_lang"`
	}{Text: []string{text}, Target: "EN-US"})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, source.url, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("无法创建翻译请求")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "DeepL-Auth-Key "+source.apiKey)
	var data struct {
		Translations []struct {
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := decodeTranslationResponse(req, &data); err != nil {
		return "", err
	}
	if len(data.Translations) == 0 {
		return "", errors.New("未获得有效英文译文，请手动填写编码")
	}
	return strings.TrimSpace(data.Translations[0].Text), nil
}

func decodeTranslationResponse(req *http.Request, destination any) error {
	resp, err := translationClient.Do(req)
	if err != nil {
		return errors.New("翻译服务暂时不可用，请稍后重试")
	}
	defer resp.Body.Close()
	// DeepL 使用 456 表示额度已用完。
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 456 {
		return errTranslationQuota
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(destination) != nil {
		return errors.New("翻译服务暂时不可用或额度已用完，请手动填写编码")
	}
	return nil
}
