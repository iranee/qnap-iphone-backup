package backupstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func cloneTestID(t *testing.T) string {
	t.Helper()
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func cloneTestWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
}

func cloneTestManifest(t *testing.T, path string) []ContentFile {
	t.Helper()
	files, err := ContentManifest(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func cloneTestFixture(t *testing.T) (*Store, []Work) {
	t.Helper()
	s := storeFixture(t)
	generation := cloneTestID(t)
	for i := range 4 {
		w, p := preparePoint(t, s)
		p.Generation.Kind = "encrypted"
		p.Generation.KeybagDigest = strings.Repeat("ab", 32)
		p.Generation.CredentialRef = cloneTestID(t)
		p.Generation.CredentialVerified = i%2 == 0
		if i < 2 {
			p.Generation.ID = generation
		}
		p.Pinned, p.Manual = i%2 == 0, i%2 == 1
		p.Review = Check{State: "issues", Scope: "manifest", CheckedAt: p.CompletedAt, MissingObjects: 3, Reason: "synthetic review", RecordsChecked: 7}
		p.ReviewAttempt = Check{State: "unavailable", Scope: "manifest", CheckedAt: p.CompletedAt, Reason: "synthetic retry", PlistLimitMiB: 8}
		if i == 3 {
			p.State, p.Check.State, p.CompletionUnknown = "pending", "unavailable", true
		}
		for _, name := range []string{"_unback_", ".iosbackup-unback-derived", "empty-dir"} {
			if err := os.Mkdir(filepath.Join(w.Directory, name), 0755); err != nil {
				t.Fatal(err)
			}
		}
		cloneTestWrite(t, filepath.Join(w.Directory, "_unback_", "nested"), []byte("must not be omitted"))
		cloneTestWrite(t, filepath.Join(w.Directory, ".iosbackup-unback-derived", "nested"), []byte("also preserved"))
		cloneTestWrite(t, filepath.Join(w.Directory, "payload"), bytes.Repeat([]byte{0, 255, byte(i)}, 50000))
		cloneTestWrite(t, filepath.Join(w.Directory, "zero"), nil)
		if _, err := s.Commit(context.Background(), w.ID, p); err != nil {
			t.Fatal(err)
		}
	}
	empty, err := s.NewWork("empty")
	if err != nil {
		t.Fatal(err)
	}
	partial, _ := preparePoint(t, s) // Deliberately no complete manifest or app reference.
	cloneTestWrite(t, filepath.Join(partial.Directory, "partial"), []byte("unfinished"))
	unreferenced, err := s.NewWork("unreferenced")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(unreferenced.Directory, 0755); err != nil {
		t.Fatal(err)
	}
	// This is a synthetic lock payload, not a key. It must never be copied.
	cloneTestWrite(t, filepath.Join(s.path, "lock"), []byte("source lock only"))
	// External identity material is a synthetic sibling, outside the store.
	for _, name := range []string{"ownership.key", "secrets", "pairing.plist"} {
		cloneTestWrite(t, filepath.Join(filepath.Dir(s.path), name), []byte("synthetic external identity"))
	}
	return s, []Work{empty, partial, unreferenced}
}

func TestTransferCloneRoundTrip(t *testing.T) {
	for _, clear := range []bool{false, true} {
		t.Run(fmt.Sprintf("clear=%v", clear), func(t *testing.T) {
			s, works := cloneTestFixture(t)
			original := cloneTestManifest(t, s.path)
			sourceIdentity, sourceCatalog := s.identity, s.snapshotUnsafe()
			stamp, err := stampContentTree(context.Background(), s.root)
			if err != nil {
				t.Fatal(err)
			}
			h := transferHold(t, s)
			// Public snapshots must not become an unvalidated import authority.
			h.Identity.ID, h.Identity.UDID = cloneTestID(t), "FORGED"
			h.Directory = t.TempDir()
			h.Catalog.Revision = 999999
			clearMap := h.Catalog.Points
			for id := range clearMap {
				delete(clearMap, id)
			}
			h.Catalog.Baselines = map[string]string{"fake": "fake"}
			id, destination := cloneTestID(t), filepath.Join(t.TempDir(), "clone")
			got, err := h.Clone(context.Background(), destination, id, clear)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = got.Close() })
			identity := s.identity
			identity.ID = id
			if got.identity != identity {
				t.Fatalf("identity changed beyond ID: %+v", got.identity)
			}
			want := s.snapshotUnsafe()
			want.StoreID = id
			for pid, p := range want.Points {
				p.StoreID = id
				if clear {
					p.Generation.CredentialRef, p.Generation.CredentialVerified = "", false
				}
				want.Points[pid] = p
			}
			catalog, err := got.ReadSnapshot()
			if err != nil || !reflect.DeepEqual(catalog, want) {
				t.Fatalf("catalog facts changed: %v\ngot=%+v\nwant=%+v", err, catalog, want)
			}
			for pid, p := range want.Points {
				var descriptor Point
				if err = got.readJSON(filepath.Join("descriptors", pid+".json"), &descriptor); err != nil || descriptor != p {
					t.Fatal("descriptor mismatch", err)
				}
				unit := filepath.Join("objects", pid)
				if err = VerifyContentManifest(context.Background(), filepath.Join(got.path, unit), cloneTestManifest(t, filepath.Join(s.path, unit))); err != nil {
					t.Fatal(err)
				}
			}
			for _, work := range works {
				tx, e := got.readTransaction(work.ID)
				old, oe := s.readTransaction(work.ID)
				old.StoreID = id
				if e != nil || oe != nil || tx != old {
					t.Fatal("work transaction changed", tx, e, oe)
				}
				if e = VerifyContentManifest(context.Background(), filepath.Join(got.path, "work", work.ID), cloneTestManifest(t, work.Parent)); e != nil {
					t.Fatal(e)
				}
				transferProbe(t, work.Parent, true)
			}
			lock, err := os.ReadFile(filepath.Join(got.path, "lock"))
			if err != nil || len(lock) != 0 {
				t.Fatal("source lock was copied", err)
			}
			// Compare new modes with a control created using the same umask.
			control := filepath.Join(t.TempDir(), "control")
			cloneTestWrite(t, control, nil)
			controlInfo, err := os.Stat(control)
			if err != nil {
				t.Fatal(err)
			}
			if err = walkTree(context.Background(), got.root, func(name string, info os.FileInfo) error {
				if info.Mode().Perm() != controlInfo.Mode().Perm() {
					return fmt.Errorf("unexpected mode %s: %v", name, info.Mode())
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			cloned := cloneTestManifest(t, got.path)
			if err = got.Close(); err != nil {
				t.Fatal(err)
			}
			got, err = Open(destination, identity.UDID, id)
			if err != nil {
				t.Fatal(err)
			}
			report, err := got.Recover(context.Background())
			if err != nil || len(report.Uncommitted) != len(works) || len(report.Recovered)+len(report.Unclaimed) != 0 {
				t.Fatal("recovery lost work", report, err)
			}
			if err = VerifyContentManifest(context.Background(), got.path, cloned); err != nil {
				t.Fatal(err)
			}
			if err = VerifyContentManifest(context.Background(), s.path, original); err != nil {
				t.Fatal("source bytes changed", err)
			}
			after, err := stampContentTree(context.Background(), s.root)
			if err != nil || stamp != after {
				t.Fatal("source metadata/modes changed", err)
			}
			if s.identity != sourceIdentity || !reflect.DeepEqual(s.catalog, sourceCatalog) {
				t.Fatal("source identity/catalog cache changed")
			}
		})
	}
}

func TestTransferCloneDestinationGuards(t *testing.T) {
	for _, kind := range []string{"existing", "source", "child", "parent", "alias-child", "alias-deep", "leaf-symlink", "dangling-symlink", "missing-parent", "same-id", "bad-id", "closed-hold", "replaced-hold", "nil-hold"} {
		t.Run(kind, func(t *testing.T) {
			s := storeFixture(t)
			p := transferCommitted(t, s)
			h := transferHold(t, s)
			id := cloneTestID(t)
			destination := filepath.Join(t.TempDir(), "clone")
			switch kind {
			case "existing":
				if err := os.Mkdir(destination, 0755); err != nil {
					t.Fatal(err)
				}
				cloneTestWrite(t, filepath.Join(destination, "sentinel"), []byte("do not overwrite"))
			case "source":
				destination = s.path
			case "child":
				destination = filepath.Join(s.path, "clone")
			case "parent":
				destination = filepath.Dir(s.path)
			case "alias-child", "alias-deep":
				alias := filepath.Join(t.TempDir(), "alias")
				source := s.path
				if kind == "alias-deep" {
					source = filepath.Join(s.path, "objects", p.ID, s.identity.UDID)
				}
				if err := os.Symlink(source, alias); err != nil {
					t.Fatal(err)
				}
				destination = filepath.Join(alias, "clone")
			case "leaf-symlink", "dangling-symlink":
				referent := s.path
				if kind == "dangling-symlink" {
					referent = filepath.Join(t.TempDir(), "absent")
				}
				if err := os.Symlink(referent, destination); err != nil {
					t.Fatal(err)
				}
			case "missing-parent":
				destination = filepath.Join(destination, "absent", "clone")
			case "same-id":
				id = s.identity.ID
			case "bad-id":
				id = "../bad"
			case "closed-hold", "replaced-hold":
				if err := h.Close(); err != nil {
					t.Fatal(err)
				}
				if kind == "replaced-hold" {
					transferHold(t, s)
				}
			case "nil-hold":
				h = nil
			}
			before := cloneTestManifest(t, s.path)
			if got, err := h.Clone(context.Background(), destination, id, false); got != nil || err == nil {
				if got != nil {
					_ = got.Close()
				}
				t.Fatal("unsafe destination accepted", kind, err)
			}
			if err := VerifyContentManifest(context.Background(), s.path, before); err != nil {
				t.Fatal(err)
			}
			if kind == "existing" {
				data, err := os.ReadFile(filepath.Join(destination, "sentinel"))
				if err != nil || string(data) != "do not overwrite" {
					t.Fatal("overwritten", err)
				}
			}
		})
	}
}

func TestTransferCloneRejectsIllegalInventory(t *testing.T) {
	cases := []string{"extra-root", "ownership.key", "secrets", "pairing.plist", "extra-object", "extra-descriptor", "missing-object", "missing-descriptor", "descriptor-mismatch", "catalog-change", "identity-change", "object-extra-child", "orphan-work", "missing-work", "missing-transaction", "atomic-transaction", "work-extra-child", "work-link", "object-link", "payload-link", "payload-fifo", "metadata-link", "transaction-extra", "sealing", "deleting", "metadata", "ready", "revision", "source-stamp", "explicit-delete", "previous"}
	for _, kind := range cases {
		t.Run(kind, func(t *testing.T) {
			s := storeFixture(t)
			p := transferCommitted(t, s)
			w, _ := preparePoint(t, s)
			h := transferHold(t, s)
			object := filepath.Join(s.path, "objects", p.ID)
			descriptor := filepath.Join("descriptors", p.ID+".json")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "extra-root", "ownership.key", "secrets", "pairing.plist":
				cloneTestWrite(t, filepath.Join(s.path, kind), []byte("synthetic"))
			case "extra-object":
				must(os.Mkdir(filepath.Join(s.path, "objects", cloneTestID(t)), 0755))
			case "extra-descriptor":
				cloneTestWrite(t, filepath.Join(s.path, "descriptors", cloneTestID(t)+".json"), []byte("{}"))
			case "missing-object":
				must(os.Rename(object, filepath.Join(t.TempDir(), "detached")))
			case "missing-descriptor":
				must(os.Remove(filepath.Join(s.path, descriptor)))
			case "descriptor-mismatch":
				p.Pinned = !p.Pinned
				must(s.writeJSON(descriptor, p))
			case "catalog-change":
				c := s.snapshotUnsafe()
				c.Revision++
				must(s.writeJSON("catalog.json", c))
			case "identity-change":
				identity := s.identity
				identity.ID = cloneTestID(t)
				must(s.writeJSON("store.json", identity))
			case "object-extra-child":
				cloneTestWrite(t, filepath.Join(object, "extra"), nil)
			case "orphan-work":
				must(os.Mkdir(filepath.Join(s.path, "work", cloneTestID(t)), 0755))
			case "missing-work":
				must(os.Rename(w.Parent, filepath.Join(t.TempDir(), "detached")))
			case "missing-transaction":
				must(os.Remove(filepath.Join(s.path, "transactions", w.ID+".json")))
			case "atomic-transaction":
				cloneTestWrite(t, filepath.Join(s.path, "transactions", ".atomic-extra"), nil)
			case "work-extra-child":
				cloneTestWrite(t, filepath.Join(w.Parent, "extra"), nil)
			case "work-link", "object-link":
				path := w.Parent
				if kind == "object-link" {
					path = object
				}
				detached := filepath.Join(t.TempDir(), "detached")
				must(os.Rename(path, detached))
				must(os.Symlink(detached, path))
			case "payload-link":
				must(os.Symlink(t.TempDir(), filepath.Join(object, s.identity.UDID, "link")))
			case "payload-fifo":
				must(syscall.Mkfifo(filepath.Join(object, s.identity.UDID, "fifo"), 0755))
			case "metadata-link":
				must(os.Remove(filepath.Join(s.path, descriptor)))
				must(os.Symlink(filepath.Join(s.path, "catalog.json"), filepath.Join(s.path, descriptor)))
			default:
				tx, err := s.readTransaction(w.ID)
				must(err)
				switch kind {
				case "sealing", "deleting", "metadata", "ready":
					tx.Phase = kind
					tx.Point = &p
				case "revision":
					tx.Revision = 1
				case "source-stamp":
					tx.SourceStamp = "bad"
				case "explicit-delete":
					tx.ExplicitDelete = true
				case "previous":
					tx.Previous = &p
				case "transaction-extra":
					tx.ID = cloneTestID(t)
				}
				must(s.saveTransaction(tx))
			}
			// Shape-invalid trees cannot use ContentManifest; compare a raw lstat
			// inventory and regular-file bytes without following any links.
			before := cloneTestRaw(t, s.path)
			destination := filepath.Join(t.TempDir(), "clone")
			got, err := h.Clone(context.Background(), destination, cloneTestID(t), true)
			if got != nil || err == nil {
				if got != nil {
					_ = got.Close()
				}
				t.Fatal("illegal set accepted", kind, err)
			}
			if !reflect.DeepEqual(before, cloneTestRaw(t, s.path)) {
				t.Fatal("rejection modified source")
			}
		})
	}
}

func cloneTestRaw(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		value := fmt.Sprintf("%s/%d/%d/%s", info.Mode(), info.Size(), info.ModTime().UnixNano(), fileIdentity(info))
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			value += string(data)
		}
		out[path] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTransferCloneFaultsAndChanges(t *testing.T) {
	for _, kind := range []string{"created-error", "copied-error", "metadata-error", "recovered-error", "cancel-before", "cancel-created", "cancel-copied", "source-content", "source-catalog", "source-transaction", "source-extra", "source-replaced", "target-content", "target-late-content", "target-metadata", "target-replaced", "parent-replaced", "metadata-preexists", "metadata-symlink", "directory-replaced"} {
		t.Run(kind, func(t *testing.T) {
			s := storeFixture(t)
			p := transferCommitted(t, s)
			w, _ := preparePoint(t, s)
			h := transferHold(t, s)
			sourceCheckPath := s.path
			before := cloneTestRaw(t, sourceCheckPath)
			parent := filepath.Join(t.TempDir(), "parent")
			if err := os.Mkdir(parent, 0755); err != nil {
				t.Fatal(err)
			}
			destination, id := filepath.Join(parent, "clone"), cloneTestID(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "cancel-before" {
				cancel()
			}
			fired := false
			injected := errors.New("synthetic clone failure")
			step := func(stage string) error {
				if fired {
					return nil
				}
				at := "metadata"
				switch kind {
				case "created-error", "cancel-created", "metadata-preexists", "metadata-symlink", "directory-replaced":
					at = "created"
				case "copied-error", "cancel-copied":
					if strings.HasPrefix(stage, "copied:") {
						at = stage
					}
				case "recovered-error":
					at = "recovered"
				case "target-late-content":
					at = "verified"
				}
				if stage != at {
					return nil
				}
				fired = true
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				switch kind {
				case "created-error", "copied-error", "metadata-error", "recovered-error":
					return injected
				case "cancel-created", "cancel-copied":
					cancel()
				case "source-content":
					cloneTestWrite(t, filepath.Join(s.path, "objects", p.ID, s.identity.UDID, "Info.plist"), []byte("mutation"))
				case "source-catalog":
					c := s.snapshotUnsafe()
					c.Revision++
					must(s.writeJSON("catalog.json", c))
				case "source-transaction":
					tx, err := s.readTransaction(w.ID)
					must(err)
					tx.JobID = "changed"
					must(s.saveTransaction(tx))
				case "source-extra":
					cloneTestWrite(t, filepath.Join(s.path, "extra"), nil)
				case "source-replaced":
					sourceCheckPath = s.path + "-detached"
					must(os.Rename(s.path, sourceCheckPath))
					must(os.Mkdir(s.path, 0755))
				case "target-content", "target-late-content":
					cloneTestWrite(t, filepath.Join(destination, "objects", p.ID, s.identity.UDID, "Info.plist"), []byte("mutation"))
				case "target-metadata":
					cloneTestWrite(t, filepath.Join(destination, "catalog.json"), []byte("{}"))
				case "target-replaced":
					must(os.Rename(destination, destination+"-detached"))
					must(os.Mkdir(destination, 0755))
				case "parent-replaced":
					must(os.Rename(parent, parent+"-detached"))
					must(os.Mkdir(parent, 0755))
				case "metadata-preexists":
					cloneTestWrite(t, filepath.Join(destination, "store.json"), []byte("exclusive sentinel"))
				case "metadata-symlink":
					must(os.Symlink(filepath.Join(s.path, "store.json"), filepath.Join(destination, "store.json")))
				case "directory-replaced":
					must(os.Rename(filepath.Join(destination, "objects"), filepath.Join(destination, "detached")))
					must(os.Mkdir(filepath.Join(destination, "objects"), 0755))
				}
				if strings.HasPrefix(kind, "source-") {
					before = cloneTestRaw(t, sourceCheckPath)
				}
				return nil
			}
			got, err := h.clone(ctx, destination, id, true, step)
			if got != nil || err == nil {
				if got != nil {
					_ = got.Close()
				}
				t.Fatal("fault accepted", kind, err)
			}
			if kind != "cancel-before" && !fired {
				t.Fatal("fault was not reached")
			}
			if strings.HasSuffix(kind, "-error") && !errors.Is(err, injected) {
				t.Fatal("lost injected error", err)
			}
			if strings.HasPrefix(kind, "cancel-") && !errors.Is(err, context.Canceled) {
				t.Fatal("lost cancellation", err)
			}
			if !reflect.DeepEqual(before, cloneTestRaw(t, sourceCheckPath)) {
				t.Fatal("clone changed source")
			}
			if kind == "cancel-before" {
				if _, e := os.Lstat(destination); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("cancel created destination", e)
				}
				return
			}
			partial := destination
			if kind == "target-replaced" {
				partial += "-detached"
			}
			if kind == "parent-replaced" {
				partial = filepath.Join(parent+"-detached", "clone")
			}
			if _, e := os.Stat(partial); e != nil {
				t.Fatal("failed copy was removed", e)
			}
			f, e := os.OpenFile(filepath.Join(partial, "lock"), os.O_RDWR, 0)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
				t.Fatal("failed clone leaked lock", e)
			}
			if kind == "metadata-preexists" {
				data, e := os.ReadFile(filepath.Join(partial, "store.json"))
				if e != nil || string(data) != "exclusive sentinel" {
					t.Fatal("metadata overwritten", e)
				}
			}
		})
	}
}

// Cancels from inside active stream I/O checks, without scheduling-dependent sleeps.
type cloneCancelContext struct {
	context.Context
	cancel context.CancelFunc
	calls  atomic.Int64
	at     int64
	once   sync.Once
}

func (c *cloneCancelContext) Err() error {
	if c.calls.Add(1) >= c.at {
		c.once.Do(c.cancel)
	}
	return c.Context.Err()
}

func TestTransferClonePipeTerminates(t *testing.T) {
	for _, kind := range []string{"import-reject", "export-reject", "cancel-active"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			cloneTestWrite(t, filepath.Join(source, "payload"), bytes.Repeat([]byte{17}, 2<<20))
			files := cloneTestManifest(t, source)
			base, cancel := context.WithCancel(context.Background())
			defer cancel()
			var ctx context.Context = base
			destination := filepath.Join(t.TempDir(), "clone")
			switch kind {
			case "import-reject":
				if err := os.Mkdir(destination, 0755); err != nil {
					t.Fatal(err)
				}
			case "export-reject":
				files[1].SHA256 = strings.Repeat("0", 64)
			case "cancel-active":
				ctx = &cloneCancelContext{Context: base, cancel: cancel, at: 100}
			}
			done := make(chan error, 1)
			go func() { done <- cloneContent(ctx, source, destination, files) }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("fault unexpectedly succeeded")
				}
				if kind == "cancel-active" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				cancel()
				t.Fatal("owned pipe/export deadlocked")
			}
		})
	}
}

