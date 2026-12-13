package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"html/template"
	"image/jpeg"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func brandWebUIRoots(t *testing.T) map[string]string {
	t.Helper()
	// 与 qnapProjectRoot 一样从模块定位项目，避免绑定 Windows 盘符或依赖其构建标签。
	module := findModuleRoot(t)
	return map[string]string{
		"shared": filepath.Clean(filepath.Join(module, "..", "..", "shared", "webui")),
		"mirror": filepath.Join(module, "internal", "app", "webui"),
	}
}

func TestSharedProductLogoMatchesApprovedOnboardingLogo(t *testing.T) {
	const approvedSHA256 = "bdc26cbfa0aadd2527855e58bd3b1f54fc35687ff4d3adbb475014801ecd7eab"
	for name, root := range brandWebUIRoots(t) {
		t.Run(name, func(t *testing.T) {
			shared, err := os.ReadFile(filepath.Join(root, "images", "iphone-backup-b-blue.svg"))
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(shared)
			if hex.EncodeToString(digest[:]) != approvedSHA256 {
				t.Fatal("正式资源与镜像的品牌 SVG 必须保留用户原件的全部字节")
			}
		})
	}
}

func readEmbeddedPage(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("webui/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readBrandFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func brandSection(t *testing.T, source, start, end string) string {
	t.Helper()
	_, rest, found := strings.Cut(source, start)
	if !found {
		t.Fatalf("缺少源码区段起点 %q", start)
	}
	section, _, found := strings.Cut(rest, end)
	if !found {
		t.Fatalf("%q 缺少区段终点 %q", start, end)
	}
	return section
}

func assertBrandPatterns(t *testing.T, label, source string, patterns ...string) {
	t.Helper()
	for _, pattern := range patterns {
		if !regexp.MustCompile(pattern).MatchString(source) {
			t.Errorf("%s 缺少保护约束 %s", label, pattern)
		}
	}
}

// 只读取指定选择器的首个平面声明块；调用方选择源码范围，不模拟层叠或浏览器布局。
func brandCSSRule(t *testing.T, css, selector string) string {
	t.Helper()
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	css = regexp.MustCompile(`@import\s+[^;]+;`).ReplaceAllString(css, "")
	pattern := `(?:^|[{}])\s*` + regexp.QuoteMeta(selector) + `\s*\{([^{}]*)\}`
	match := regexp.MustCompile(pattern).FindStringSubmatch(css)
	if match == nil {
		t.Fatalf("缺少 CSS 规则 %s", selector)
	}
	return match[1]
}

func assertBrandCSS(t *testing.T, css string, rules map[string]string) {
	t.Helper()
	for selector, want := range rules {
		declarations := map[string]string{}
		for _, declaration := range strings.Split(brandCSSRule(t, css, selector), ";") {
			key, value, ok := strings.Cut(declaration, ":")
			if ok {
				declarations[strings.TrimSpace(key)] = strings.TrimSpace(value)
			}
		}
		for _, declaration := range strings.Split(want, ";") {
			key, value, _ := strings.Cut(declaration, ":")
			if got := declarations[key]; got != value {
				t.Errorf("%s 的 %s = %q，应为 %q", selector, key, got, value)
			}
		}
	}
}

func readBrandStylesheet(t *testing.T, page, name string) string {
	t.Helper()
	assertBrandPatterns(t, page, readEmbeddedPage(t, page),
		`<link\b[^>]*rel="stylesheet"[^>]*href="/static/`+regexp.QuoteMeta(name)+`(?:\?v=[^"]+)?"`)
	return readBrandFile(t, "webui/"+name)
}

func assertBrandImageResponse(t *testing.T, handler http.Handler, assetURL string) {
	t.Helper()
	u, err := url.Parse(assetURL)
	if err != nil || !strings.HasPrefix(u.Path, "/static/") || u.IsAbs() || u.Host != "" {
		t.Fatalf("无效的本地资源 URL %q: %v", assetURL, err)
	}
	local := readBrandFile(t, "webui/"+strings.TrimPrefix(u.Path, "/static/"))
	rr := performRequest(handler, http.MethodGet, assetURL, nil, nil)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "image/") {
		t.Fatalf("%s 应返回图像而非登录 HTML，状态 %d，类型 %q", assetURL, rr.Code, rr.Header().Get("Content-Type"))
	}
	if strings.HasSuffix(u.Path, ".svg") {
		mediaType, _, err := mime.ParseMediaType(rr.Header().Get("Content-Type"))
		if err != nil || mediaType != "image/svg+xml" {
			t.Errorf("%s 应返回 image/svg+xml，得到 %q", assetURL, rr.Header().Get("Content-Type"))
		}
	}
	if local == "" || !bytes.Equal(rr.Body.Bytes(), []byte(local)) {
		t.Errorf("%s HTTP 内容与本地文件不一致或资源为空", assetURL)
	}
}

