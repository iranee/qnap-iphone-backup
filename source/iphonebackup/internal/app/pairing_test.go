package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pairingUnlockStep struct {
	command, failure string
}

// All device calls are synthetic; reject unexpected commands and check the lease
// at every validate/pair boundary, including the final validation.
func pairingUnlockRunner(t *testing.T, a *application, d *device, steps []pairingUnlockStep) *int {
	t.Helper()
	calls := new(int)
	a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin != cmdIdevicePair || !pairingMediaHeld(a, d.UDID) {
			t.Error("pairing command escaped runner/lease")
		}
		i := *calls
		(*calls)++
		if i >= len(steps) {
			t.Error("unexpected extra pairing command")
			return nil, errors.New("unexpected command")
		}
		step := steps[i]
		if args[len(args)-1] != step.command {
			t.Errorf("command %d = %v, want %s", i, args, step.command)
		}
		if step.failure != "" {
			return []byte(step.failure), errors.New("synthetic exit status 1")
		}
		return []byte("SUCCESS"), nil
	}
	return calls
}

func TestPairingUnlockAllStagesResumeWithSamePublisher(t *testing.T) {
	for _, stage := range []string{"initial_validate", "pair", "final_validate"} {
		t.Run(stage, func(t *testing.T) {
			a, d, _ := pairingMediaFixture(t)
			prefix := []pairingUnlockStep{{"validate", "passcode is set"}}
			suffix := []pairingUnlockStep{
				{"validate", "not paired"}, {"pair", "please accept the trust dialog"},
				{"validate", "not paired"}, {"pair", ""}, {"validate", ""},
			}
			if stage == "pair" {
				prefix = []pairingUnlockStep{{"validate", "not paired"}, {"pair", "passcode is set"}}
			} else if stage == "final_validate" {
				prefix = []pairingUnlockStep{{"validate", "not paired"}, {"pair", ""}, {"validate", "passcode is set"}}
				// Once pair has succeeded, a later successful validate must not pair again.
				suffix = []pairingUnlockStep{{"validate", "please accept the trust dialog"}, {"validate", ""}}
			}
			steps := append(prefix, suffix...)
			calls := pairingUnlockRunner(t, a, d, steps)
			end, err := a.beginConnectionTask(d)
			if err != nil {
				t.Fatal(err)
			}
			defer end()
			epoch, publish := a.connectionEpoch(d), a.pairingStatePublisher(d)
			check := operationStateForTest(a, d.UDID).pairingCheck
			if got := a.attemptPairingInTask(d, publish, true); got != pairingStateWaitingForTrust {
				t.Fatalf("locked %s did not enter bounded wait: %s", stage, got)
			}
			state := operationStateForTest(a, d.UDID)
			if *calls != len(prefix) || pairingMediaHeld(a, d.UDID) || state.PairingErrorCode != "device_locked" || !strings.Contains(state.PairingError, "自动继续") {
				t.Fatalf("locked phase/lease/message: calls=%d state=%+v", *calls, state)
			}
			a.retryPairAfterTrustInTask(d, epoch, publish, 0, 6)
			state = operationStateForTest(a, d.UDID)
			if *calls != len(steps) || state.PairingState != pairingStatePaired || state.PairingErrorCode != "" || state.pairingCheck != check || pairingMediaHeld(a, d.UDID) {
				t.Fatalf("unlock/trust/validate did not complete in one flow: calls=%d state=%+v", *calls, state)
			}
		})
	}
}

func TestPairingUnlockRetryStopsOnDenialOrFailedValidation(t *testing.T) {
	for _, terminal := range []struct {
		name, code string
		steps      []pairingUnlockStep
	}{
		{"denied", "trust_denied", []pairingUnlockStep{{"validate", "not paired"}, {"pair", "denied the trust dialog"}}},
		{"final_validation_failed", "pair_validation_failed", []pairingUnlockStep{{"validate", "not paired"}, {"pair", ""}, {"validate", "unknown validation failure"}}},
		{"already_paired_still_validates", "pair_validation_failed", []pairingUnlockStep{{"validate", "not paired"}, {"pair", "already paired"}, {"validate", "unknown validation failure"}}},
	} {
		t.Run(terminal.name, func(t *testing.T) {
			a, d, _ := pairingMediaFixture(t)
			steps := append([]pairingUnlockStep{{"validate", "passcode is set"}}, terminal.steps...)
			calls := pairingUnlockRunner(t, a, d, steps)
			publish := a.pairingStatePublisher(d)
			if a.attemptPairingInTask(d, publish, true) != pairingStateWaitingForTrust {
				t.Fatal("locked validation did not wait")
			}
			a.retryPairAfterTrustInTask(d, a.connectionEpoch(d), publish, 0, 6)
			state := operationStateForTest(a, d.UDID)
			if *calls != len(steps) || state.PairingState != pairingStateFailed || state.PairingErrorCode != terminal.code || pairingMediaHeld(a, d.UDID) {
				t.Fatalf("terminal failure retried or published success: calls=%d state=%+v", *calls, state)
			}
		})
	}
}

