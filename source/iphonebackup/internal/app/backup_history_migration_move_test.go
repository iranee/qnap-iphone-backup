//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/persistence"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// 旧普通目录带可识别完成时间，迁移后应成为正常版本。
func historyLegacyFixture(t *testing.T, a *application) (string, uint64) {
	t.Helper()
	a.configs["CONTROL"].History = backupstore.Policy{Count: 3}
	legacy := filepath.Join(a.paths.BackupsRoot, "CONTROL")
	writeHistoryBackup(t, legacy, "finished", "legacy")
	stamp := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(legacy, "Status.plist"), []byte(`<plist><dict><key>SnapshotState</key><string>finished</string><key>Date</key><date>`+stamp+`</date></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	return legacy, historyInode(t, filepath.Join(legacy, "payload"))
}

func historyInode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(info.Sys().(*syscall.Stat_t).Ino)
}

func historyRestart(t *testing.T, a *application) {
	t.Helper()
	a.closeBackupIndex()
	if err := a.backupStorage.close(); err != nil {
		t.Fatal(err)
	}
	if err := a.recoverBackupStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
}

var historyEnabledPolicy = backupstore.Policy{Enabled: true, Count: 3}

// 迁移完成：原目录消失，唯一版本中的文件就是原来的 inode，迁移引用已解除。
func assertHistoryLegacyMoved(t *testing.T, a *application, legacy string, inode uint64) {
	t.Helper()
	if _, err := os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy directory still present after move", err)
	}
	points := historyPoints(t, a)
	if len(points) != 1 {
		t.Fatalf("want exactly one imported point, got %d", len(points))
	}
	for id, p := range points {
		if p.State != "normal" {
			t.Fatalf("imported point state %q", p.State)
		}
		lease, err := a.backupStorage.stores[p.StoreID].Acquire(id)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(lease.Directory, "payload")
		data, err := os.ReadFile(path)
		got := historyInode(t, path)
		lease.Close()
		if err != nil || string(data) != "legacy" {
			t.Fatalf("imported content %q: %v", data, err)
		}
		if got != inode {
			t.Fatalf("payload inode changed %d -> %d: data was copied, not moved", inode, got)
		}
	}
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil || !st.MigrationDone || st.MigratingStore != "" || st.MigratingWork != "" || st.WritableID != "" || st.LatestPoint == "" {
		t.Fatalf("migration state not finished: %+v, %v", st, err)
	}
	for _, s := range a.backupStorage.stores {
		if ids, err := s.UncommittedWork(); err != nil || len(ids) != 0 {
			t.Fatalf("migration left work behind: %v %v", ids, err)
		}
	}
}

func historyMigratingWorkDir(t *testing.T, a *application) (historyDeviceState, string) {
	t.Helper()
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil || st.MigratingWork == "" || st.MigratingStore == "" {
		t.Fatalf("migration reference not durable: %+v, %v", st, err)
	}
	path, err := a.backupStorage.historyStorePath(st.MigratingStore)
	if err != nil {
		t.Fatal(err)
	}
	return st, filepath.Join(path, "work", st.MigratingWork)
}

func TestHistoryLegacyMigrationRenamesDirectory(t *testing.T) {
	a := historyTestApp(t)
	legacy, inode := historyLegacyFixture(t, a)
	order := []string{}
	a.backupStorage.write = func(path string, data []byte, mode os.FileMode) error {
		var loc historyLocations
		if err := json.Unmarshal(data, &loc); err != nil {
			return err
		}
		if st := loc.Devices["CONTROL"]; st.MigratingWork != "" {
			// 引用落盘时来源必须仍在原处，且 work 尚未建立。
			if _, err := os.Lstat(filepath.Join(legacy, "payload")); err != nil {
				t.Error("source moved before reference was durable", err)
			}
			for _, store := range loc.Stores {
				if store.ID == st.MigratingStore {
					if _, err := os.Lstat(filepath.Join(store.Path, "work", st.MigratingWork)); !errors.Is(err, os.ErrNotExist) {
						t.Error("work created before reference was durable", err)
					}
				}
			}
			order = append(order, "reference")
		}
		return persistence.WriteFileAtomic(path, data, mode)
	}
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err != nil {
		t.Fatal(err)
	}
	a.backupStorage.write = nil
	if len(order) != 1 {
		t.Fatalf("migration reference saved %d times", len(order))
	}
	assertHistoryLegacyMoved(t, a, legacy, inode)
	root, release, err := a.acquireHistoryRead("CONTROL", a.paths.BackupsRoot)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "CONTROL", "payload"))
	release()
	if err != nil || string(data) != "legacy" {
		t.Fatal("current source does not read the moved backup", err)
	}
}

func TestHistoryLegacyMigrationRecoversBeforeRename(t *testing.T) {
	for _, withWork := range []bool{false, true} {
		t.Run(map[bool]string{false: "reference-only", true: "empty-work"}[withWork], func(t *testing.T) {
			a := historyTestApp(t)
			legacy, inode := historyLegacyFixture(t, a)
			injected := false
			a.backupStorage.write = func(path string, data []byte, mode os.FileMode) error {
				var loc historyLocations
				if err := json.Unmarshal(data, &loc); err != nil {
					return err
				}
				if err := persistence.WriteFileAtomic(path, data, mode); err != nil {
					return err
				}
				if loc.Devices["CONTROL"].MigratingWork != "" && !injected {
					injected = true
					return errors.New("injected stop after migration reference")
				}
				return nil
			}
			if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err == nil || !injected {
				t.Fatalf("stop not injected: %v", err)
			}
			historyRestart(t, a)
			st, parent := historyMigratingWorkDir(t, a)
			if withWork {
				// 等同于建立 work 后、rename 前断电。
				s, err := a.backupStorage.store(st.MigratingStore)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.NewWorkWithID("crashed-migration", st.MigratingWork); err != nil {
					t.Fatal(err)
				}
				historyRestart(t, a)
			}
			if _, err := os.Lstat(filepath.Join(parent, "CONTROL")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("source moved without rename", err)
			}
			root, release, err := a.acquireHistoryRead("CONTROL", a.paths.BackupsRoot)
			if err != nil {
				t.Fatal("unmoved source unavailable", err)
			}
			data, err := os.ReadFile(filepath.Join(root, "CONTROL", "payload"))
			release()
			if err != nil || string(data) != "legacy" || historyInode(t, filepath.Join(legacy, "payload")) != inode {
				t.Fatal("original source changed before rename", err)
			}
			if err = a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err != nil {
				t.Fatal(err)
			}
			assertHistoryLegacyMoved(t, a, legacy, inode)
		})
	}
}

func TestHistoryLegacyMigrationRecoversAfterRename(t *testing.T) {
	a := historyTestApp(t)
	legacy, inode := historyLegacyFixture(t, a)
	registry := a.generationRegistry()
	if _, err := registry.historyGeneration("CONTROL", ""); err != nil {
		t.Fatal(err)
	}
	// rename 之后、提交之前的导入步骤失败，等同于此处断电。
	registry.write = func(string, []byte, os.FileMode) error { return syscall.EIO }
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, syscall.EIO) {
		t.Fatalf("import stop not reached: %v", err)
	}
	registry.write = nil
	historyRestart(t, a)
	_, parent := historyMigratingWorkDir(t, a)
	if _, err := os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy directory not moved", err)
	}
	if got := historyInode(t, filepath.Join(parent, "CONTROL", "payload")); got != inode {
		t.Fatal("moved payload is not the original inode")
	}
	root, release, err := a.acquireHistoryRead("CONTROL", a.paths.BackupsRoot)
	if err != nil {
		t.Fatal("moved source unavailable after restart", err)
	}
	if root != parent {
		release()
		t.Fatalf("source %s, want migrating work %s", root, parent)
	}
	data, err := os.ReadFile(filepath.Join(root, "CONTROL", "payload"))
	release()
	if err != nil || string(data) != "legacy" {
		t.Fatal("moved source unreadable", err)
	}
	if len(historyPoints(t, a)) != 0 {
		t.Fatal("stopped migration published a point")
	}
	if err = a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err != nil {
		t.Fatal(err)
	}
	assertHistoryLegacyMoved(t, a, legacy, inode)
}

// historyMigratingPhase 读取迁移事务当前所处的阶段。
func historyMigratingPhase(t *testing.T, a *application) string {
	t.Helper()
	st, parent := historyMigratingWorkDir(t, a)
	tx, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(parent)), "transactions", st.MigratingWork+".json"))
	if err != nil || !json.Valid(tx) {
		t.Fatal(err)
	}
	var phase struct{ Phase string }
	if err = json.Unmarshal(tx, &phase); err != nil {
		t.Fatalf("unreadable migration transaction: %s", tx)
	}
	return phase.Phase
}

// 迁移提交中断后必须能原地重试，期间迁移引用和唯一来源（原 inode）不动，也不发布版本。
// 引擎现在把刷盘和复核放在意图之前，所以按中断位置分两种情况：
// 描述符位置在提交前已被占：意图之前就被拒绝，事务仍是 work，没有留下任何不可逆痕迹。
// 意图落盘之后写描述符失败：事务停在 sealing，重试先把意图退回 work 再提交。
func TestHistoryLegacyMigrationRetriesSealingCommit(t *testing.T) {
	t.Run("descriptor-blocked-before-intent", func(t *testing.T) {
		a := historyTestApp(t)
		legacy, inode := historyLegacyFixture(t, a)
		blocker := ""
		registry := a.generationRegistry()
		// 导入代际登记位于移动之后、提交之前：此时占住描述符位置。
		registry.write = func(path string, data []byte, mode os.FileMode) error {
			if blocker == "" {
				st, err := a.backupStorage.deviceState("CONTROL")
				if err != nil {
					return err
				}
				if st.MigratingWork == "" {
					return persistence.WriteFileAtomic(path, data, mode)
				}
				storePath, err := a.backupStorage.historyStorePath(st.MigratingStore)
				if err != nil {
					return err
				}
				blocker = filepath.Join(storePath, "descriptors", st.MigratingWork+".json")
				if err = os.Mkdir(blocker, 0700); err != nil {
					return err
				}
			}
			return persistence.WriteFileAtomic(path, data, mode)
		}
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) || blocker == "" {
			t.Fatalf("blocked commit not reached: %v", err)
		}
		registry.write = nil
		_, parent := historyMigratingWorkDir(t, a)
		// 被占的描述符位置在写入意图之前就被发现，事务不能前进到 sealing。
		if phase := historyMigratingPhase(t, a); phase != "work" {
			t.Fatalf("blocked commit left phase %q, want work", phase)
		}
		// 描述符位置不是一致的文件时不能继续，来源保持不动。
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) {
			t.Fatalf("inconsistent descriptor accepted: %v", err)
		}
		if got := historyInode(t, filepath.Join(parent, "CONTROL", "payload")); got != inode || len(historyPoints(t, a)) != 0 {
			t.Fatal("blocked retry changed the only source")
		}
		if phase := historyMigratingPhase(t, a); phase != "work" {
			t.Fatalf("blocked retry left phase %q, want work", phase)
		}
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err != nil {
			t.Fatal(err)
		}
		assertHistoryLegacyMoved(t, a, legacy, inode)
	})
	t.Run("descriptor-fails-after-intent", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("directory permissions do not stop root, the descriptor write cannot be made to fail")
		}
		a := historyTestApp(t)
		legacy, inode := historyLegacyFixture(t, a)
		descriptors := ""
		registry := a.generationRegistry()
		// 描述符目录只读：提交前的存在性检查照常通过，意图写进 transactions 之后写描述符失败。
		registry.write = func(path string, data []byte, mode os.FileMode) error {
			if descriptors == "" {
				st, err := a.backupStorage.deviceState("CONTROL")
				if err != nil {
					return err
				}
				if st.MigratingWork == "" {
					return persistence.WriteFileAtomic(path, data, mode)
				}
				storePath, err := a.backupStorage.historyStorePath(st.MigratingStore)
				if err != nil {
					return err
				}
				descriptors = filepath.Join(storePath, "descriptors")
				if err = os.Chmod(descriptors, 0500); err != nil {
					return err
				}
			}
			return persistence.WriteFileAtomic(path, data, mode)
		}
		t.Cleanup(func() {
			if descriptors != "" {
				_ = os.Chmod(descriptors, 0700)
			}
		})
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) || descriptors == "" {
			t.Fatalf("sealing failure not reached: %v", err)
		}
		registry.write = nil
		st, parent := historyMigratingWorkDir(t, a)
		if phase := historyMigratingPhase(t, a); phase != "sealing" {
			t.Fatalf("commit did not stop in sealing: %q", phase)
		}
		unchanged := func(step string) {
			t.Helper()
			if got := historyInode(t, filepath.Join(parent, "CONTROL", "payload")); got != inode || len(historyPoints(t, a)) != 0 {
				t.Fatalf("%s changed the only source", step)
			}
			if now, _ := historyMigratingWorkDir(t, a); now.MigratingStore != st.MigratingStore || now.MigratingWork != st.MigratingWork {
				t.Fatalf("%s changed the migration reference: %+v", step, now)
			}
		}
		unchanged("stopped commit")
		// 目录仍然只读：重试把意图退回 work 后再次停在同一处，不丢数据也不发布。
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) {
			t.Fatalf("retry on read-only descriptors: %v", err)
		}
		if phase := historyMigratingPhase(t, a); phase != "sealing" {
			t.Fatalf("second stop left phase %q, want sealing", phase)
		}
		unchanged("second stopped commit")
		// 描述符位置不是一致的文件时不能退回 work，来源保持不动。
		if err := os.Chmod(descriptors, 0700); err != nil {
			t.Fatal(err)
		}
		blocker := filepath.Join(descriptors, st.MigratingWork+".json")
		if err := os.Mkdir(blocker, 0700); err != nil {
			t.Fatal(err)
		}
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) {
			t.Fatalf("inconsistent descriptor accepted: %v", err)
		}
		if phase := historyMigratingPhase(t, a); phase != "sealing" {
			t.Fatalf("inconsistent descriptor moved phase to %q", phase)
		}
		unchanged("blocked retry")
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err != nil {
			t.Fatal(err)
		}
		assertHistoryLegacyMoved(t, a, legacy, inode)
	})
}

// 迁移走复制分支（可写当前备份受保留清单保护）时，提交在意图落盘后中断会把迁移自己的副本留在 sealing。
// 底层不再直接删除这个阶段的事务，重新开启和改为关闭两条路都必须先把意图退回再丢弃副本，
// 不能卡在冲突上，受保护的来源始终不动。
func TestHistoryMigrationCopyDiscardsSealingCopy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop root, the descriptor write cannot be made to fail")
	}
	for _, name := range []string{"retry-enable", "switch-to-disable"} {
		t.Run(name, func(t *testing.T) {
			a := historyTestApp(t)
			_, inode := historyLegacyFixture(t, a)
			registry := a.generationRegistry()
			if _, err := registry.historyGeneration("CONTROL", ""); err != nil {
				t.Fatal(err)
			}
			registry.write = func(string, []byte, os.FileMode) error { return syscall.EIO }
			if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, syscall.EIO) {
				t.Fatalf("import stop not reached: %v", err)
			}
			registry.write = nil
			disabled := backupstore.Policy{Count: 3}
			if err := a.saveHistoryPolicy("CONTROL", disabled, true); err != nil {
				t.Fatal(err)
			}
			if err := a.applyHistoryPolicy(context.Background(), "CONTROL", disabled, nil); err != nil {
				t.Fatal(err)
			}
			source, err := a.backupStorage.deviceState("CONTROL")
			if err != nil || source.Phase != "disabled" || source.WritableID == "" {
				t.Fatalf("writable source fixture: %+v, %v", source, err)
			}
			preservedWorkTestSave(t, a.backupStorage, []historyWorkReference{{StoreID: source.WritableStore, WorkID: source.WritableID}})
			sourceStore, err := a.backupStorage.store(source.WritableStore)
			if err != nil {
				t.Fatal(err)
			}
			sourceWork, err := sourceStore.WorkLocation(source.WritableID)
			if err != nil {
				t.Fatal(err)
			}
			sourceIntact := func(step string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(sourceWork.Directory, "payload"))
				if err != nil || string(data) != "legacy" || historyInode(t, filepath.Join(sourceWork.Directory, "payload")) != inode {
					t.Fatalf("%s changed the protected source: %q, %v", step, data, err)
				}
				if !a.backupStorage.preservedHistoryWork(source.WritableStore, source.WritableID) {
					t.Fatalf("%s dropped the preserved reference", step)
				}
			}
			descriptors := ""
			// 迁移引用落盘发生在复制和提交之前：此时把描述符目录改成只读，
			// 提交前的存在性检查照常通过，意图写进 transactions 之后写描述符失败。
			a.backupStorage.write = func(path string, data []byte, mode os.FileMode) error {
				var loc historyLocations
				if err := json.Unmarshal(data, &loc); err != nil {
					return err
				}
				if st := loc.Devices["CONTROL"]; descriptors == "" && st.MigratingWork != "" {
					for _, store := range loc.Stores {
						if store.ID == st.MigratingStore {
							descriptors = filepath.Join(store.Path, "descriptors")
							if err := os.Chmod(descriptors, 0500); err != nil {
								return err
							}
						}
					}
				}
				return persistence.WriteFileAtomic(path, data, mode)
			}
			t.Cleanup(func() {
				if descriptors != "" {
					_ = os.Chmod(descriptors, 0700)
				}
			})
			if err = a.saveHistoryPolicy("CONTROL", historyEnabledPolicy, true); err != nil {
				t.Fatal(err)
			}
			if err = a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) || descriptors == "" {
				t.Fatalf("sealing failure not reached: %v", err)
			}
			st, copyDir := historyMigratingWorkDir(t, a)
			if st.MigratingWork == source.WritableID {
				t.Fatal("migration consumed the preserved work instead of copying it")
			}
			if phase := historyMigratingPhase(t, a); phase != "sealing" {
				t.Fatalf("commit did not stop in sealing: %q", phase)
			}
			sourceIntact("stopped commit")
			if name == "switch-to-disable" {
				a.backupStorage.write = nil
				if err = os.Chmod(descriptors, 0700); err != nil {
					t.Fatal(err)
				}
				if err = a.saveHistoryPolicy("CONTROL", disabled, true); err != nil {
					t.Fatal(err)
				}
				if err = a.applyHistoryPolicy(context.Background(), "CONTROL", disabled, nil); err != nil {
					t.Fatalf("disable stuck on the sealing copy: %v", err)
				}
				now, err := a.backupStorage.deviceState("CONTROL")
				if err != nil || now.Phase != "disabled" || now.MigratingWork != "" || now.WritableStore != source.WritableStore || now.WritableID != source.WritableID {
					t.Fatalf("disable did not return to the protected source: %+v, %v", now, err)
				}
				if _, err = os.Lstat(copyDir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("migration copy not discarded", err)
				}
				if len(historyPoints(t, a)) != 0 {
					t.Fatal("discarded copy was published")
				}
				sourceIntact("disable")
				return
			}
			// 目录仍然只读：重试必须能丢弃上次的副本重新复制，并再次停在同一处，而不是返回冲突。
			if err = a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) || errors.Is(err, backupstore.ErrConflict) {
				t.Fatalf("retry stuck on the sealing copy: %v", err)
			}
			if now, _ := historyMigratingWorkDir(t, a); now.MigratingStore != st.MigratingStore || now.MigratingWork != st.MigratingWork {
				t.Fatalf("retry changed the migration reference: %+v", now)
			}
			sourceIntact("retry")
			a.backupStorage.write = nil
			if err = os.Chmod(descriptors, 0700); err != nil {
				t.Fatal(err)
			}
			if err = a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); err != nil {
				t.Fatal(err)
			}
			now, err := a.backupStorage.deviceState("CONTROL")
			if err != nil || !now.MigrationDone || now.MigratingWork != "" {
				t.Fatalf("migration not finished: %+v, %v", now, err)
			}
			points := historyPoints(t, a)
			if _, ok := points[st.MigratingWork]; !ok || len(points) != 1 {
				t.Fatalf("copy not published as the imported point: %+v", points)
			}
			sourceIntact("finished migration")
		})
	}
}

// 关闭时沿用已移动的 work，不能去缺失的原目录复制。
func TestHistoryDisableAdoptsMovedLegacySource(t *testing.T) {
	a := historyTestApp(t)
	legacy, inode := historyLegacyFixture(t, a)
	registry := a.generationRegistry()
	if _, err := registry.historyGeneration("CONTROL", ""); err != nil {
		t.Fatal(err)
	}
	registry.write = func(string, []byte, os.FileMode) error { return syscall.EIO }
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, syscall.EIO) {
		t.Fatalf("import stop not reached: %v", err)
	}
	registry.write = nil
	_, parent := historyMigratingWorkDir(t, a)
	disabled := backupstore.Policy{Count: 3}
	// 与设置接口一致：先保存新的开关目标，再启动转换。
	if err := a.saveHistoryPolicy("CONTROL", disabled, true); err != nil {
		t.Fatal(err)
	}
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", disabled, nil); err != nil {
		t.Fatal(err)
	}
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil || st.Phase != "disabled" || st.MigratingWork != "" || st.WritableID == "" || st.RetiredWork != "" {
		t.Fatalf("moved source not adopted: %+v, %v", st, err)
	}
	s, _ := a.backupStorage.store(st.WritableStore)
	work, err := s.WorkLocation(st.WritableID)
	if err != nil || work.Parent != parent {
		t.Fatalf("writable %s, want moved work %s: %v", work.Parent, parent, err)
	}
	if got := historyInode(t, filepath.Join(work.Directory, "payload")); got != inode {
		t.Fatal("disable copied instead of reusing the moved source")
	}
	if _, err = os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy path recreated", err)
	}
	if st.WritableGeneration.Kind != "unencrypted" || st.WritableCompletedAt.IsZero() {
		t.Fatalf("legacy metadata lost: %+v", st)
	}
}

// 改保留数量、开启转换都不清理；只有成功备份提交后才按新数量回收。
func TestHistoryPolicyChangesNeverCollect(t *testing.T) {
	a := historyTestApp(t)
	legacy, inode := historyLegacyFixture(t, a)
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", backupstore.Policy{Enabled: true, Count: 30}, nil); err != nil {
		t.Fatal(err)
	}
	assertHistoryLegacyMoved(t, a, legacy, inode)
	old := []backupstore.Point{olderHistoryPoint(t, a, 5, false), olderHistoryPoint(t, a, 6, false)}
	ctx := context.Background()
	for _, count := range []int{1, 2, 1} {
		if err := a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Enabled: true, Count: count}, nil); err != nil {
			t.Fatal(err)
		}
		if st, _ := a.backupStorage.deviceState("CONTROL"); st.Count != count {
			t.Fatalf("count not saved: %d", st.Count)
		}
		if len(historyPoints(t, a)) != 3 {
			t.Fatal("policy change collected points")
		}
	}
	historyCommand(t, a, "finished", "failed", 1, nil)
	if err := a.PerformBackup("CONTROL"); err == nil {
		t.Fatal("failure lost")
	}
	if len(historyPoints(t, a)) != 3 {
		t.Fatal("failed backup collected points")
	}
	historyCommand(t, a, "finished", "next", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	points := historyPoints(t, a)
	for _, p := range old {
		if _, ok := points[p.ID]; ok {
			t.Fatal("successful backup did not collect old point", p.ID)
		}
	}
	if len(points) != 1 {
		t.Fatalf("count 1 kept %d points", len(points))
	}
}
