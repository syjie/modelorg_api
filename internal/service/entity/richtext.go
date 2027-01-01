package entity

import (
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"

	"modelorg-api/internal/model"

	"golang.org/x/net/html"
)

func isManagedRichText(field model.EntityField) bool {
	return field.Type == "richtext" && field.PropsJSON["richtext_format"] == "html_v1"
}

// inspectRichText accepts only the editor's semantic elements and authorized
// attachment identifiers. HTML from legacy plain-text fields never enters it.
func inspectRichText(value string) ([]int64, bool, error) {
	if len(value) > 256<<10 {
		return nil, false, errors.New("富文本内容超出限制")
	}
	tags := map[string]bool{"p": true, "div": true, "br": true, "h1": true, "h2": true, "h3": true, "strong": true, "b": true, "em": true, "i": true, "u": true, "ul": true, "ol": true, "li": true, "a": true, "img": true, "span": true}
	tokenizer := html.NewTokenizer(strings.NewReader(value))
	ids := []int64{}
	hasContent := false
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			if tokenizer.Err() == io.EOF {
				return ids, hasContent, nil
			}
			return nil, false, tokenizer.Err()
		case html.TextToken:
			hasContent = hasContent || strings.TrimSpace(string(tokenizer.Text())) != ""
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			token := tokenizer.Token()
			if !tags[token.Data] {
				return nil, false, errors.New("富文本包含不支持的标签")
			}
			if token.Type == html.EndTagToken {
				continue
			}
			var imageID int64
			for _, attr := range token.Attr {
				if attr.Namespace != "" {
					return nil, false, errors.New("富文本包含不安全的属性")
				}
				switch {
				case token.Data == "a" && attr.Key == "href":
					link, err := url.Parse(attr.Val)
					if err != nil || (link.Scheme != "https" && link.Scheme != "http") || link.Hostname() == "" || link.User != nil {
						return nil, false, errors.New("富文本链接须使用 HTTP 或 HTTPS")
					}
				case token.Data == "img" && attr.Key == "data-attachment-id":
					id, err := strconv.ParseInt(attr.Val, 10, 64)
					if err != nil || id < 1 {
						return nil, false, errors.New("富文本图片编号无效")
					}
					imageID = id
				case token.Data == "img" && attr.Key == "alt":
				default:
					return nil, false, errors.New("富文本包含不支持的属性")
				}
			}
			if token.Data == "img" {
				if imageID == 0 {
					return nil, false, errors.New("富文本图片须使用已上传附件")
				}
				ids = append(ids, imageID)
				hasContent = true
			}
		default:
			return nil, false, errors.New("富文本包含不支持的内容")
		}
	}
}

func designerAttachmentIDs(field model.EntityField, value any) ([]int64, error) {
	if isEmpty(value) {
		return nil, nil
	}
	if isManagedRichText(field) {
		ids, _, err := inspectRichText(toStr(value))
		return ids, err
	}
	return toInt64Slice(value)
}
