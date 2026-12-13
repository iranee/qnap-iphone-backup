package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func pairingMediaFixture(t *testing.T) (*application, *device, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	a := newApplicationWithRuntime(ctx, cfg)
	d := &device{UDID: strings.Repeat("e", 40), Name: "Synthetic phone", IsOnline: true, Connection: connectTypeUSB}
	a.devices[d.UDID] = cloneDevice(d)
	a.configs[d.UDID] = a.defaultBackupConfig(d.UDID, d.Name)
	a.configs[d.UDID].RegistrationState = registrationRegistered
	a.configs[d.UDID].AutoBackupEnabled = true
	// Every test injects its runner; never fall through to device tools.
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Error("unexpected device command")
		return nil, errors.New("synthetic runner only")
	}
	t.Cleanup(func() {
		cancel()
		pairingMediaWait(t, func() bool {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.connectionTasks == 0 && len(a.pairingInProgress) == 0 && len(a.liveMediaReaders) == 0
		})
	})
	return a, d, cancel
}

func pairingMediaWait(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("synthetic pairing operation did not reach expected state")
		}
		time.Sleep(time.Millisecond)
	}
}

func pairingMediaReceive(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("synthetic command did not start")
		return ""
	}
}

func pairingMediaPost(a *application, udid string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.handlePairDevice(w, httptest.NewRequest(http.MethodPost, "/api/pair/"+udid, nil))
	return w
}

func pairingMediaHeld(a *application, udid string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.pairingInProgress[udid]
}

