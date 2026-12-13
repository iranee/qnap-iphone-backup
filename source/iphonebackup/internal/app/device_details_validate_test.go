package app

import (
	"context"
	"errors"
	"testing"
)

// netmuxd 自行发现的设备上线不经过 RefreshDevices：明细刷新要先补一次只读校验，之后的读取才不带 -s。
func TestRefreshDetailsValidatesPairingBeforeRead(t *testing.T) {
	const udid = "SYNTHETIC-DETAILS"
	for _, tc := range []struct {
		name          string
		state         deviceOperationState
		validateOut   string
		validateErr   error
		wantValidate  int
		wantHandshake bool
		wantState     string
	}{
		{"unvalidated_then_paired", deviceOperationState{}, "", nil, 1, true, pairingStatePaired},
		{"unknown_then_paired", deviceOperationState{PairingState: pairingStateUnknown}, "", nil, 1, true, pairingStatePaired},
		{"transient_failure_retried", deviceOperationState{PairingState: pairingStateFailed, PairingErrorCode: "connection_timeout"}, "", nil, 1, true, pairingStatePaired},
		{"trust_lost_not_retried", deviceOperationState{PairingState: pairingStateFailed, PairingErrorCode: "pairing_required"}, "", nil, 0, false, pairingStateFailed},
		{"already_paired", deviceOperationState{PairingState: pairingStatePaired}, "", nil, 0, true, pairingStatePaired},
		{"waiting_for_trust_untouched", deviceOperationState{PairingState: pairingStateWaitingForTrust}, "", nil, 0, false, pairingStateWaitingForTrust},
		{"checking_untouched", deviceOperationState{PairingState: pairingStateChecking}, "", nil, 0, false, pairingStateChecking},
		{"validate_rejected", deviceOperationState{}, "ERROR: Device " + udid + " is not paired with this host", errors.New("exit status 1"), 1, false, pairingStateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newDeviceDetailsTestApp()
			app.startupState = "ready"
			app.deviceOperationStates[udid] = tc.state
			app.devices[udid] = &device{UDID: udid, Connection: connectTypeUSB, IsOnline: true}
			details := deviceDetailsTestSuccessRunner(t)
			var validates, reads, simpleReads int
			app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
				if bin == cmdIdevicePair {
					if !argsHas(args, "validate") || argsHas(args, "pair") {
						t.Errorf("明细刷新只允许只读校验: %v", args)
					}
					if reads > 0 {
						t.Error("校验必须先于详情读取")
					}
					validates++
					return []byte(tc.validateOut), tc.validateErr
				}
				reads++
				if argsHas(args, "-s") {
					simpleReads++
				}
				return details(ctx, bin, args, env)
			}
			app.refreshDetails()
			if validates != tc.wantValidate {
				t.Fatalf("validate 次数=%d, want %d", validates, tc.wantValidate)
			}
			if reads == 0 {
				t.Fatal("没有读取详情")
			}
			if tc.wantHandshake && simpleReads != 0 || !tc.wantHandshake && simpleReads != reads {
				t.Fatalf("免握手读取 %d/%d, wantHandshake=%v", simpleReads, reads, tc.wantHandshake)
			}
			if got := app.deviceOperationStates[udid].PairingState; got != tc.wantState {
				t.Fatalf("配对状态=%q, want %q", got, tc.wantState)
			}
			if tc.name == "validate_rejected" && app.deviceOperationStates[udid].PairingErrorCode != "pairing_required" {
				t.Fatalf("错误码=%q", app.deviceOperationStates[udid].PairingErrorCode)
			}
			if app.pairingInProgress[udid] {
				t.Fatal("校验结束后必须释放占用")
			}
		})
	}
}

func TestRefreshDetailsSkipsValidationWhileDeviceBusy(t *testing.T) {
	const udid = "SYNTHETIC-DETAILS"
	app := newDeviceDetailsTestApp()
	app.startupState = "ready"
	app.devices[udid] = &device{UDID: udid, Connection: connectTypeUSB, IsOnline: true}
	app.backupInProgress[udid] = true
	details := deviceDetailsTestSuccessRunner(t)
	app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		if bin == cmdIdevicePair {
			t.Error("备份进行中不应发起校验")
		}
		return details(ctx, bin, args, env)
	}
	app.refreshDetails()
	if got := app.deviceOperationStates[udid].PairingState; got != "" {
		t.Fatalf("配对状态=%q", got)
	}
}
