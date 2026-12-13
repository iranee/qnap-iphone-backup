package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestBackupHistoryUIIntegration(t *testing.T) {
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	read := func(t *testing.T, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	contains := func(t *testing.T, source string, fragments ...string) {
		t.Helper()
		for _, fragment := range fragments {
			if !strings.Contains(source, fragment) {
				t.Errorf("missing history UI contract %q", fragment)
			}
		}
	}
	function := func(t *testing.T, source, name string) string {
		t.Helper()
		body := regexp.MustCompile(`(?ms)^(?:export )?(?:async )?function ` + regexp.QuoteMeta(name) + `\([^\n]*\).*?^}`).FindString(source)
		if body == "" {
			t.Fatalf("missing production function %s", name)
		}
		return body
	}

	t.Run("history data adapter", func(t *testing.T) {
		adapter := read(t, "webui/js/native-api.js")
		contains(t, adapter, "backup-history/${validID(d.udid)}?offset=${offset}",
			`summary.current_source?.kind === 'point'`, `canDelete:p.can_delete === true`,
			`native:{source:{kind:'point',point_id:p.id,store_id:p.store_id},point:p}`,
			`parts[2] === 'history-points'`, "pointPath = `backup-point/${id}`", "query = `?udid=${encodeURIComponent(udid)}`", `const path = pointPath + query;`,
			`point.id !== id || point.udid !== udid`, `return point;`,
			`await request(path,opts,'DELETE',{revision:opts.body.revision,confirm:id})`, `result.ok !== true`)
	})

	t.Run("native delete and history policy remain separate production workflows", func(t *testing.T) {
		platform := read(t, "webui/js/native-platform.js")
		contains(t, function(t, platform, "showNativeHistoryDelete"),
			`backup?.native?.source?.kind !== 'point'`, `backup.canDelete !== true`,
			`new AbortController()`, `new MutationObserver(`, `isIdentityError(error)`,
			`await api(path, {signal:lifetime.signal})`, `data.store_id !== backup.native.source.store_id`,
			`const revision = point.revision; point = null;`,
			`await mutate(path, {revision,confirm:backup.id}, 'DELETE')`,
			`closeDialog(); onDeleted();`, `if (error.status === 404) onRefresh();`)
		contains(t, function(t, platform, "confirmNativeHistoryPolicy"),
			`/history-policy`, `{policy}, 'PUT'`, `historyPolicySaveIsComplete(result, policy)`)
		for _, stale := range []string{`/history-policy-preview`, `preview.token`, `native-policy-consent`} {
			if strings.Contains(function(t, platform, "confirmNativeHistoryPolicy"), stale) {
				t.Errorf("policy save still requires a preview step: %q", stale)
			}
		}
		contains(t, function(t, platform, "showNativePolicyStatus"), `/history-policy-status`, `/history-policy-retry`)
	})

	t.Run("original dialog accessibility and dismissal contract", func(t *testing.T) {
		ui := read(t, "webui/js/ui.js")
		contains(t, ui, `returnFocus = document.activeElement`, `returnFocus?.isConnected`, `returnFocus.focus({preventScroll:true})`,
			`$('#main-content').inert = true`, `$('.tk-side').inert = true`,
			`$('#main-content').inert = false`, `$('.tk-side').inert = false`,
			`event.key === 'Escape'`, `dataset.dismissible !== 'false'`, `event.target === $('#tk-overlay')`,
			`event.key !== 'Tab'`, `event.shiftKey && document.activeElement === first`, `last.focus()`,
			`!event.shiftKey && document.activeElement === last`, `first.focus()`)
		deletion := function(t, read(t, "webui/js/native-platform.js"), "showNativeHistoryDelete")
		contains(t, deletion, "dialog(`", `id="tk-dialog-title"`, `id="native-history-delete"`,
			`data-point-status role="status" aria-live="polite"`, `data-point-error role="alert"`,
			`data-action="close"`, `type="submit"`, `onClose:destroy`,
			`cancel.disabled = writing`, `dataset.dismissible = writing ? 'false' : 'true'`)
	})

	t.Run("production Node behavior", func(t *testing.T) {
		node, err := exec.LookPath("node")
		if errors.Is(err, exec.ErrNotFound) {
			t.Skip("Node.js is not installed; skipping synthetic UI behavior tests")
		}
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, node, "--test", filepath.Join(dir, "testdata", "backup-browser.test.js"))
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("production UI behavior failed: %v (context: %v)\n%s", err, ctx.Err(), output)
		}
		t.Logf("%s", output)
	})
}