func TestPairingMediaMediaFirstRejectsManualSynchronously(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	_, release, err := a.acquireLiveMedia(d.UDID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	a.setPairingState(d.UDID, pairingStateFailed, "old_error", "keep error")
	before := operationStateForTest(a, d.UDID)
	w := pairingMediaPost(a, d.UDID)
	if w.Code != http.StatusConflict {
		t.Fatalf("media must reject before 202: %d %s", w.Code, w.Body)
	}
	if after := operationStateForTest(a, d.UDID); after.PairingState != before.PairingState || after.pairingCheck != before.pairingCheck || after.PairingErrorCode != before.PairingErrorCode {
		t.Fatalf("rejected route changed pairing state: %+v", after)
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.connectionTasks != 1 || len(a.pairingInProgress) != 0 {
		t.Fatal("rejected route leaked connection task or lease")
	}
}

func TestPairingMediaPairFirstBlocksMediaAndWritersUntilFinalValidate(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	started, proceed := make(chan string, 3), make(chan struct{})
	var closeOnce sync.Once
	t.Cleanup(func() { closeOnce.Do(func() { close(proceed) }) })
	var calls atomic.Int32
	a.cmdRunner = func(ctx context.Context, _ string, args, _ []string) ([]byte, error) {
		n := calls.Add(1)
		started <- args[len(args)-1]
		select {
		case <-proceed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if n == 1 {
			return nil, errors.New("not paired")
		}
		return nil, nil
	}
	if w := pairingMediaPost(a, d.UDID); w.Code != http.StatusAccepted {
		t.Fatalf("pair route: %d %s", w.Code, w.Body)
	}
	for i, want := range []string{"validate", "pair", "validate"} {
		if got := pairingMediaReceive(t, started); got != want {
			t.Fatalf("command %d: got %s want %s", i, got, want)
		}
		if !pairingMediaHeld(a, d.UDID) {
			t.Fatal("pairing lease absent while subprocess is running")
		}
		if _, release, err := a.acquireLiveMedia(d.UDID); err == nil {
			release()
			t.Fatal("media overlapped pairing")
		}
		if w := pairingMediaPost(a, d.UDID); w.Code != http.StatusConflict {
			t.Fatal("duplicate pairing admitted", w.Code)
		}
		if i == 0 {
			if job, err := a.beginBackupJob(d.UDID, "", "", false); err == nil {
				a.finishBackupJob(job, nil)
				t.Fatal("backup overlapped pairing")
			}
			if a.backupSem.inUse() != 0 {
				t.Fatal("rejected backup leaked capacity")
			}
			if err := a.Restore(context.Background(), d.UDID, "", restoreOptions{}); err == nil {
				t.Fatal("restore overlapped pairing")
			}
			if err := a.SetBackupEncryption(context.Background(), d.UDID, false, "synthetic"); err == nil {
				t.Fatal("encryption overlapped pairing")
			}
			a.mu.RLock()
			removalBlocked := a.deviceRemovalDataBusyUnsafe(d.UDID)
			a.mu.RUnlock()
			if removalBlocked {
				t.Fatal("配对校验不写手机数据，不得挡住未配对设备移除")
			}
			if a.tryBeginAutoBackupCheck(d.UDID) {
				t.Fatal("automatic backup check overlapped pairing")
			}
			other := &device{UDID: strings.Repeat("f", 40), IsOnline: true, Connection: connectTypeUSB}
			a.mu.Lock()
			a.devices[other.UDID] = other
			a.configs[other.UDID] = a.defaultBackupConfig(other.UDID, "")
			a.configs[other.UDID].RegistrationState = registrationRegistered
			a.mu.Unlock()
			_, release, err := a.acquireLiveMedia(other.UDID)
			if err != nil {
				t.Fatal("lease incorrectly blocks other devices", err)
			}
			release()
		}
		proceed <- struct{}{}
	}
	pairingMediaWait(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.connectionTasks == 0
	})
	if calls.Load() != 3 || operationStateForTest(a, d.UDID).PairingState != pairingStatePaired || pairingMediaHeld(a, d.UDID) {
		t.Fatal("pairing did not validate and release")
	}
	_, release, err := a.acquireLiveMedia(d.UDID)
	if err != nil {
		t.Fatal("media blocked after pairing completion", err)
	}
	release()
}

func TestPairingMediaExistingWritersRejectPairing(t *testing.T) {
	for _, busy := range []string{"backup", "check", "registration", "command", "pairing"} {
		t.Run(busy, func(t *testing.T) {
			a, d, _ := pairingMediaFixture(t)
			switch busy {
			case "backup":
				a.backupInProgress[d.UDID] = true
			case "check":
				a.checkInProgress[d.UDID] = true
			case "registration":
				a.networkRegistrations = map[string]bool{d.UDID: true}
			case "command":
				a.activeDeviceCommands[d.UDID] = &activeDeviceCommand{}
			case "pairing":
				release, err := a.beginPairing(d)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			if w := pairingMediaPost(a, d.UDID); w.Code != http.StatusConflict {
				t.Fatalf("busy writer not rejected: %d %s", w.Code, w.Body)
			}
			a.pairDevice(d)
			a.pairDeviceAndUpdateInfo(*d, 0)
			a.retryPairAfterTrustWithSchedule(d.UDID, time.Millisecond, 1)
		})
	}
}

func TestPairingMediaAllAutomaticEntrypoints(t *testing.T) {
	for _, entry := range []string{"pairDevice", "onboarding", "trustRetry", "attempt"} {
		t.Run(entry, func(t *testing.T) {
			a, d, _ := pairingMediaFixture(t)
			var calls []string
			a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
				if bin != cmdIdevicePair {
					return nil, nil
				}
				calls = append(calls, args[len(args)-1])
				if !pairingMediaHeld(a, d.UDID) {
					t.Error("entrypoint ran pairing tool without lease")
				}
				if _, release, err := a.acquireLiveMedia(d.UDID); err == nil {
					release()
					t.Error("entrypoint permits overlapping media")
				}
				if len(calls) == 1 {
					return nil, errors.New("not paired")
				}
				return nil, nil
			}
			switch entry {
			case "pairDevice":
				a.pairDevice(d)
			case "onboarding":
				a.pairDeviceAndUpdateInfo(*d, 0)
			case "trustRetry":
				a.retryPairAfterTrustWithSchedule(d.UDID, time.Millisecond, 1)
			case "attempt":
				end, err := a.beginConnectionTask(d)
				if err != nil {
					t.Fatal(err)
				}
				a.attemptPairingInTask(d, a.pairingStatePublisher(d), true)
				end()
			}
			want := "validate,pair,validate"
			if entry == "onboarding" {
				want = "validate" // Background refresh must never request phone trust.
			}
			if strings.Join(calls, ",") != want || pairingMediaHeld(a, d.UDID) {
				t.Fatalf("entrypoint sequence/cleanup: %v", calls)
			}
		})
	}
}

func TestPairingMediaOnboardingSkipsOccupiedMedia(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	_, release, err := a.acquireLiveMedia(d.UDID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	a.pairDeviceAndUpdateInfo(*d, 0)
	if pairingMediaHeld(a, d.UDID) {
		t.Fatal("onboarding stole media lease")
	}
}

func TestPairingMediaTrustRetryReleasesBetweenAttempts(t *testing.T) {
	for _, occupied := range []bool{false, true} {
		t.Run(map[bool]string{false: "reacquire", true: "media_wins"}[occupied], func(t *testing.T) {
			a, d, _ := pairingMediaFixture(t)
			var calls atomic.Int32
			a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
				n := calls.Add(1)
				if !pairingMediaHeld(a, d.UDID) {
					t.Error("retry command without lease")
				}
				if n == 1 || n == 3 {
					return nil, errors.New("not paired")
				}
				if n == 2 {
					return []byte("Please accept the trust dialog"), errors.New("trust required")
				}
				return nil, nil
			}
			done := make(chan string, 1)
			go func() {
				a.retryPairAfterTrustWithSchedule(d.UDID, 150*time.Millisecond, 2)
				done <- "done"
			}()
			pairingMediaWait(t, func() bool { return calls.Load() == 2 && !pairingMediaHeld(a, d.UDID) })
			_, release, err := a.acquireLiveMedia(d.UDID)
			if err != nil {
				t.Fatal("retry wait retained exclusive lease", err)
			}
			defer release()
			if !occupied {
				release()
			}
			pairingMediaReceive(t, done)
			want := int32(5)
			if occupied {
				want = 2
			}
			if calls.Load() != want || pairingMediaHeld(a, d.UDID) {
				t.Fatalf("retry did not respect intervening media: calls=%d want=%d", calls.Load(), want)
			}
			if occupied {
				state := operationStateForTest(a, d.UDID)
				if state.PairingState != pairingStateFailed || state.PairingErrorCode != "device_busy" {
					t.Fatalf("busy retry left pairing controls stuck: %+v", state)
				}
				release()
				if w := pairingMediaPost(a, d.UDID); w.Code != http.StatusAccepted {
					t.Fatalf("manual retry blocked after media release: %d", w.Code)
				}
				pairingMediaWait(t, func() bool {
					return operationStateForTest(a, d.UDID).PairingState == pairingStatePaired && !pairingMediaHeld(a, d.UDID)
				})
			}
		})
	}
}

func TestPairingMediaCancellationAndDisconnectWaitForChildExit(t *testing.T) {
	for _, change := range []string{"cancel", "offline", "epoch", "remove"} {
		t.Run(change, func(t *testing.T) {
			a, d, cancel := pairingMediaFixture(t)
			started, done := make(chan string, 1), make(chan string, 1)
			finish := make(chan struct{})
			var once sync.Once
			t.Cleanup(func() { once.Do(func() { close(finish) }) })
			var calls atomic.Int32
			a.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
				calls.Add(1)
				started <- "validate"
				// Model a child that has received cancellation but has not exited yet.
				<-finish
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errors.New("not paired")
			}
			go func() { a.pairDevice(d); done <- "done" }()
			pairingMediaReceive(t, started)
			if change == "cancel" {
				cancel()
			} else {
				a.mu.Lock()
				switch change {
				case "offline":
					a.devices[d.UDID].IsOnline = false
				case "epoch":
					a.connectionRevision++
					a.connectionServices[connectionUSB].generation++
				case "remove":
					delete(a.devices, d.UDID)
				}
				a.mu.Unlock()
			}
			if !pairingMediaHeld(a, d.UDID) {
				t.Fatal("lease released before child exit")
			}
			once.Do(func() { close(finish) })
			pairingMediaReceive(t, done)
			if pairingMediaHeld(a, d.UDID) || calls.Load() != 1 || operationStateForTest(a, d.UDID).PairingState == pairingStatePaired {
				t.Fatal("cancel/disconnect leaked lease or allowed stale pair/result")
			}
		})
	}
}

func TestPairingMediaDefaultRetryWaitCanCancelWithoutLease(t *testing.T) {
	a, d, cancel := pairingMediaFixture(t)
	a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		if argsHas(args, "validate") {
			return nil, errors.New("not paired")
		}
		return []byte("Please accept the trust dialog"), errors.New("trust required")
	}
	a.pairDevice(d)
	pairingMediaWait(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.connectionTasks == 1 && !a.pairingInProgress[d.UDID]
	})
	_, release, err := a.acquireLiveMedia(d.UDID)
	if err != nil {
		t.Fatal("spawned trust wait retained initial lease", err)
	}
	defer release()
	cancel()
	pairingMediaWait(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.connectionTasks == 1 && !a.pairingInProgress[d.UDID]
	})
}