func TestAllPagesUseSharedFavicon(t *testing.T) {
	app := newLoginTestApp(t)
	handler := app.setupRoutes()
	roots := brandWebUIRoots(t)
	const asset = "/static/images/iphone-backup-b-blue.svg"
	legacy := regexp.MustCompile(`/static/images/(?:icon\.(?:png|svg)|logo-mark\.png|onboarding-logo\.png|empty-device\.png|onboarding-step-wifi\.png|favicon\.ico)(?:[?"'#\s]|$)`)
	// 使用正式加载的模板渲染版本参数，不调用可能读取设备状态的首页 handler。
	for _, tc := range []struct {
		name            string
		page            *template.Template
		templateVersion bool
	}{
		{"login.html", app.loginTemplate, true},
		{"notifications.html", app.notificationsTemplate, true},
		{"onboarding.html", app.onboardingTemplate, true},
		{"next.html", app.nextTemplate, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, root := range roots {
				markup := readBrandFile(t, filepath.Join(root, tc.name))
				if legacy.MatchString(markup) {
					t.Errorf("%s/%s 不得引用已移出的旧品牌资源", name, tc.name)
				}
				assertBrandPatterns(t, name+"/"+tc.name, markup,
					`<link\b[^>]*rel="icon"[^>]*href="`+regexp.QuoteMeta(asset)+`\?v=[^"]+"[^>]*type="image/svg\+xml"`)
			}
			if tc.page == nil {
				t.Fatal("正式入口模板未加载")
			}
			var rendered bytes.Buffer
			if err := tc.page.Execute(&rendered, map[string]any{"Locale": "en", "Version": "brand-test", "Commit": "unknown"}); err != nil {
				t.Fatal(err)
			}
			match := regexp.MustCompile(`<link\b[^>]*rel="icon"[^>]*href="([^"]+)"[^>]*type="image/svg\+xml"`).FindStringSubmatch(rendered.String())
			if match == nil {
				t.Fatal("正式入口未加载 SVG favicon 或 MIME 不正确")
			}
			u, err := url.Parse(match[1])
			if err != nil || u.Path != asset || strings.TrimSpace(u.Query().Get("v")) == "" || strings.Contains(u.RawQuery, "{{") {
				t.Fatalf("favicon 应使用 %s 与已渲染的缓存版本，得到 %q", asset, match[1])
			}
			if tc.templateVersion && u.Query().Get("v") != "brand-test" {
				t.Error("登录、通知和向导 favicon 应随模板 Version 更新缓存参数")
			}
			assertBrandImageResponse(t, handler, match[1])
		})
	}
}

func TestWebUISVGAssetsAreStandaloneVectors(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	roots := brandWebUIRoots(t)
	for _, name := range []string{
		"iphone-backup-b-blue.svg", "ui-icons.svg",
	} {
		t.Run(name, func(t *testing.T) {
			assertBrandImageResponse(t, handler, "/static/images/"+name+"?v=brand-test")
			for side, root := range roots {
				t.Run(side, func(t *testing.T) {
					source := readBrandFile(t, filepath.Join(root, "images", name))
					decoder := xml.NewDecoder(strings.NewReader(source))
					foundRoot := false
					for {
						token, err := decoder.Token()
						if err == io.EOF {
							break
						}
						if err != nil {
							t.Fatalf("SVG XML 无效: %v", err)
						}
						element, ok := token.(xml.StartElement)
						if !ok {
							continue
						}
						if !foundRoot {
							if element.Name.Local != "svg" || element.Name.Space != "http://www.w3.org/2000/svg" {
								t.Fatal("资源根元素必须为 SVG")
							}
							foundRoot = true
						}
						if strings.EqualFold(element.Name.Local, "image") || strings.EqualFold(element.Name.Local, "script") {
							t.Errorf("纯矢量 SVG 不得包含 <%s>", element.Name.Local)
						}
						for _, attr := range element.Attr {
							if strings.EqualFold(attr.Name.Local, "href") && !strings.HasPrefix(strings.TrimSpace(attr.Value), "#") {
								t.Errorf("SVG 不得包含外部 href: %q", attr.Value)
							}
						}
					}
					if !foundRoot {
						t.Fatal("SVG 资源不能为空")
					}
				})
			}
		})
	}
}

