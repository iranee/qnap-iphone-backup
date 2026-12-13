package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestWiFiSetupRequiresReadback(t *testing.T) {
	for _, tt := range []struct {
		name, output string
		failed       bool
		want         int
	}{
		{"enabled", `{"state":"enabled","enabled":true}`, false, http.StatusOK},
		{"false", `{"state":"enabled","enabled":false}`, false, http.StatusBadGateway},
		{"missing", `{"state":"enabled"}`, false, http.StatusBadGateway},
		{"unset", `{"state":"readback_failed","enabled":null}`, false, http.StatusBadGateway},
		{"process_failed", `{"state":"enabled","enabled":true}`, true, http.StatusBadGateway},
		{"invalid", `EnableWifiConnections=true`, false, http.StatusBadGateway},
		{"warning", "library warning\n{\"state\":\"enabled\",\"enabled\":true}\ncleanup warning\n", false, http.StatusOK},
		{"ambiguous", "{\"state\":\"disabled\",\"enabled\":false}\n{\"state\":\"enabled\",\"enabled\":true}", false, http.StatusBadGateway},
		{"crashed", "", true, http.StatusBadGateway},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := nativeTestApp(t)
			a.runtimeConfig.ToolsDir = "/private/tools"
			a.devices["DEMO-USB"] = &device{UDID: "DEMO-USB", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
			// Wi-Fi 设置只对已登记的设备开放。
			a.configs["DEMO-USB"] = &backupConfig{UDID: "DEMO-USB", RegistrationState: registrationRegistered}
			var calls []string
			a.cmdRunner = func(_ context.Context, name string, args, env []string) ([]byte, error) {
				calls = append(calls, filepath.Base(name))
				if !reflect.DeepEqual(args[:2], []string{"-u", "DEMO-USB"}) {
					t.Fatalf("wrong target: %v", args)
				}
				if name == cmdIdevicePair {
					if args[2] != "validate" {
						t.Fatal("must not re-pair")
					}
					return nil, nil
				}
				if name != a.wifiSetupTool() || args[2] != "enable" {
					t.Fatal("wrong helper")
				}
				if tt.failed {
					return []byte(tt.output), errors.New("synthetic error")
				}
				return []byte(tt.output), nil
			}
			w := httptest.NewRecorder()
			a.handleWiFiSetup(w, httptest.NewRequest(http.MethodPost, "/api/wifi-setup/DEMO-USB", nil))
			if w.Code != tt.want {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if len(calls) != 2 {
				t.Fatalf("calls: %v", calls)
			}
			d := a.devices["DEMO-USB"]
			if tt.want == http.StatusOK {
				if d.wifiSetupRevision != 1 || d.Details.WiFiEnabled == nil || !*d.Details.WiFiEnabled {
					t.Fatal("confirmed setup must commit Wi-Fi and advance its revision")
				}
			} else if d.wifiSetupRevision != 0 || d.Details.WiFiEnabled != nil {
				t.Fatal("failed setup must not commit Wi-Fi or advance its revision")
			}
			if a.backupInProgress["DEMO-USB"] || a.connectionTasks != 0 {
				t.Fatal("operation not released")
			}
			if a.deviceOperationStates["DEMO-USB"].PairingState == pairingStateFailed {
				t.Fatal("Wi-Fi failure invalidated USB trust")
			}
		})
	}
}

// Pause after the old Wi-Fi read, commit setup, then release the slow refresh.
// Exercise both copy/writeback paths and repeat after a fresh false readback.
func TestConnectionStateWiFiSetupSurvivesStaleDetails(t *testing.T) {
	for _, path := range []string{"refresh", "pairing"} {
		for _, stale := range []string{"false", "unknown"} {
			t.Run(path+"/"+stale, func(t *testing.T) {
				a := nativeTestApp(t)
				const udid = "SYNTHETIC-WIFI"
				a.devices[udid] = &device{UDID: udid, Connection: connectTypeUSB, IsOnline: true}
				a.configs[udid] = &backupConfig{UDID: udid, RegistrationState: registrationRegistered}
				refresh := func() {
					if path == "refresh" {
						a.refreshDetails()
						return
					}
					a.mu.RLock()
					d, generation := *a.devices[udid], a.deviceRefreshGeneration
					a.mu.RUnlock()
					a.pairDeviceAndUpdateInfoInTask(d, generation)
				}
				for round := 0; round < 2; round++ {
					wireless := deviceDetailsTestPlist(`<key>EnableWifiConnections</key><false/>`)
					if stale == "unknown" {
						wireless = deviceDetailsTestPlist("")
					}
					reader := deviceDetailsTestRunner(t, deviceDetailsTestPlist(deviceDetailsTestRoot),
						deviceDetailsTestPlist(`<key>TotalDiskCapacity</key><integer>128000000000</integer><key>AmountDataAvailable</key><integer>0</integer>`),
						wireless, "0", "false", nil)
					read, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
					var once sync.Once
					unblock := func() { once.Do(func() { close(resume) }) }
					t.Cleanup(unblock)
					a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
						if bin == a.wifiSetupTool() {
							return []byte(`{"state":"enabled","enabled":true}`), nil
						}
						if bin == cmdIdeviceInfo && argsHasPair(args, "-k", "ExternalConnected") {
							close(read)
							select {
							case <-resume:
							case <-ctx.Done():
								return nil, ctx.Err()
							}
						}
						return reader(ctx, bin, args, env)
					}
					go func() { defer close(done); refresh() }()
					select {
					case <-read:
					case <-time.After(5 * time.Second):
						t.Fatal("detail refresh did not reach the writeback barrier")
					}
					w := httptest.NewRecorder()
					a.handleWiFiSetup(w, httptest.NewRequest(http.MethodPost, "/api/wifi-setup/"+udid, nil))
					a.mu.RLock()
					committed := cloneDevice(a.devices[udid])
					a.mu.RUnlock()
					unblock()
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Fatal("detail refresh did not finish")
					}
					if w.Code != http.StatusOK || committed.Details.WiFiEnabled == nil || !*committed.Details.WiFiEnabled {
						t.Fatalf("setup did not commit: status=%d body=%s", w.Code, w.Body.String())
					}
					current := cloneDevice(a.devices[udid])
					if current.wifiSetupRevision != uint64(round+1) {
						t.Errorf("revision=%d, want %d", current.wifiSetupRevision, round+1)
					}
					if current.Details.WiFiEnabled == nil || !*current.Details.WiFiEnabled {
						t.Errorf("round %d: stale %s details overwrote successful Wi-Fi setup", round, stale)
					}
					// Only Wi-Fi may be retained; all other measured fields must publish.
					current.Details.WiFiEnabled = deviceDetailBool(false)
					assertDeviceDetailsTestSuccess(t, current)
					a.cmdRunner = deviceDetailsTestSuccessRunner(t)
					refresh()
					assertDeviceDetailsTestSuccess(t, a.devices[udid])
					if !*committed.Details.WiFiEnabled {
						t.Fatal("new readback mutated a previously published Wi-Fi scalar")
					}
				}
			})
		}
	}
}