func TestPairingUnlockWaitRemainsBounded(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	steps := make([]pairingUnlockStep, 7) // One initial attempt plus the existing six retries.
	for i := range steps {
		steps[i] = pairingUnlockStep{"validate", "passcode is set"}
	}
	calls := pairingUnlockRunner(t, a, d, steps)
	publish := a.pairingStatePublisher(d)
	if a.attemptPairingInTask(d, publish, true) != pairingStateWaitingForTrust {
		t.Fatal("locked validation did not wait")
	}
	a.retryPairAfterTrustInTask(d, a.connectionEpoch(d), publish, 0, 6)
	state := operationStateForTest(a, d.UDID)
	if *calls != 7 || state.PairingState != pairingStateFailed || state.PairingErrorCode != "pair_timeout" || pairingMediaHeld(a, d.UDID) {
		t.Fatalf("unlock wait exceeded bound or leaked lease: calls=%d state=%+v", *calls, state)
	}
}

func TestPairingUnlockReadOnlyAndNetworkNeverPair(t *testing.T) {
	for _, connection := range []string{connectTypeUSB, connectTypeNetwork} {
		for _, allowPair := range []bool{false, true} {
			if connection == connectTypeUSB && allowPair {
				continue
			}
			t.Run(connection+map[bool]string{false: "/read_only", true: "/explicit"}[allowPair], func(t *testing.T) {
				a, d, _ := pairingMediaFixture(t)
				d.Connection, a.devices[d.UDID].Connection = connection, connection
				calls := 0
				a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
					calls++
					if bin != cmdIdevicePair || args[len(args)-1] != "validate" || (!allowPair && pairingMediaHeld(a, d.UDID)) {
						t.Error("read-only/network validation requested pairing")
					}
					return []byte("passcode is set"), errors.New("locked")
				}
				if allowPair {
					a.pairDevice(d)
				} else if a.checkAutomaticBackupPairing(d) {
					t.Fatal("locked background validation passed")
				}
				state := operationStateForTest(a, d.UDID)
				if calls != 1 || state.PairingState != pairingStateFailed || state.PairingErrorCode != "device_locked" || a.connectionTasks != 0 || pairingMediaHeld(a, d.UDID) {
					t.Fatalf("read-only/network lock incorrectly scheduled retry: calls=%d state=%+v", calls, state)
				}
			})
		}
	}
}

func TestPairingUnlockStaleWaitStops(t *testing.T) {
	for _, change := range []string{"cancel", "offline", "epoch", "new_publisher", "revoked"} {
		t.Run(change, func(t *testing.T) {
			a, d, cancel := pairingMediaFixture(t)
			calls := pairingUnlockRunner(t, a, d, []pairingUnlockStep{{"validate", "passcode is set"}})
			epoch, publish := a.connectionEpoch(d), a.pairingStatePublisher(d)
			if a.attemptPairingInTask(d, publish, true) != pairingStateWaitingForTrust {
				t.Fatal("locked validation did not wait")
			}
			if change == "cancel" {
				cancel()
			} else if change == "new_publisher" {
				a.pairingStatePublisher(d)(d.UDID, pairingStateFailed, "new_result", "new result")
			} else {
				a.mu.Lock()
				switch change {
				case "offline":
					a.devices[d.UDID].IsOnline = false
				case "epoch":
					a.invalidateConnectionProcessUnsafe(connectionUSB)
				case "revoked":
					a.configs[d.UDID].RegistrationState = registrationRevoked
				}
				a.mu.Unlock()
			}
			before := operationStateForTest(a, d.UDID)
			a.retryPairAfterTrustInTask(d, epoch, publish, 0, 6)
			after := operationStateForTest(a, d.UDID)
			if *calls != 1 || pairingMediaHeld(a, d.UDID) || before.PairingState != after.PairingState || before.PairingErrorCode != after.PairingErrorCode {
				t.Fatalf("stale wait continued or overwrote new state: calls=%d state=%+v", *calls, after)
			}
		})
	}
}

func TestPairingUnlockFinalValidateHoldsLeaseUntilChildExit(t *testing.T) {
	a, d, cancel := pairingMediaFixture(t)
	started, done := make(chan string, 1), make(chan string, 1)
	finish := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(finish) }) })
	var calls atomic.Int32
	a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		switch calls.Add(1) {
		case 1:
			return []byte("not paired"), errors.New("not paired")
		case 2:
			return nil, nil
		case 3:
			started <- args[len(args)-1]
			<-finish // A canceled child has not necessarily exited yet.
			return []byte("passcode is set"), errors.New("locked")
		default:
			t.Error("canceled final validation restarted pairing")
			return nil, errors.New("unexpected command")
		}
	}
	go func() { a.pairDevice(d); done <- "done" }()
	if pairingMediaReceive(t, started) != "validate" {
		t.Fatal("pair success skipped final validate")
	}
	cancel()
	if !pairingMediaHeld(a, d.UDID) {
		t.Fatal("lease released before final validate child exit")
	}
	select {
	case <-done:
		t.Fatal("flow returned before child exit")
	case <-time.After(10 * time.Millisecond):
	}
	once.Do(func() { close(finish) })
	pairingMediaReceive(t, done)
	if calls.Load() != 3 || pairingMediaHeld(a, d.UDID) || a.connectionTasks != 0 || operationStateForTest(a, d.UDID).PairingState == pairingStatePaired {
		t.Fatal("canceled final validate leaked a lease or published paired")
	}
}