func TestInnerPagesUseProductLogo(t *testing.T) {
	roots := brandWebUIRoots(t)
	for _, tc := range []struct{ page, pattern string }{
		{"notifications.html", `<link\b[^>]*rel="icon"[^>]*href="/static/images/iphone-backup-b-blue\.svg\?v=\{\{\.Version\}\}"`},
	} {
		t.Run(tc.page, func(t *testing.T) {
			for name, root := range roots {
				assertBrandPatterns(t, name+"/"+tc.page, readBrandFile(t, filepath.Join(root, tc.page)), tc.pattern)
			}
		})
	}
}

func TestAllProductLogoContainersShowCompleteApprovedMark(t *testing.T) {
	assertBrandPatterns(t, "登录 Logo", readEmbeddedPage(t, "login.html"), `<img\b[^>]*class="login-icon"[^>]*src="/static/images/iphone-backup-b-blue\.svg\?v=[^"]+"`)
	assertBrandCSS(t, readBrandStylesheet(t, "login.html", "css/login.css"), map[string]string{
		".login-icon": "object-fit:contain",
	})
	notifications := readBrandStylesheet(t, "notifications.html", "css/notifications.css")
	for name, root := range brandWebUIRoots(t) {
		css := readBrandFile(t, filepath.Join(root, "css", "notifications.css"))
		if css != notifications {
			t.Errorf("%s 的通知样式应与镜像逐字节一致", name)
		}
		markup := readBrandFile(t, filepath.Join(root, "notifications.html"))
		if strings.Contains(markup, "iphonebackup-brand-logo") || strings.Contains(css, "iphonebackup-brand-logo") {
			t.Error("通知页应复用主界面导航，不再单独添加品牌栏")
		}
		assertBrandPatterns(t, name+"/notifications.html", markup, `class="tb"`, `href="/static/css/app\.css\?v=`)
	}
}

func TestPagesUseNativeThemeAndNotificationCoolPalette(t *testing.T) {
	login := readBrandStylesheet(t, "login.html", "css/login.css")
	theme := readBrandStylesheet(t, "login.html", "css/theme.css")
	for _, tc := range []struct{ selector, property, token string }{
		{":root", "color", "22"},
		{":root", "background", "19"},
		{".login-submit", "background", "25"},
	} {
		assertBrandPatterns(t, tc.selector, brandCSSRule(t, login, tc.selector),
			`(?:^|;)\s*`+tc.property+`:\s*var\(--theme-color-`+tc.token+`(?:\s*,[^)]+)?\)`)
	}
	// 登录样式引用的颜色在浅色与深色定义中均须存在。
	for _, selector := range []string{":root", `html[data-theme="dark"]`} {
		rule := brandCSSRule(t, theme, selector)
		for _, ref := range regexp.MustCompile(`var\((--theme-color-\d+)`).FindAllStringSubmatch(login, -1) {
			assertBrandPatterns(t, selector, rule, `(?:^|;)\s*`+regexp.QuoteMeta(ref[1])+`:\s*[^;\s}]+`)
		}
	}
	markup := readEmbeddedPage(t, "notifications.html")
	styles := readBrandStylesheet(t, "notifications.html", "css/app.css")
	notificationStyles := readBrandStylesheet(t, "notifications.html", "css/notifications.css")
	if strings.Contains(notificationStyles, ":root") || strings.Contains(notificationStyles, "--bg:") {
		t.Error("通知页不得重新定义主界面主题")
	}
	assertBrandCSS(t, styles, map[string]string{
		"body":                          "background:var(--bg);color:var(--tx)",
		":root":                         "--bg:#f2f2f7;--card:#fff;--tx:#000;--bl:#007aff;--gr:#34c759",
		":root[data-theme=dark]":        "--bg:#000;--card:#1c1c1e;--tx:#fff;--bl:#0a84ff;--gr:#30d158",
		":root:not([data-theme=light])": "--bg:#000;--card:#1c1c1e;--tx:#fff",
	})
	assertBrandPatterns(t, "通知页自动深色", styles, `@media\s*\(prefers-color-scheme:\s*dark\)`)
	markup += notificationStyles + readBrandFile(t, "webui/js/notifications.js")
	for _, color := range []string{
		"#F4F3EE", "#E6E5DF", "#F1F0EA", "#E2E0D8", "#FAF9F5",
		"#FCFBF8", "#ECEBE4", "#EFEEE9", "#DEDCD4", "#E0DFD8",
		"#74767D", "#8A8C92", "#A7A8AD", "#B4B5BA", "#1B1C1E",
		"#2B2D31", "#5B5D63",
	} {
		if strings.Contains(strings.ToUpper(markup), color) {
			t.Errorf("notifications.html 仍含暖灰色 %s", color)
		}
	}
}

