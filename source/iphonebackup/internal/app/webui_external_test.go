package app

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func externalWebUIFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("webui")); err != nil {
		t.Fatal(err)
	}
	return root
}

// Keep boundary tests independent of the checked-in UI and its migration timing.
func staticWebUIFixture(t *testing.T) (string, http.Handler) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"ui-messages.json":        `{"en":{"login.title":"Sign in"},"zh-CN":{"login.title":"登录"}}`,
		"third-party-notices.txt": "test notices\n",
		"app-version.json":        `{"version":"1.227"}`,
		"manifest.webmanifest":    `{"name":"test","display":"standalone"}`,
		"css/test.css":            "body { color: black; }\n",
		"js/test.js":              "window.test = true;\n",
		"js/nested/test.js":       "window.nested = true;\n",
		"images/test.svg":         `<svg xmlns="http://www.w3.org/2000/svg"></svg>`,
		"css/page.HTML":           "private nested HTML",
		"images/page.htm":         "private nested HTML",
		"js/page.xhtml":           "private nested HTML",
		"private.txt":             "private root file",
	}
	for _, name := range []string{"next.html", "login.html", "onboarding.html", "notifications.html"} {
		files[name] = "private template: " + name
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := defaultRuntimeConfig()
	cfg.WebUIDir = root
	cfg.ConfigsRoot = t.TempDir()
	app := newApplicationWithRuntime(context.Background(), cfg)
	return root, app.setupRoutes()
}

func TestFlatWebUIStaticGETAndHEAD(t *testing.T) {
	root, handler := staticWebUIFixture(t)
	for _, asset := range []struct{ name, contentType string }{
		{"css/test.css", "text/css"},
		{"js/test.js", "javascript"},
		{"js/nested/test.js", "javascript"},
		{"images/test.svg", "image/svg+xml"},
		{"ui-messages.json", "application/json"},
		{"third-party-notices.txt", "text/plain"},
		{"app-version.json", "application/json"},
		{"manifest.webmanifest", "application/manifest+json"},
	} {
		want, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(asset.name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			t.Run(method+"/"+asset.name, func(t *testing.T) {
				rr := performRequest(handler, method, "/static/"+asset.name+"?v=flat-test", nil, nil)
				if rr.Code != http.StatusOK || !strings.Contains(rr.Header().Get("Content-Type"), asset.contentType) || rr.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
					t.Fatalf("asset status=%d headers=%v", rr.Code, rr.Header())
				}
				if method == http.MethodGet && rr.Body.String() != string(want) || method == http.MethodHead && rr.Body.Len() != 0 {
					t.Fatalf("unexpected %s body %q", method, rr.Body.String())
				}
			})
		}
	}
	rr := performRequest(handler, http.MethodPost, "/static/js/test.js", nil, nil)
	if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST status=%d headers=%v", rr.Code, rr.Header())
	}
}

func TestFlatWebUIStaticRejectsPrivateAndInvalidPaths(t *testing.T) {
	_, handler := staticWebUIFixture(t)
	for _, path := range []string{
		"/static", "/static/", "/static/css", "/static/css/", "/static/js", "/static/js/", "/static/images", "/static/images/",
		"/static/js/nested", "/static/js/nested/", "/static/missing.js", "/static/js/missing.js", "/static/private.txt",
		"/static/next.html", "/static/login.html", "/static/onboarding.html", "/static/notifications.html",
		"/static/templates/next.html", "/static/static/js/test.js", "/static/css/page.HTML", "/static/images/page.htm", "/static/js/page.xhtml",
		"/static/../next.html", "/static/css/../../next.html", "/static/css/../js/test.js", "/static/js/./test.js", "/static//js/test.js",
		"/static/%2e%2e/next.html", "/static/css/%2e%2e/%2e%2e/next.html", "/static/css/%2E%2E%2Fnext.html",
		"/static/%252e%252e/next.html", "/static/js/%2e/test.js", "/static/%2fjs/test.js", "/static/js/test.js/",
		"/static/js/..%5cnext.html", "/static/js/test.js%3Asecret", "/static/js/test.js%00", "/static/js/test.js/extra",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			t.Run(method+path, func(t *testing.T) {
				rr := performRequest(handler, method, path, nil, nil)
				if rr.Code != http.StatusNotFound || rr.Header().Get("Location") != "" {
					t.Fatalf("private or invalid path must be 404 without redirects: status=%d headers=%v", rr.Code, rr.Header())
				}
			})
		}
	}
}

func TestFlatWebUIStaticRejectsSymlinks(t *testing.T) {
	for _, mode := range []string{"outside-file", "outside-directory", "template-alias", "catalog-alias", "asset-directory"} {
		t.Run(mode, func(t *testing.T) {
			root, handler := staticWebUIFixture(t)
			outside := t.TempDir()
			secret := filepath.Join(outside, "secret.js")
			if err := os.WriteFile(secret, []byte("private outside file"), 0644); err != nil {
				t.Fatal(err)
			}
			link, target, request := filepath.Join(root, "js", "linked.js"), secret, "/static/js/linked.js"
			switch mode {
			case "outside-directory":
				link, target, request = filepath.Join(root, "js", "linked"), outside, "/static/js/linked/secret.js"
			case "template-alias":
				target = filepath.Join("..", "next.html")
			case "catalog-alias":
				link, target, request = filepath.Join(root, "ui-messages.json"), "next.html", "/static/ui-messages.json"
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
			case "asset-directory":
				link, target, request = filepath.Join(root, "css"), outside, "/static/css/secret.js"
				if err := os.Rename(link, link+"-original"); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, link); err != nil {
				if runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(1314)) || errors.Is(err, fs.ErrPermission)) {
					t.Skipf("Windows symlink privilege unavailable: %v", err)
				}
				t.Fatal(err)
			}
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rr := performRequest(handler, method, request, nil, nil)
				if rr.Code != http.StatusNotFound {
					t.Fatalf("symlink must not expose a file: %s status=%d body=%q", method, rr.Code, rr.Body.String())
				}
			}
		})
	}
}

