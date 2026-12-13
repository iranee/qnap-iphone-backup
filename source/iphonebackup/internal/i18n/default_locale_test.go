package i18n

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestApplicationContextOverridesLegacyLocale(t *testing.T) {
	previous := DefaultLocale()
	defer SetDefaultLocale(previous)
	SetDefaultLocale("zh-CN")
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: "zh-CN"})
	r.Header.Set("Accept-Language", "zh-CN")
	if got := ResolveRequest(r.WithContext(WithLocale(r.Context(), "en"))); got != "en" {
		t.Fatalf("context lost to cookie/default: %q", got)
	}
	if ResolveRequest(r) != "zh-CN" || DefaultLocale() != "zh-CN" {
		t.Fatal("context changed request or process default")
	}
	if got := ResolveRequest(r.WithContext(WithLocale(r.Context(), "fr"))); got != "zh-CN" {
		t.Fatalf("unsupported context changed legacy negotiation: %q", got)
	}
}

func TestDeploymentDefaultLocale(t *testing.T) {
	t.Cleanup(func() { SetDefaultLocale("") })

	request := func(accept, cookie string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if accept != "" {
			r.Header.Set("Accept-Language", accept)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: cookie})
		}
		return r
	}

	SetDefaultLocale("zh-CN")
	if DefaultLocale() != "zh-CN" {
		t.Fatalf("default locale=%q", DefaultLocale())
	}
	for _, tc := range []struct{ accept, cookie, want string }{
		{"en-US,en;q=0.9", "", "zh-CN"},
		{"", "", "zh-CN"},
		{"en-US", "en", "en"},
		{"en-US", "not a locale", "zh-CN"},
		{"en-US", "ja", "zh-CN"},
		{"en-US", "de", "zh-CN"},
		{"en-US", "fr", "zh-CN"},
		{"en-US", "es", "zh-CN"},
		{"en-US", "corrupt", "zh-CN"},
		{"en-US", "%E0%A4%A", "zh-CN"},
		{"en-US", "en--US", "zh-CN"},
		{"en-US", "zh-CN", "zh-CN"},
	} {
		if got := ResolveRequest(request(tc.accept, tc.cookie)); got != tc.want {
			t.Errorf("accept=%q cookie=%q => %s; want %s", tc.accept, tc.cookie, got, tc.want)
		}
	}
	if HasExplicitLocale(request("", "")) || HasExplicitLocale(request("", "fr")) || !HasExplicitLocale(request("", "en")) {
		t.Fatal("explicit locale detection is wrong")
	}

	SetDefaultLocale("fr")
	if DefaultLocale() != "" {
		t.Fatalf("unsupported default must be ignored, got %q", DefaultLocale())
	}
	if got := ResolveRequest(request("en-US", "")); got != "en" {
		t.Fatalf("browser negotiation must apply without a default, got %s", got)
	}
}