func TestEmptyStateUsesApprovedDeviceArtwork(t *testing.T) {
	presentation := readBrandFile(t, "webui/js/device-presentation.js")
	artwork := brandSection(t, presentation, "export function deviceArtwork(device){", "function deviceArtworkStyle(")
	assertBrandPatterns(t, "型号插画选择", artwork,
		`const type=typeof device\?\.productType==='string'\?device\.productType\.trim\(\):''`,
		`const name=deviceModelSource\(type\)`,
		`const known=!!name`,
		`let family='device-unknown'`,
		`(?s)if\(known\)\{.*family='iphone-island'`,
		`const finish=known\?deviceFinish\(device\):null`,
		`const profile=known&&Object\.hasOwn\(frameProfiles,type\)\?frameProfiles\[type\]:''`,
		"hero:`/static/images/\\$\\{family\\}\\.svg\\?v=\\$\\{version\\}`",
		"small:`/static/images/\\$\\{family\\}\\.svg\\?v=\\$\\{version\\}`")
	apply := brandSection(t, presentation, "export function applyDeviceArtwork(", "export function deviceThumbnailHTML(")
	assertBrandPatterns(t, "插画真实 src", apply, `image\.src\s*=\s*art\.hero`)
	for name, source := range map[string]string{"deviceArtwork": artwork} {
		if regexp.MustCompile(`data-icon-part=["']wifi["']|fa-(?:solid fa-)?wifi|[\x{1F4F6}\x{25D4}]`).MatchString(source) {
			t.Errorf("%s 不应恢复临时 Wi-Fi 字符插画", name)
		}
	}
	handler := newLoginTestApp(t).setupRoutes()
	families := map[string]bool{}
	for _, match := range regexp.MustCompile(`'((?:i(?:phone|pad)-[a-z]+)|device-unknown)'`).FindAllStringSubmatch(artwork, -1) {
		families[match[1]] = true
	}
	for _, family := range []string{"device-unknown", "iphone-island", "iphone-notch", "iphone-home", "iphone-duo", "ipad-flat", "ipad-mini", "ipad-home"} {
		if !families[family] {
			t.Errorf("缺少设备插画 %s", family)
		}
	}
	if len(families) != 8 {
		t.Fatalf("设备插画应覆盖 7 个系列和未知设备占位，得到 %d", len(families))
	}
	for family := range families {
		// 主图与缩略图共用同一份 SVG，不再保留 small 文件。
		assertBrandImageResponse(t, handler, "/static/images/"+family+".svg?v=brand-test")
	}
}