func TestPairingMediaReadOnlyAutomaticBackupKeepsOwnedSlot(t *testing.T) {
	for _, paired := range []bool{false, true} {
		t.Run(map[bool]string{false: "not_paired", true: "paired"}[paired], func(t *testing.T) {
			a, d, _ := pairingMediaFixture(t)
			a.backupInProgress[d.UDID], a.checkInProgress[d.UDID] = true, true
			calls := 0
			a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
				calls++
				if !argsHas(args, "validate") || pairingMediaHeld(a, d.UDID) {
					t.Error("read-only automatic validation acquired write lease or ran pair")
				}
				if !paired {
					return nil, errors.New("not paired")
				}
				return nil, nil
			}
			if got := a.checkAutomaticBackupPairing(d); got != paired || calls != 1 {
				t.Fatalf("read-only validation blocked by own backup slot: got=%v calls=%d", got, calls)
			}
			if !a.backupInProgress[d.UDID] || !a.checkInProgress[d.UDID] {
				t.Fatal("read-only validation released outer slot")
			}
		})
	}
}

func TestPairingMediaOldReleaseCannotClearNewLease(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	oldRelease, err := a.beginPairing(d)
	if err != nil {
		t.Fatal(err)
	}
	oldRelease()
	newRelease, err := a.beginPairing(d)
	if err != nil {
		t.Fatal(err)
	}
	defer newRelease()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); oldRelease() }()
	}
	wg.Wait()
	if !pairingMediaHeld(a, d.UDID) {
		t.Fatal("old defer cleared a newly acquired lease")
	}
}

