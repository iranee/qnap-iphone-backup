package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/i18n"
)

// 单 worker 的另一事件充当队列屏障，确保断言覆盖异步通知而无需 sleep。
func capturePolicyNotifications(t *testing.T, app *application) (*MockNotifier, func()) {
	t.Helper()
	manager := newNotificationManagerWithLimits(1, 100)
	t.Cleanup(manager.Close)
	sink := &MockNotifier{name: "policy_events", enabled: true}
	barrier := &MockNotifier{name: "policy_barrier", enabled: true}
	for _, notifier := range []*MockNotifier{sink, barrier} {
		if err := manager.AddNotifier(notifier); err != nil {
			t.Fatal(err)
		}
	}
	manager.SetNotificationRules(map[string][]string{
		string(notificationSystemError):   {sink.name},
		string(notificationBackupFailed):  {sink.name},
		string(notificationBackupSuccess): {barrier.name},
	})
	app.replaceNotificationManager(manager)
	return sink, func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		result := manager.SendAndWait(ctx, &notificationMessage{Type: notificationBackupSuccess})
		if result.Succeeded != 1 {
			t.Fatalf("等待通知队列失败: %+v", result)
		}
	}
}

func TestPairingValidationFailureDoesNotRePair(t *testing.T) {
	for _, tc := range []struct {
		name, output, code string
		err                error
	}{
		{"missing", "No device found with udid PHONE.", "device_unavailable", errors.New("exit status 1")},
		{"timeout", "", "connection_timeout", context.DeadlineExceeded},
		{"transport", "ERROR: Could not connect to lockdownd, error code -8", "connection_unavailable", errors.New("exit status 1")},
		{"locked", "ERROR: Could not validate with device PHONE because a passcode is set.", "device_locked", errors.New("exit status 1")},
		{"prohibited", "ERROR: Pairing is not possible over this connection.\nTo perform a wireless pairing use the -w command line switch.", "pairing_not_supported", errors.New("exit status 1")},
		{"unknown", "unhandled error code -99", "pair_validation_failed", errors.New("exit status 1")},
	} {
		for _, connection := range []string{connectTypeUSB, connectTypeNetwork} {
			t.Run(tc.name+"/"+connection, func(t *testing.T) {
				app := newApplication()
				d := &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connection)}
				app.devices[d.UDID] = d
				registerOperationStateDevice(app, d.UDID)
				sink, flush := capturePolicyNotifications(t, app)
				var commands []string
				app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
					commands = append(commands, args[len(args)-1])
					return []byte(tc.output), tc.err
				}
				app.pairDevice(d)
				flush()
				if strings.Join(commands, ",") != "validate" {
					t.Errorf("校验失败不得盲目重新配对: %v", commands)
				}
				state := operationStateForTest(app, d.UDID)
				if state.PairingErrorCode != tc.code || state.PairingError == "" || strings.Contains(state.PairingError, "PHONE") {
					t.Errorf("错误分类或页面提示不正确: %+v", state)
				}
				if sink.Count() != 0 {
					t.Errorf("单次配对检查不得推送系统告警: %d", sink.Count())
				}
			})
		}
	}
}

func TestPairingNetworkRequiresUSBWithoutPairCommand(t *testing.T) {
	app := newApplication()
	d := &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.devices[d.UDID] = d
	registerOperationStateDevice(app, d.UDID)
	var commands []string
	app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		commands = append(commands, args[len(args)-1])
		return []byte("ERROR: Device PHONE is not paired with this host"), errors.New("exit status 1")
	}
	app.pairDevice(d)
	state := operationStateForTest(app, d.UDID)
	if strings.Join(commands, ",") != "validate" || state.PairingErrorCode != "pairing_required" || !strings.Contains(state.PairingError, "USB") {
		t.Fatalf("网络设备应提示 USB 配对且不执行 pair: commands=%v state=%+v", commands, state)
	}
}

func TestPairingDeviceDisappearsBeforeUSBPair(t *testing.T) {
	app := newApplication()
	d := &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
	app.devices[d.UDID] = d
	registerOperationStateDevice(app, d.UDID)
	sink, flush := capturePolicyNotifications(t, app)
	app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		if argsHas(args, "validate") {
			return []byte("ERROR: Device PHONE is not paired with this host"), errors.New("exit status 1")
		}
		return []byte("No device found with udid PHONE."), errors.New("exit status 1")
	}
	app.pairDevice(d)
	flush()
	if state := operationStateForTest(app, d.UDID); state.PairingErrorCode != "device_unavailable" {
		t.Errorf("执行 pair 前离线应报告设备不可见: %+v", state)
	}
	if sink.Count() != 0 {
		t.Fatal("USB 配对期间掉线不应推送系统错误")
	}
}