func TestDeviceSVGArtworkContract(t *testing.T) {
	roots := brandWebUIRoots(t)
	for _, family := range []string{
		"iphone-island", "iphone-notch", "iphone-home", "iphone-duo",
		"ipad-flat", "ipad-mini", "ipad-home",
	} {
		t.Run(family, func(t *testing.T) {
			source := readBrandFile(t, filepath.Join(roots["shared"], "images", family+".svg"))
			mirror := readBrandFile(t, filepath.Join(roots["mirror"], "images", family+".svg"))
			if source != mirror {
				t.Error("设备 SVG 正式资源与镜像必须逐字节一致")
			}
			for _, forbidden := range []string{"base64", "data:image/", "<metadata", "壁纸", "iclarified.com"} {
				if strings.Contains(strings.ToLower(source), forbidden) {
					t.Errorf("设备 SVG 不得内嵌位图或来源段落：%s", forbidden)
				}
			}
			title := "iPhone"
			if strings.HasPrefix(family, "ipad-") {
				title = "iPad"
			}
			if family == "iphone-duo" {
				title = "iPhone Duo"
			} else if family == "ipad-mini" {
				title = "iPad mini"
			}
			if strings.Count(source, "<title>") != 1 || !strings.Contains(source, "<title>"+title+"</title>") {
				t.Errorf("SVG title 必须直接显示设备名称 %q", title)
			}
			decoder := xml.NewDecoder(strings.NewReader(source))
			groups, vectors := map[string]int{}, map[string]int{}
			ids := map[string]bool{}
			var stack []string
			rootCount, imageCount := 0, 0
			for {
				token, err := decoder.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("设备 SVG XML 无效: %v", err)
				}
				switch element := token.(type) {
				case xml.StartElement:
					attrs := map[string]string{}
					seenAttrs := map[xml.Name]bool{}
					for _, attr := range element.Attr {
						if seenAttrs[attr.Name] {
							t.Fatalf("SVG 不得重复属性 %s", attr.Name.Local)
						}
						seenAttrs[attr.Name] = true
						if attr.Name.Space == "" {
							attrs[attr.Name.Local] = attr.Value
						}
					}
					if len(stack) == 0 {
						rootCount++
						if rootCount != 1 || element.Name.Local != "svg" || element.Name.Space != "http://www.w3.org/2000/svg" {
							t.Fatal("设备资源必须只有一个 SVG 根元素")
						}
						if attrs["width"] != "480" || attrs["height"] != "720" || strings.Join(strings.Fields(attrs["viewBox"]), " ") != "0 0 480 720" {
							t.Fatal("设备 SVG 根宽高和 viewBox 必须为 480×720 / 0 0 480 720")
						}
					}
					kind := strings.ToLower(element.Name.Local)
					if kind == "script" || kind == "foreignobject" {
						t.Errorf("静态设备 SVG 不得包含 <%s>", element.Name.Local)
					}
					id := attrs["id"]
					if id != "" {
						if ids[id] {
							t.Errorf("SVG id %q 必须唯一", id)
						}
						ids[id] = true
					}
					group := ""
					if element.Name.Local == "g" && element.Name.Space == "http://www.w3.org/2000/svg" {
						group = id
						groups[group]++
					}
					stack = append(stack, group)
					for _, ancestor := range stack {
						if element.Name.Space == "http://www.w3.org/2000/svg" {
							switch element.Name.Local {
							case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon":
								vectors[ancestor]++
							}
						}
					}
					for _, attr := range element.Attr {
						if strings.EqualFold(attr.Name.Local, "href") {
							href := strings.TrimSpace(attr.Value)
							if !strings.HasPrefix(href, "#") || len(href) == 1 {
								t.Errorf("SVG href 仅允许内部引用，不得外链 JPEG（元素 %s）", element.Name.Local)
							}
						}
					}
					if kind == "image" {
						imageCount++
					}
				case xml.EndElement:
					stack = stack[:len(stack)-1]
				case xml.CharData:
					if len(stack) == 0 && strings.TrimSpace(string(element)) != "" {
						t.Fatal("SVG 根元素外不得包含文本")
					}
				case xml.Directive:
					t.Error("静态设备 SVG 不得包含 DTD 或实体声明")
				case xml.ProcInst:
					if element.Target != "xml" {
						t.Error("静态设备 SVG 不得包含外部处理指令")
					}
				}
			}
			if rootCount != 1 || imageCount != 0 || ids["wallpaperImage"] || groups["wallpaper"] != 0 {
				t.Error("设备 SVG 必须只有一个根元素且没有内嵌或外链位图")
			}
			hardware := []string{"camera", "metal-frame"}
			switch family {
			case "iphone-island":
				hardware = append(hardware, "island")
			case "iphone-notch":
				hardware = append(hardware, "notch", "earpiece")
			case "iphone-duo":
				hardware = append(hardware, "hinge", "buttons-t", "buttons-r", "antenna-bands")
				assertBrandPatterns(t, "Duo 窄铰链与金属反光", source,
					`<rect x="30" y="95" width="10" height="530" rx="5\.0"`, `id="hingeReflection"`,
					`<rect x="226" y="86\.6" width="49" height="3\.3"`,
					`<rect x="289" y="86\.6" width="49" height="3\.3"`,
					`<rect x="449" y="244" width="3" height="84"`)
			}
			for _, group := range hardware {
				if groups[group] != 1 {
					t.Errorf("设备 SVG 必须包含唯一的 %s 组", group)
				}
				if vectors[group] == 0 {
					t.Errorf("%s 组必须包含矢量图形，不能用整张位图替代机身", group)
				}
			}
		})
	}
}