func TestWiFiSetupAuthenticationAndCSRF(t *testing.T) {
	for _, tc := range []struct {
		name, token, site string
		authenticated     bool
		want              int
	}{
		{"unauthenticated", "synthetic-token", "same-origin", false, http.StatusUnauthorized},
		{"missing token", "", "same-origin", true, http.StatusForbidden},
		{"wrong token", "wrong", "same-origin", true, http.StatusForbidden},
		{"cross site", "synthetic-token", "cross-site", true, http.StatusForbidden},
		{"valid", "synthetic-token", "same-origin", true, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := nativeTestApp(t)
			a.authManager = testAuthManager("synthetic-password")
			a.csrfManager = &csrfManager{token: "synthetic-token"}
			a.devices["DEMO-USB"] = &device{UDID: "DEMO-USB", Connection: connectTypeUSB, IsOnline: true}
			a.configs["DEMO-USB"] = &backupConfig{UDID: "DEMO-USB", RegistrationState: registrationRegistered}
			calls := 0
			a.cmdRunner = func(_ context.Context, _ string, _, _ []string) ([]byte, error) {
				calls++
				return []byte(`{"state":"enabled","enabled":true}`), nil
			}
			r := httptest.NewRequest(http.MethodPost, "/api/wifi-setup/DEMO-USB", nil)
			if tc.authenticated {
				r.SetBasicAuth("iPhoneBackup", "synthetic-password")
			}
			r.Header.Set(csrfHeader, tc.token)
			r.Header.Set("Sec-Fetch-Site", tc.site)
			w := httptest.NewRecorder()
			a.setupRoutes().ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.want, w.Body.String())
			}
			if (tc.want == http.StatusOK && calls != 2) || (tc.want != http.StatusOK && calls != 0) {
				t.Fatalf("unexpected command count: %d", calls)
			}
		})
	}
}

func TestWiFiSetupRejectsIneligibleDevice(t *testing.T) {
	for _, name := range []string{"wifi", "offline", "busy", "untrusted", "changed", "epoch", "canceled", "get"} {
		t.Run(name, func(t *testing.T) {
			a := nativeTestApp(t)
			d := &device{UDID: "DEMO-USB", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
			a.devices[d.UDID] = d
			// 已登记，这样每个子项拒绝的原因才是它自己要守护的那一条。
			a.configs[d.UDID] = &backupConfig{UDID: d.UDID, RegistrationState: registrationRegistered}
			switch name {
			case "wifi":
				d.Connection = connectionTypeDesc(connectTypeNetwork)
			case "offline":
				d.IsOnline = false
			case "busy":
				a.backupInProgress[d.UDID] = true
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			called := false
			a.cmdRunner = func(_ context.Context, bin string, _, _ []string) ([]byte, error) {
				if name == "untrusted" {
					return nil, errors.New("not paired")
				}
				if name == "changed" || name == "epoch" || name == "canceled" {
					if bin == cmdIdevicePair {
						return nil, nil
					}
					a.mu.Lock()
					switch name {
					case "changed":
						d.IsOnline = false
					case "epoch":
						a.connectionRevision++
					case "canceled":
						cancel()
					}
					a.mu.Unlock()
					return []byte(`{"state":"enabled","enabled":true}`), nil
				}
				called = true
				return nil, errors.New("unexpected call")
			}
			method := http.MethodPost
			if name == "get" {
				method = http.MethodGet
			}
			w := httptest.NewRecorder()
			a.handleWiFiSetup(w, httptest.NewRequest(method, "/api/wifi-setup/DEMO-USB", nil).WithContext(ctx))
			if w.Code < 400 || called {
				t.Fatalf("status=%d unexpected command=%v", w.Code, called)
			}
			if d.wifiSetupRevision != 0 || d.Details.WiFiEnabled != nil {
				t.Fatal("ineligible/canceled setup must not commit Wi-Fi or advance its revision")
			}
			var body map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
		})
	}
}