func TestPairingTrustRetryDoesNotRePairUnavailableOrNetworkDevice(t *testing.T) {
	for _, connection := range []string{connectTypeUSB, connectTypeNetwork} {
		t.Run(connection, func(t *testing.T) {
			app := newApplication()
			d := &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connection)}
			app.devices[d.UDID] = d
			registerOperationStateDevice(app, d.UDID)
			pairCalls := 0
			app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
				if argsHas(args, "pair") {
					pairCalls++
				}
				if connection == connectTypeNetwork {
					return []byte("ERROR: Device PHONE is not paired with this host"), errors.New("exit status 1")
				}
				return []byte("No device found with udid PHONE."), errors.New("exit status 1")
			}
			app.retryPairAfterTrustWithSchedule(d.UDID, time.Millisecond, 2)
			if pairCalls != 0 {
				t.Fatalf("信任重试不能在离线或网络连接上重新配对: %d", pairCalls)
			}
		})
	}
}

func TestPairingStartupAdmission(t *testing.T) {
	for _, state := range []string{"", "ready", "initializing", "degraded"} {
		t.Run("startup="+state, func(t *testing.T) {
			app, d, _ := pairingMediaFixture(t)
			app.startupState = state
			release, err := app.beginPairing(d)
			if state == "" || state == "ready" {
				if err != nil || release == nil {
					t.Fatalf("ready pairing was rejected: %v", err)
				}
				if !pairingMediaHeld(app, d.UDID) {
					t.Error("ready pairing did not acquire its lease")
				}
				release()
			} else {
				if release != nil {
					release()
					t.Error("protected startup acquired a pairing lease")
				}
				var coded *i18n.Error
				if !errors.As(err, &coded) || coded.Code != i18n.HistoryUnavailable {
					t.Fatalf("protected startup error = %v", err)
				}
				// 已派发的信任重试也必须在租约准入处退出，不能调用设备工具。
				app.retryPairAfterTrustWithSchedule(d.UDID, 0, 1)
			}
			if pairingMediaHeld(app, d.UDID) {
				t.Fatal("pairing lease leaked")
			}
		})
	}
}

func TestPairingProtectedStartupOnlyValidates(t *testing.T) {
	for _, startup := range []string{"initializing", "degraded"} {
		for _, connection := range []string{connectTypeUSB, connectTypeNetwork} {
			for _, tc := range []struct {
				name, output, state, code string
				err                       error
			}{
				{"paired", "", pairingStatePaired, "", nil},
				{"needs_pair", "not paired", pairingStateFailed, "pairing_required", errors.New("exit status 1")},
				{"needs_trust", "Please accept the trust dialog", pairingStateWaitingForTrust, "trust_required", errors.New("exit status 1")},
			} {
				t.Run(startup+"/"+connection+"/"+tc.name, func(t *testing.T) {
					app, d, _ := pairingMediaFixture(t)
					app.startupState = startup
					d.Connection = connection
					app.devices[d.UDID].Connection = connection
					var commands []string
					app.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
						if bin != cmdIdevicePair || pairingMediaHeld(app, d.UDID) {
							t.Error("protected startup must only validate without a pairing lease")
						}
						commands = append(commands, args[len(args)-1])
						return []byte(tc.output), tc.err
					}
					end, err := app.beginConnectionTask(d)
					if err != nil {
						t.Fatal(err)
					}
					ok := app.pairDeviceInTask(d)
					end()
					if ok != (tc.err == nil) || strings.Join(commands, ",") != "validate" {
						t.Fatalf("protected pairing result=%v commands=%v", ok, commands)
					}
					state := operationStateForTest(app, d.UDID)
					if state.PairingState != tc.state || state.PairingErrorCode != tc.code {
						t.Fatalf("validation status was not published: %+v", state)
					}
				})
			}
		}
	}
}

func TestPairingReadyStartupStillPairs(t *testing.T) {
	for _, startup := range []string{"", "ready"} {
		t.Run("startup="+startup, func(t *testing.T) {
			app, d, _ := pairingMediaFixture(t)
			app.startupState = startup
			var commands []string
			app.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
				if bin != cmdIdevicePair || !pairingMediaHeld(app, d.UDID) {
					t.Error("ready pairing must retain its lease")
				}
				commands = append(commands, args[len(args)-1])
				if len(commands) == 1 {
					return nil, errors.New("not paired")
				}
				return nil, nil
			}
			app.pairDevice(d)
			if strings.Join(commands, ",") != "validate,pair,validate" || operationStateForTest(app, d.UDID).PairingState != pairingStatePaired || pairingMediaHeld(app, d.UDID) {
				t.Fatalf("ready pairing sequence or cleanup changed: %v", commands)
			}
		})
	}
}

func TestErrorLoggingDoesNotSendNotification(t *testing.T) {
	app := newApplication()
	sink, flush := capturePolicyNotifications(t, app)
	app.addErrorLog("PHONE", "普通操作错误")
	flush()
	if sink.Count() != 0 {
		t.Fatal("写错误日志不应隐式发送通知")
	}
}