func TestSharedDeviceWallpaperAndScreenMasks(t *testing.T) {
	const digest = "45077fab1a23a117a59aa84cb7ee1f1f0b77c57e758cfab5c70560798ddb5f1b"
	roots := brandWebUIRoots(t)
	assertBrandImageResponse(t, newLoginTestApp(t).setupRoutes(), "/static/images/device-wallpaper.jpg")
	for side, root := range roots {
		t.Run(side, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, "images", "device-wallpaper.jpg"))
			if err != nil {
				t.Fatal(err)
			}
			if len(data) != 131037 || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
				t.Fatal("共享 JPEG 必须与登记的壁纸逐字节一致")
			}
			config, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || config.Width != 1024 || config.Height != 1792 {
				t.Fatalf("共享壁纸须为有效 JPEG：%v", err)
			}
			notices := readBrandFile(t, filepath.Join(root, "third-party-notices.txt"))
			for _, value := range []string{"static/images/device-wallpaper.jpg", digest, "本项目用图像生成工具制作的抽象壁纸", "下方依赖许可不适用于此图片"} {
				if !strings.Contains(notices, value) {
					t.Errorf("壁纸来源应保留在 notices：%s", value)
				}
			}
			css := readBrandFile(t, filepath.Join(root, "css", "device-screen.css"))
			if css != readBrandFile(t, filepath.Join(roots["shared"], "css", "device-screen.css")) {
				t.Error("两侧屏幕遮罩 CSS 应一致")
			}
			for family, screen := range map[string][4]float64{
				"iphone-island": {96, 50, 286, 619}, "iphone-notch": {93, 51, 295, 618},
				"iphone-home": {101, 114, 278, 490}, "iphone-duo": {51, 101, 384, 518},
				"ipad-flat": {49, 85, 381, 552}, "ipad-mini": {57, 91, 364, 542}, "ipad-home": {52, 103, 374, 511},
			} {
				rule := brandCSSRule(t, css, `[data-family="`+family+`"]`)
				for i, property := range []string{"x", "y", "width", "height"} {
					canvas := 480.0
					if i%2 != 0 {
						canvas = 720
					}
					if !strings.Contains(rule, fmt.Sprintf("--device-screen-%s:%.6f%%", property, screen[i]/canvas*100)) {
						t.Errorf("%s 屏幕 %s 必须对应完整 480:720 容器", family, property)
					}
				}
				encoded := regexp.MustCompile(`--device-screen-mask:url\("data:image/svg\+xml,([^"\s]+)"\)`).FindStringSubmatch(rule)
				if encoded == nil {
					t.Fatalf("%s 缺少屏幕遮罩", family)
				}
				decoded, err := url.PathUnescape(encoded[1])
				if err != nil {
					t.Fatal(err)
				}
				var mask struct {
					ViewBox string `xml:"viewBox,attr"`
					Path    struct {
						D    string `xml:"d,attr"`
						Rule string `xml:"fill-rule,attr"`
					} `xml:"path"`
				}
				if err := xml.Unmarshal([]byte(decoded), &mask); err != nil {
					t.Fatal(err)
				}
				if mask.ViewBox != fmt.Sprintf("%g %g %g %g", screen[0], screen[1], screen[2], screen[3]) || mask.Path.Rule != "evenodd" {
					t.Errorf("%s 必须使用屏幕坐标及 evenodd 硬件挖孔", family)
				}
				svg := readBrandFile(t, filepath.Join(root, "images", family+".svg"))
				clip := regexp.MustCompile(`<clipPath id="screenClip"><path d="([^"]+)"/></clipPath>`).FindStringSubmatch(svg)
				if clip == nil || !strings.HasPrefix(mask.Path.D, clip[1]) || !strings.Contains(svg, `d="`+clip[1]+`" fill="#020204"`) {
					t.Fatalf("%s 遮罩应与 SVG 屏幕及保留的黑底一致", family)
				}
				hole := strings.TrimPrefix(mask.Path.D, clip[1])
				want := map[string]string{"iphone-island": "M208.5 57H269.5", "iphone-notch": "M173 51H308", "iphone-duo": "M395.45 129a10.55 10.55"}[family]
				if want == "" && hole != "" || want != "" && !strings.HasPrefix(hole, want) {
					t.Errorf("%s 必须挖出对应岛/刘海/屏内相机孔，不得遮盖屏外硬件：%s", family, hole)
				}
			}
		})
	}
}

