package app

import (
	"context"
	"iphonebackup/internal/backupstore"
	"testing"
)

func olderHistoryPoint(t *testing.T, a *application, days int, oldGeneration bool) backupstore.Point {
	t.Helper()
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.backupStorage.store(st.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	g, err := a.generationRegistry().historyGeneration("CONTROL", "")
	if err != nil {
		t.Fatal(err)
	}
	if oldGeneration {
		g.ID, err = backupstore.NewID()
		if err != nil {
			t.Fatal(err)
		}
	}
	w, err := s.NewWork("retention-fixture")
	if err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, w.Directory, "finished", "older")
	p := a.historyPoint(st, g, a.nowTime().AddDate(0, 0, -days), backupCheckResult{Kind: "quick", State: "passed", CompletedAt: a.nowTime()})
	p, err = s.Commit(context.Background(), w.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHistoryPolicyShrinkCollectsOnlyAfterSuccessfulBackup(t *testing.T) {
	a := historyTestApp(t)
	a.configs["CONTROL"].History.Count = 30
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	eligible := olderHistoryPoint(t, a, 5, false)
	pinned := olderHistoryPoint(t, a, 6, false)
	leased := olderHistoryPoint(t, a, 7, false)
	oldGen := olderHistoryPoint(t, a, 8, true)
	s, _ := a.backupStorage.store(pinned.StoreID)
	c, _ := s.Snapshot()
	if err := s.SetPinned(context.Background(), pinned.ID, true, c.Revision); err != nil {
		t.Fatal(err)
	}
	lease, err := s.Acquire(leased.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err = a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	policy := backupstore.Policy{Enabled: true, Count: 2}
	before := len(historyPoints(t, a))
	if err = a.saveHistoryPolicy("CONTROL", policy, false); err != nil {
		t.Fatal(err)
	}
	if len(historyPoints(t, a)) != before || a.historyPolicyRunning("CONTROL") {
		t.Fatal("count save changed files or started work")
	}
	if err = a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	points := historyPoints(t, a)
	if _, ok := points[eligible.ID]; ok {
		t.Fatal("successful backup did not collect eligible point")
	}
	for _, p := range []backupstore.Point{pinned, leased, oldGen} {
		if _, ok := points[p.ID]; !ok {
			t.Fatal("protected point removed", p.ID)
		}
	}
	if a.configs["CONTROL"].HistoryPolicyPending {
		t.Fatal("successful policy left pending")
	}
}

func TestHistoryPolicyFailedBackupKeepsOlderPoints(t *testing.T) {
	a := historyTestApp(t)
	a.configs["CONTROL"].History.Count = 30
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	old := olderHistoryPoint(t, a, 5, false)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	policy := backupstore.Policy{Enabled: true, Count: 2}
	if err := a.saveHistoryPolicy("CONTROL", policy, false); err != nil {
		t.Fatal(err)
	}
	loaded, err := a.configStore.Load()
	if err != nil || loaded["CONTROL"].History != policy || loaded["CONTROL"].HistoryPolicyPending {
		t.Fatal("saved count not persisted", err)
	}
	historyCommand(t, a, "finished", "broken", 1, nil)
	if err = a.PerformBackup("CONTROL"); err == nil {
		t.Fatal("injected backup failure not reached")
	}
	if _, ok := historyPoints(t, a)[old.ID]; !ok {
		t.Fatal("failed backup removed an older point")
	}
	historyCommand(t, a, "finished", "fixed", 0, nil)
	if err = a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	if _, ok := historyPoints(t, a)[old.ID]; ok {
		t.Fatal("next successful backup did not apply saved count")
	}
}
