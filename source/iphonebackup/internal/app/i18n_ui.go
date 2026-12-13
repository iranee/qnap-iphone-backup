package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"

	"iphonebackup/internal/i18n"
)

var uiParameter = regexp.MustCompile(`\{([\w]+)\}`)

func loadUICatalog(resources fs.FS) (map[string]map[string]string, error) {
	source, err := fs.ReadFile(resources, "ui-messages.json")
	if err != nil {
		return nil, fmt.Errorf("read UI message catalog: %w", err)
	}
	var catalog map[string]map[string]string
	if err := json.Unmarshal(source, &catalog); err != nil {
		return nil, fmt.Errorf("decode UI message catalog: %w", err)
	}
	if len(catalog["en"]) == 0 || len(catalog["zh-CN"]) == 0 {
		return nil, fmt.Errorf("UI message catalog requires en and zh-CN messages")
	}
	return catalog, nil
}

// 参数替换保留 html/template 转义，且不再次解释用户文本中的占位符。
func (app *application) uiText(locale, key string, args ...any) string {
	text, ok := app.uiCatalog[i18n.NormalizeLocale(locale)][key]
	if !ok {
		text, ok = app.uiCatalog["en"][key]
	}
	if !ok {
		return key
	}
	params := make(map[string]any, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		if name, ok := args[i].(string); ok {
			params[name] = args[i+1]
		}
	}
	return uiParameter.ReplaceAllStringFunc(text, func(match string) string {
		if value, ok := params[match[1:len(match)-1]]; ok && value != nil {
			return fmt.Sprint(value)
		}
		return match
	})
}

func makeUICatalogScript(catalog map[string]map[string]string) ([]byte, error) {
	data, err := json.Marshal(catalog)
	if err != nil {
		return nil, fmt.Errorf("encode UI message catalog: %w", err)
	}
	return append(append([]byte("IPhoneBackupI18n.register("), data...), []byte(");\n")...), nil
}

func (app *application) handleUIMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	w.Header().Del("Vary")
	w.Header().Del("Content-Language")
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(app.uiCatalogScript)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(app.uiCatalogScript)
	}
}