func TestDeviceArtworkEntrypointsUseCompositeContainers(t *testing.T) {
	for side, root := range brandWebUIRoots(t) {
		t.Run(side, func(t *testing.T) {
			read := func(name string) string { return readBrandFile(t, filepath.Join(root, name)) }
			next := read("js/app.js")
			assertBrandPatterns(t, "新界面所有入口", next,
				`deviceThumbnailHTML\(d,26,39,'dvi'\)`, `deviceThumbnailHTML\(d,56,84,'device-art'\)`,
				`deviceThumbnailHTML\(d,22,33\)`, `<span class="hpw" \$\{deviceArtworkAttributes\(art\)\}>`)
			if regexp.MustCompile(`<img[^>]+deviceArtwork\(`).MatchString(next) {
				t.Error("设备图入口不得绕过共享壁纸容器")
			}
			assertBrandPatterns(t, "缩略图比例和属性", read("js/device-presentation.js"),
				`Math\.min\(width,height\*2/3\)`, `deviceArtworkAttributes\(art,width,height\)`, `width="480" height="720"`)
			assertBrandCSS(t, read("css/app.css"), map[string]string{
				".hpw": "width:84px;height:126px", "#sc.dk .hpw": "width:150px;height:225px",
				".dv>.tk-device-thumb": "width:22px;height:33px;flex:none", ".dvi": "width:26px;height:39px;flex:none",
				".device-art": "width:56px;height:84px", "#sc.dk .device-art": "width:96px;height:144px",
			})
		})
	}
}

func TestPrimaryPagesUseSemanticSVGIconSprite(t *testing.T) {
	ui := readBrandFile(t, "webui/js/ui.js")
	paths := brandSection(t, ui, "const paths = {", "\n};")
	icon := brandSection(t, ui, "export const icon =", "export function hydrateIcons")
	assertBrandPatterns(t, "SVG 生成器", icon, `<svg\b[^>]*aria-hidden="true"`, `\$\{paths\[name\] \|\| paths\.archive\}</svg>`)
	hydrate := brandSection(t, ui, "export function hydrateIcons", "export function bytes")
	assertBrandPatterns(t, "语义图标挂载", hydrate, `\$\$\('\[data-icon\]', node\)`, `el\.innerHTML\s*=\s*icon\(el\.dataset\.icon\)`)
	connections := readBrandFile(t, "webui/js/connections.js")
	assertBrandPatterns(t, "USB/Wi-Fi 图标", brandSection(t, connections, "export function connectionPanelHTML(", "\n}"), `icon\([^\n]*connection==='network'\)\?'wifi':'cable'\)`)
	for _, symbol := range []string{"wifi", "cable"} {
		assertBrandPatterns(t, "连接图标定义", paths, `(?:^|[,\n])\s*`+symbol+`:\s*'<path\b`)
	}
	notifications := readEmbeddedPage(t, "notifications.html") + readBrandFile(t, "webui/js/notifications.js")
	for name, source := range map[string]string{"notifications.html": notifications, "ui.js": ui, "connections.js": connections} {
		if regexp.MustCompile(`class=["']fa-|icon:\s*['"]fa-|/static/css/icons\.css`).MatchString(source) {
			t.Errorf("%s 不应使用可能降级为字符的字体图标", name)
		}
	}
	for _, symbol := range []string{
		`#icon-refresh`, `#icon-arrow-left`, `id="notifSaveBtn" class="bb"`, `#icon-send`,
		`icon:'telegram'`, `icon:'mail'`, `icon:'message'`, `icon:'webhook'`,
	} {
		assertBrandPatterns(t, "notifications.html", notifications, regexp.QuoteMeta(symbol))
	}
	sprite := readBrandFile(t, "webui/images/ui-icons.svg")
	for _, id := range []string{
		"icon-guide", "icon-bell", "icon-settings", "icon-backup-settings",
		"icon-backup-library", "icon-lock", "icon-restore", "icon-folder-check",
		"icon-network-check", "icon-pair", "icon-unpack", "icon-lock-open",
		"icon-shield-unlock", "icon-refresh", "icon-log-out", "icon-save",
		"icon-send", "icon-telegram", "icon-mail", "icon-message", "icon-webhook",
	} {
		assertBrandPatterns(t, "共享 SVG 图标库", sprite, `id="`+id+`"`)
	}
	assertBrandImageResponse(t, newLoginTestApp(t).setupRoutes(), "/static/images/ui-icons.svg")
}