func TestPairingMediaConcurrentAdmissionHasSingleWinner(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	for i := 0; i < 100; i++ {
		start := make(chan struct{})
		type result struct {
			release func()
			err     error
		}
		results := make(chan result, 2)
		go func() { <-start; release, err := a.beginPairing(d); results <- result{release, err} }()
		go func() { <-start; _, release, err := a.acquireLiveMedia(d.UDID); results <- result{release, err} }()
		close(start)
		first, second := <-results, <-results
		for _, r := range []result{first, second} {
			if r.release != nil {
				r.release()
			}
		}
		if (first.err == nil) == (second.err == nil) {
			t.Fatalf("admission is not atomic: %v / %v", first.err, second.err)
		}
	}
}

func TestPairingMediaStaleRetryCannotStartAnotherPair(t *testing.T) {
	a, d, _ := pairingMediaFixture(t)
	old := a.pairingStatePublisher(d)
	a.setPairingState(d.UDID, pairingStatePaired, "", "")
	end, err := a.beginConnectionTask(d)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	a.retryPairAfterTrustInTask(d, a.connectionEpoch(d), old, time.Millisecond, 1)
	if pairingMediaHeld(a, d.UDID) || operationStateForTest(a, d.UDID).PairingState != pairingStatePaired {
		t.Fatal("stale retry replaced newer pairing result or leaked lease")
	}
}