func TestExternalWebUIUsesConfiguredDirectory(t *testing.T) {
	root := externalWebUIFixture(t)
	pages := map[string]string{"/": "next.html"}
	for _, name := range pages {
		path := filepath.Join(root, name)
		markup, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(markup, []byte("<span hidden>external-"+name+"-marker</span>")...), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := defaultRuntimeConfig()
	cfg.WebUIDir = root
	app := newApplicationWithRuntime(context.Background(), cfg)
	handler := app.setupRoutes()
	for route, name := range pages {
		response := performRequest(handler, http.MethodGet, route, nil, nil)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "external-"+name+"-marker") {
			t.Fatalf("external template %s not served at %s: status=%d", name, route, response.Code)
		}
		if name == "next.html" {
			body := response.Body.String()
			links := regexp.MustCompile(`<link rel="stylesheet" data-next-style href="(/static/css/app\.css\?v=[^"\s]+)">`).FindAllStringSubmatch(body, -1)
			if len(links) != 1 || strings.Count(body, "data-next-style") != 1 {
				t.Fatal("next page must load exactly one marked external app stylesheet")
			}
			if regexp.MustCompile(`(?i)</?style\b|\sstyle\s*=`).MatchString(body) {
				t.Fatal("next page must not contain inline CSS")
			}
			css, err := os.ReadFile(filepath.Join(root, "css", "app.css"))
			if err != nil {
				t.Fatal(err)
			}
			stylesheet := performRequest(handler, http.MethodGet, links[0][1], nil, nil)
			if stylesheet.Code != http.StatusOK || stylesheet.Body.String() != string(css) || len(css) == 0 || !strings.HasPrefix(stylesheet.Header().Get("Content-Type"), "text/css") {
				t.Fatal("next app stylesheet must be served unchanged from the configured directory as CSS")
			}
		}
	}
	if response := performRequest(handler, http.MethodGet, "/static/../templates/next.html", nil, nil); strings.Contains(response.Body.String(), "{{.Locale}}") {
		t.Fatal("raw templates must not be exposed through static routes")
	}
}

func TestExternalStaticChangesWithoutRecompile(t *testing.T) {
	root := externalWebUIFixture(t)
	cfg := defaultRuntimeConfig()
	cfg.WebUIDir = root
	handler := newApplicationWithRuntime(context.Background(), cfg).setupRoutes()
	for _, content := range []string{"window.externalValue=1;", "window.externalValue=200;"} {
		if err := os.WriteFile(filepath.Join(root, "js", "editable.js"), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		response := performRequest(handler, http.MethodGet, "/static/js/editable.js", nil, nil)
		if response.Code != http.StatusOK || response.Body.String() != content {
			t.Fatalf("disk change not visible: status=%d body=%q", response.Code, response.Body.String())
		}
	}
}

func TestExternalCatalogIsApplicationScoped(t *testing.T) {
	original := newApplication()
	if err := original.loadWebUI(); err != nil {
		t.Fatal(err)
	}
	root := externalWebUIFixture(t)
	path := filepath.Join(root, "ui-messages.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), "Sign in", "External sign in"))
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg := defaultRuntimeConfig()
	cfg.WebUIDir = root
	changed := newApplicationWithRuntime(context.Background(), cfg)
	handler := changed.setupRoutes()
	if changed.uiText("en", "login.title") != "External sign in" || original.uiText("en", "login.title") != "Sign in" {
		t.Fatal("catalogs must use their own external directory")
	}
	response := performRequest(handler, http.MethodGet, "/static/ui-messages.js", nil, nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "External sign in") {
		t.Fatal("browser catalog differs from server catalog")
	}
}

func TestExternalWebUIRejectsMissingAndInvalidResources(t *testing.T) {
	for _, mode := range []string{"missing", "invalid-template", "invalid-catalog"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			if mode != "missing" {
				root = externalWebUIFixture(t)
				name, text := "login.html", "{{"
				if mode == "invalid-catalog" {
					name, text = "ui-messages.json", "{}"
				}
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0644); err != nil {
					t.Fatal(err)
				}
			}
			cfg := defaultRuntimeConfig()
			cfg.WebUIDir = root
			cfg.ConfigsRoot = filepath.Join(t.TempDir(), "must-not-be-created")
			if err := run(context.Background(), cfg); err == nil {
				t.Fatal("invalid external resources must stop startup")
			}
			if _, err := os.Stat(cfg.ConfigsRoot); !os.IsNotExist(err) {
				t.Fatal("invalid UI must be rejected before application writes")
			}
		})
	}
}
