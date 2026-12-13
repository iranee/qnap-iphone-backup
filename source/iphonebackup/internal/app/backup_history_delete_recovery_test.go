package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestHistoryLatestPointCannotBeDeleted(t *testing.T) {
	a, h, _ := historyHTTPFixture(t)
	old := olderHistoryPoint(t, a, 1, false)
	st, _ := a.backupStorage.deviceState("CONTROL")
	if st.Phase != "active" || st.LatestPoint == "" || st.LatestPoint == old.ID {
		t.Fatal("fixture has no active latest point", st.Phase, st.LatestPoint)
	}
	view := func(id string) historyPointView {
		t.Helper()
		w := historyRequest(t, a, h, http.MethodGet, "/api/backup-point/"+id, nil)
		var v historyPointView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return v
	}
	if v := view(st.LatestPoint); v.CanDelete || v.DeleteBlockReason != "latest" {
		t.Fatal("latest point offered for deletion", v.CanDelete, v.DeleteBlockReason)
	}
	s, _ := a.backupStorage.store(st.LatestStore)
	c, _ := s.Snapshot()
	if w := historyRequest(t, a, h, http.MethodDelete, "/api/backup-point/"+st.LatestPoint, map[string]any{"revision": c.Revision, "confirm": st.LatestPoint}); w.Code != http.StatusConflict {
		t.Fatal("latest point deleted", w.Code, w.Body)
	}
	after, _ := a.backupStorage.deviceState("CONTROL")
	if after.LatestPoint != st.LatestPoint || after.CurrentDeleted || after.PointDeletion != nil || !a.hasLocalBackup("CONTROL") {
		t.Fatal("refused delete changed the current source")
	}
	lease, err := s.Acquire(st.LatestPoint)
	if err != nil {
		t.Fatal("latest point unreadable after refused delete", err)
	}
	lease.Close()
	if v := view(old.ID); !v.CanDelete || v.DeleteBlockReason != "" {
		t.Fatal("older point not deletable", v.CanDelete, v.DeleteBlockReason)
	}
	c, _ = s.Snapshot()
	if w := historyRequest(t, a, h, http.MethodDelete, "/api/backup-point/"+old.ID, map[string]any{"revision": c.Revision, "confirm": old.ID}); w.Code != 200 {
		t.Fatal("older point not deleted", w.Code, w.Body)
	}
}