func TestTransferCloneEmptyStoreAndExternalParentAlias(t *testing.T) {
	s := storeFixture(t)
	h := transferHold(t, s)
	realParent := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(realParent, alias); err != nil {
		t.Fatal(err)
	}
	clone, err := h.Clone(context.Background(), filepath.Join(alias, "clone"), cloneTestID(t), false)
	if err != nil {
		t.Fatal(err)
	}
	defer clone.Close()
	if clone.path != filepath.Join(realParent, "clone") {
		t.Fatal("parent not canonicalized")
	}
	report, err := clone.Recover(context.Background())
	if err != nil || len(report.Uncommitted)+len(report.Recovered)+len(report.Unclaimed) != 0 {
		t.Fatal(report, err)
	}
}

func TestTransferCloneRepeatedFailuresCloseHandles(t *testing.T) {
	s := storeFixture(t)
	transferCommitted(t, s)
	h := transferHold(t, s)
	readFDs := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	// Warm up the runtime poller before measuring owned descriptors.
	for i := range 12 {
		before := readFDs()
		got, err := h.clone(context.Background(), filepath.Join(t.TempDir(), "clone"), cloneTestID(t), false, func(stage string) error {
			if slices.Contains([]string{"created", "recovered"}, stage) && (i%2 == 0 || stage == "recovered") {
				return errors.New("stop")
			}
			return nil
		})
		if got != nil || err == nil {
			t.Fatal("injection failed")
		}
		if after := readFDs(); i > 0 && after != before {
			t.Fatalf("descriptor leak: %d -> %d", before, after)
		}
	}
}