func TestOnboardingStatusUsesSVGInsteadOfTextGlyphs(t *testing.T) {
	markup := readEmbeddedPage(t, "onboarding.html")
	script, err := os.ReadFile("webui/js/onboarding.js")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"onboarding.html": markup, "onboarding.js": string(script)} {
		if strings.Contains(content, "✓") {
			t.Errorf("%s 不应把对勾字符当作图标", name)
		}
	}
	if !strings.Contains(markup, `#icon-check`) {
		t.Fatal("向导状态应使用共享 SVG 对勾图标")
	}
}

func TestDeviceIdentityLabelAndBatteryIconStayShared(t *testing.T) {
	presentation := readBrandFile(t, "webui/js/device-presentation.js")
	assertBrandPatterns(t, "完整设备身份", brandSection(t, presentation, "export function deviceDisplayLabel(", "export function deviceIdentitySubtitle("), `device\?\.name\|\|deviceKind\(device\)`, `shortDeviceModel\(device\)`)
	assertBrandPatterns(t, "电量 SVG", brandSection(t, readBrandFile(t, "webui/js/ui.js"), "export function batteryIcon(", "export function hydrateIcons("), `<svg class="battery-icon"[^>]*viewBox="0 0 28 15"[^>]*aria-hidden="true"`, `<rect\b[^>]*width="23"[^>]*height="12"`, `23 \* level / 100`, `charging \? '#34c759'`)
}

func TestPagesRetainNativeAndSharedCornerRadiusDesign(t *testing.T) {
	assertBrandCSS(t, readBrandStylesheet(t, "login.html", "css/login.css"), map[string]string{
		".login-card":   "border-radius:22px",
		".login-submit": "border-radius:14px",
	})
	assertBrandCSS(t, readBrandStylesheet(t, "notifications.html", "css/app.css"), map[string]string{
		".gp": "border-radius:12px",
		".bt": "border-radius:14px",
		".sw": "border-radius:16px",
	})
	assertBrandCSS(t, readBrandStylesheet(t, "notifications.html", "css/notifications.css"), map[string]string{
		".notifications-page .iphonebackup-in": "border-radius:10px",
	})
	assertBrandCSS(t, readBrandStylesheet(t, "onboarding.html", "css/native-onboarding.css"), map[string]string{
		":root":                  "--bg:#f2f2f7;--ink:#000;--blue:#007aff",
		":root[data-theme=dark]": "--bg:#000;--ink:#fff;--blue:#0a84ff",
		"body":                   "background:var(--bg)",
		".topbar":                "position:fixed;display:grid;align-items:center",
		".nav-title":             "grid-column:2;font-size:17px;font-weight:600",
		".home-button":           "min-height:44px",
		".manage-nav":            "position:fixed;bottom:0;grid-template-columns:repeat(4,minmax(0,1fr))",
	})
	assertBrandCSS(t, readBrandStylesheet(t, "onboarding.html", "css/onboarding.css"), map[string]string{
		".panels":                                "background:var(--surface);border-radius:12px",
		".step-row":                              "border-radius:10px",
		".panel-actions button,.panel-actions a": "border-radius:10px;min-height:44px",
		".device-choices":                        "border-radius:10px;overflow:hidden",
	})
}
