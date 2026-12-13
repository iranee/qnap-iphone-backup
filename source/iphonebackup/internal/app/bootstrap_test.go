package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"

	"iphonebackup/internal/backupstore"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunReturnsImmediatelyWhenContextIsAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan error, 1)
	go func() {
		done <- Run(ctx)
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("Run() did not return immediately for an already-cancelled context")
	}
}

func TestRunReportsEnglishRuntimeConfigError(t *testing.T) {
	t.Setenv("PORT", "not-a-port")
	_, configErr := loadRuntimeConfig(os.Getenv)
	if configErr == nil {
		t.Fatal("loadRuntimeConfig() unexpectedly succeeded")
	}

	err := Run(context.Background())
	want := "event=config.invalid Invalid runtime configuration: " + configErr.Error()
	if err == nil || err.Error() != want {
		t.Fatalf("Run() error = %q, want %q", err, want)
	}
	if strings.HasPrefix(err.Error(), "event=application.failed Application failed: ") {
		t.Fatalf("runtime config error gained application prefix: %q", err)
	}
}

func TestStartupRejectsOccupiedPortBeforeInitializingState(t *testing.T) {
	for _, setup := range []bool{false, true} {
		name := "normal"
		if setup {
			name = "storage-setup"
		}
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			cfg := defaultRuntimeConfig()
			cfg.ListenAddr = "127.0.0.1"
			cfg.Port = listener.Addr().(*net.TCPAddr).Port
			cfg.ConfigsRoot = filepath.Join(t.TempDir(), "configs")
			cfg.BackupsRoot = filepath.Join(t.TempDir(), "backups")
			cfg.ToolsDir = t.TempDir()
			cfg.RuntimeDir = t.TempDir()
			cfg.PairingDir = t.TempDir()
			cfg.AuthEnabled = true
			cfg.AdminPasswordFile = filepath.Join(t.TempDir(), "missing-password")
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if setup {
				cfg.StorageConfigFile = filepath.Join(t.TempDir(), "storage.json")
				_, err = prepareStorage(ctx, cfg)
			} else {
				err = run(ctx, cfg)
			}
			var networkError *net.OpError
			if !errors.As(err, &networkError) || networkError.Op != "listen" {
				t.Fatalf("occupied port did not stop startup first: %v", err)
			}
			if _, err := os.Stat(cfg.ConfigsRoot); !os.IsNotExist(err) {
				t.Fatalf("occupied port initialized application state: %v", err)
			}
		})
	}
}

func TestStartupServesHTTPBeforeHistoryAndKeepsInvalidHistoryReadOnly(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		name, finalState := "valid", "ready"
		if corrupt {
			name, finalState = "invalid-generation", "degraded"
		}
		t.Run(name, func(t *testing.T) {
			globals := map[*string]string{}
			for _, p := range []*string{&dirConfigs, &dirBackups, &dirBackupBase, &configFile, &notificationConfigFile, &cmdIdeviceID, &cmdIdevicePair, &cmdIdeviceInfo, &cmdIdevicebackup2, &cmdIdeviceAssertion, &cmdUSBMuxd, &cmdNetmuxd, &cmdAddDevice, &cmdPlistutil, &cmdSQLite3, &opensslConfPath} {
				globals[p] = *p
			}
			t.Cleanup(func() {
				for p, value := range globals {
					*p = value
				}
			})
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			cfg := defaultRuntimeConfig()
			cfg.ListenAddr, cfg.Port = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
			cfg.ToolsDir, cfg.RuntimeDir, cfg.PairingDir = t.TempDir(), t.TempDir(), t.TempDir()
			cfg.AuthEnabled, cfg.WiFiPowerAssertion = false, false
			app := newApplicationWithRuntime(context.Background(), cfg)
			app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
			app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
			g := backupstore.Generation{ID: strings.Repeat("a", 32), Kind: "unencrypted", CreatedAt: time.Now().UTC()}
			if corrupt {
				g.KeybagDigest = strings.Repeat("b", 64)
			}
			state := backupGenerations{Schema: 1, UDID: "CONTROL", Current: g.ID, Generations: map[string]backupstore.Generation{g.ID: g}}
			registry := app.generationRegistry()
			if err := os.MkdirAll(registry.root, 0700); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(registry.root, "CONTROL.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			registry.mu.Lock()
			locked := true
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- app.run(ctx) }()
			var stream *http.Response
			defer func() {
				if locked {
					registry.mu.Unlock()
				}
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Errorf("停止服务失败: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Error("服务未及时停止")
				}
				if stream != nil {
					stream.Body.Close()
				}
			}()
			base := "http://" + cfg.ServerAddress()
			client := &http.Client{Timeout: time.Second}
			awaitState := func(want string) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					response, err := client.Get(base + "/api/status")
					if err == nil {
						var status struct {
							StartupState string `json:"startup_state"`
						}
						err = json.NewDecoder(response.Body).Decode(&status)
						response.Body.Close()
						if err == nil && response.StatusCode == http.StatusOK && status.StartupState == want {
							return
						}
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatalf("未通过HTTP读到启动状态 %q", want)
			}
			awaitState("initializing")
			response, err := client.Get(base + "/")
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("历史初始化被阻塞时主页不可用: %d", response.StatusCode)
			}
			registry.mu.Unlock()
			locked = false
			awaitState(finalState)
			streamTransport := &http.Transport{ResponseHeaderTimeout: 2 * time.Second}
			defer streamTransport.CloseIdleConnections()
			stream, err = (&http.Client{Transport: streamTransport}).Get(base + "/api/events")
			if err != nil {
				t.Fatal(err)
			}
			if stream.StatusCode != http.StatusOK {
				t.Fatalf("状态推送连接失败: %d", stream.StatusCode)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
				t.Fatalf("启动擅自改动代际记录: %v", err)
			}
			if corrupt {
				app.mu.RLock()
				storage := app.backupStorage
				app.mu.RUnlock()
				if storage != nil {
					t.Fatal("非法代际记录不应打开历史存储")
				}
				for _, automatic := range []bool{false, true} {
					if job, err := app.beginBackupJob("CONTROL", "", "", automatic); job != nil || err == nil {
						t.Fatalf("保护状态接受了备份任务: automatic=%v, err=%v", automatic, err)
					}
				}
			}
		})
	}
}

func TestExitErrorsUseStableEnglishEvents(t *testing.T) {
	cause := errors.New("boom")
	if got := newRuntimeConfigExitError(cause).Error(); got != "event=config.invalid Invalid runtime configuration: boom" {
		t.Fatalf("runtime config exit error = %q", got)
	}
	if got := newApplicationExitError(cause).Error(); got != "event=application.failed Application failed: boom" {
		t.Fatalf("application exit error = %q", got)
	}
}

func TestExitErrorsPreserveOriginalDiagnosticAndCause(t *testing.T) {
	cause := errors.New("open /备份/我的设备: 原始诊断")
	for _, wrap := range []func(error) error{newRuntimeConfigExitError, newApplicationExitError} {
		err := wrap(cause)
		if !errors.Is(err, cause) || !strings.HasSuffix(err.Error(), cause.Error()) {
			t.Fatalf("exit error changed the original diagnostic or cause: %v", err)
		}
	}
}
