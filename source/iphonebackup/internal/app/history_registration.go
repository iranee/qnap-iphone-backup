package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"iphonebackup/internal/backupstore"
)

type historyRegistrationFile struct {
	Name         string `json:"name"`
	Source       string `json:"source"`
	BeforeSHA256 string `json:"before_sha256,omitempty"`
	AfterSHA256  string `json:"after_sha256"`
	Mode         uint32 `json:"mode"`
}

type historyRegistrationPlan struct {
	Schema            int                       `json:"schema"`
	Store             string                    `json:"store"`
	UDID              string                    `json:"udid"`
	WorkID            string                    `json:"work_id"`
	JobID             string                    `json:"job_id"`
	SourceFingerprint string                    `json:"source_fingerprint"`
	TransactionSHA256 string                    `json:"transaction_sha256"`
	Files             []historyRegistrationFile `json:"files"`
}

// 仅生成候选登记；原库只读和刷盘，不执行发布、恢复或清理。
func PrepareHistoryRegistration(ctx context.Context, configs, storePath, workID, checkPath, output, plistutil string) error {
	if err := validateHistoryPlistutil(plistutil); err != nil {
		return err
	}
	for _, p := range []string{configs, storePath, checkPath, output} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("登记准备路径必须为规范绝对路径")
		}
	}
	if !backupstore.ValidID(workID) {
		return backupstore.ErrInvalid
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("候选输出目录已存在或不可检查：%w", backupstore.ErrConflict)
	}
	var identity backupstore.Identity
	if _, _, err := readRegistrationJSON(filepath.Join(storePath, "store.json"), &identity); err != nil {
		return err
	}
	if filepath.Base(storePath) != identity.UDID || filepath.Base(filepath.Dir(storePath)) != "v1" || filepath.Base(filepath.Dir(filepath.Dir(storePath))) != ".iosbackup-history" {
		return backupstore.ErrInvalid
	}
	store, err := backupstore.Open(storePath, identity.UDID, identity.ID)
	if err != nil {
		return err
	}
	defer store.Close()
	var catalog backupstore.Catalog
	catalogData, catalogMode, err := readRegistrationJSON(filepath.Join(storePath, "catalog.json"), &catalog)
	if err != nil || catalog.Validate(identity) != nil || catalog.Revision != 1 || len(catalog.Points) != 0 || len(catalog.Baselines) != 0 {
		return fmt.Errorf("仅支持空历史库的首次登记：%w", backupstore.ErrConflict)
	}
	var tx struct {
		Schema  int    `json:"schema"`
		ID      string `json:"id"`
		StoreID string `json:"store_id"`
		JobID   string `json:"job_id"`
		Phase   string `json:"phase"`
	}
	txData, _, err := readRegistrationJSON(filepath.Join(storePath, "transactions", workID+".json"), &tx)
	if err != nil {
		return err
	}
	if tx.Schema != 1 || tx.ID != workID || tx.StoreID != identity.ID || tx.Phase != "work" || !backupJobIDPattern.MatchString(tx.JobID) {
		return backupstore.ErrInvalid
	}
	var locations historyLocations
	locationsData, locationsMode, err := readRegistrationJSON(filepath.Join(configs, "history-stores.json"), &locations)
	if err != nil {
		return err
	}
	st, ok := locations.Devices[identity.UDID]
	if !ok || locations.Schema != 1 || len(locations.Stores) != 1 || len(locations.Devices) != 1 || locations.Stores[0] != (historyLocation{ID: identity.ID, UDID: identity.UDID, Path: storePath}) || st.StoreID != identity.ID || st.Phase != "active" || !st.MigrationDone || st.LatestPoint != "" || st.LatestStore != "" || st.WritableID != "" || st.WritableStore != "" || st.RetiredWork != "" || st.RetiredStore != "" || st.MigratingWork != "" || st.MigratingStore != "" || st.PointDeletion != nil || st.CurrentDeleted || st.CurrentReset || st.TransitionSource != "" || st.Count < 1 || st.Count > 365 || !backupstore.ValidID(st.EpochID) || filepath.Join(st.Root, ".iosbackup-history", "v1", identity.UDID) != storePath {
		return fmt.Errorf("历史登记与单一未提交工作目录不匹配：%w", backupstore.ErrConflict)
	}
	var generations backupGenerations
	generationPath := filepath.Join(configs, "backup-generations", "v1", identity.UDID+".json")
	generationData, generationMode, err := readRegistrationJSON(generationPath, &generations)
	if err != nil {
		return err
	}
	gen := generations.Generations[generations.Current]
	if gen.Kind != "unencrypted" || gen.KeybagDigest == "" || gen.CredentialRef != "" || gen.CredentialVerified || generations.Pending != nil || len(generations.Unresolved) != 0 {
		return fmt.Errorf("不属于已确认的未加密摘要错误：%w", backupstore.ErrConflict)
	}
	parent := filepath.Join(storePath, "work", workID)
	src, err := locateBackupIndexSourceAt(ctx, identity.UDID, parent)
	if err != nil {
		return err
	}
	root, err := openBackupIndexRoot(src)
	if err != nil {
		return err
	}
	converter := func(ctx context.Context, data []byte) ([]byte, error) {
		return historyInspectPlistLimit.convertBackupBinaryPlistCommand(ctx, plistutil, data)
	}
	manifest, err := historyInspectPlistLimit.readPlist(ctx, root, "Manifest.plist", converter)
	root.Close()
	if err != nil {
		_, reason := backupCheckError(err)
		return &historyInspectError{fmt.Sprintf("读取登记元数据失败（原因=%s）", reason), err}
	}
	encrypted, valid := manifest["IsEncrypted"].(bool)
	if !valid || encrypted || historyKeybagDigest(manifest) != gen.KeybagDigest {
		return fmt.Errorf("来源加密信息与故障记录不匹配：%w", backupstore.ErrChanged)
	}
	gen.KeybagDigest = ""
	generations.Generations[generations.Current] = gen
	if err := validateBackupGenerations(generations, identity.UDID); err != nil {
		return err
	}
	var evidence historyInspectionResult
	if _, _, err := readRegistrationJSON(checkPath, &evidence); err != nil {
		return err
	}
	if evidence.Event != "completed" || evidence.Integrity != "passed" {
		return fmt.Errorf("缺少已通过的数据库完整性核验：%w", backupstore.ErrChanged)
	}
	check := evidence.Result
	fingerprint, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		return err
	}
	if !validBackupCheckResult(check) || check.State != "passed" || check.Kind != "manifest" || !check.MetadataComplete || !check.ManifestComplete || check.Freshness != "current" || check.RecordsChecked == 0 || check.SourceKey != src.Key || check.SourceIdentity != src.Identity || check.SourceFingerprint != fingerprint || check.MissingObjects != 0 || check.InvalidRecords != 0 || check.UnsupportedRecords != 0 || check.CompletedAt.IsZero() || check.CompletedAt.After(time.Now().Add(time.Minute)) {
		return fmt.Errorf("缺少与当前来源一致的完整清单核验：%w", backupstore.ErrChanged)
	}
	var summary backupJobSummary
	summaryPath := filepath.Join(configs, "backup-jobs", "v1", tx.JobID+".summary.json")
	summaryData, summaryMode, err := readRegistrationJSON(summaryPath, &summary)
	if err != nil {
		return err
	}
	if !validBackupJobSummary(summary) || summary.ID != tx.JobID || summary.UDID != identity.UDID || summary.ExecutionState != "succeeded" || summary.State != "succeeded" || summary.HistoryState != "failed" || summary.HistoryPhase != "commit" || summary.HistoryCommitted || summary.PointID != "" || summary.ExecutionCompletedAt.IsZero() || summary.Check == nil || summary.Check.State != "passed" || !summary.Check.MetadataComplete || check.CompletedAt.Before(summary.ExecutionCompletedAt) {
		return fmt.Errorf("原任务缺少传输成功证据：%w", backupstore.ErrConflict)
	}
	var envelope backupConfigEnvelope
	configData, configMode, err := readRegistrationJSON(filepath.Join(configs, "backup_configs.json"), &envelope)
	if err != nil {
		return err
	}
	cfg, exists := envelope.Configs[identity.UDID]
	if envelope.SchemaVersion != 1 || !exists || cfg.UDID != identity.UDID || cfg.BackupDirectory != st.Root || !cfg.History.Enabled {
		return backupstore.ErrInvalid
	}
	for id, c := range envelope.Configs {
		if !udidPattern.MatchString(id) || c.UDID != id {
			return backupstore.ErrInvalid
		}
		c.AutoBackupEnabled = false
		envelope.Configs[id] = c
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return err
	}
	point := backupstore.Point{Generation: gen, EpochID: st.EpochID, CompletedAt: summary.ExecutionCompletedAt, Day: summary.ExecutionCompletedAt.In(loc).Format("2006-01-02"), Timezone: loc.String(), State: "normal", Check: historyCheckEvidence(check)}
	point, err = store.InspectRetainedWork(ctx, workID, point)
	if err != nil {
		return err
	}
	after, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		return err
	}
	if after != fingerprint {
		return backupstore.ErrChanged
	}
	catalog.Revision++
	catalog.Points[point.ID] = point
	catalog.Baselines[point.Generation.ID] = point.ID
	if err := catalog.Validate(identity); err != nil {
		return err
	}
	st.LatestPoint, st.LatestStore = point.ID, point.StoreID
	locations.Devices[identity.UDID] = st
	summary.PointLinkVersion, summary.PointID, summary.HistoryCommitted = backupJobPointLinkVersion, point.ID, true
	summary.HistoryState, summary.HistoryPhase = "saved", "completed"
	check.ID, check.SourceRef, check.Freshness = tx.JobID, "point:"+point.ID, "unknown"
	check.SourceKey, check.SourceIdentity, check.SourceFingerprint = "", "", ""
	summary.Check = &check
	summary.Revision++
	if !validBackupJobSummary(summary) {
		return backupstore.ErrInvalid
	}
	plan := historyRegistrationPlan{Schema: 1, Store: storePath, UDID: identity.UDID, WorkID: workID, JobID: tx.JobID, SourceFingerprint: fingerprint, TransactionSHA256: registrationSHA(txData)}
	type candidate struct {
		name, path string
		before     []byte
		mode       os.FileMode
		value      any
	}
	candidates := []candidate{
		{"backup_configs.json", filepath.Join(configs, "backup_configs.json"), configData, configMode, envelope},
		{"descriptor.json", filepath.Join(storePath, "descriptors", workID+".json"), nil, 0600, point},
		{"catalog.json", filepath.Join(storePath, "catalog.json"), catalogData, catalogMode, catalog},
		{"history-stores.json", filepath.Join(configs, "history-stores.json"), locationsData, locationsMode, locations},
		{"summary.json", summaryPath, summaryData, summaryMode, summary},
		{"generation.json", generationPath, generationData, generationMode, generations},
	}
	for _, c := range candidates {
		if c.before == nil {
			continue
		}
		current, _, e := readRegistrationBytes(c.path)
		if e != nil {
			return e
		}
		if !bytes.Equal(current, c.before) {
			return backupstore.ErrChanged
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Mkdir(output, 0755); err != nil {
		return err
	}
	if err := writeRegistrationFile(filepath.Join(output, "transaction.original.json"), txData, 0600); err != nil {
		return err
	}
	for _, c := range candidates {
		data, err := json.Marshal(c.value)
		if err != nil {
			return err
		}
		entry := historyRegistrationFile{Name: c.name, Source: c.path, AfterSHA256: registrationSHA(data), Mode: uint32(c.mode.Perm())}
		if c.before != nil {
			entry.BeforeSHA256 = registrationSHA(c.before)
			if err := writeRegistrationFile(filepath.Join(output, c.name+".original"), c.before, c.mode); err != nil {
				return err
			}
		}
		if err := writeRegistrationFile(filepath.Join(output, c.name), data, c.mode); err != nil {
			return err
		}
		plan.Files = append(plan.Files, entry)
	}
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	if err = writeRegistrationFile(filepath.Join(output, "plan.json"), data, 0600); err != nil {
		return err
	}
	return syncRegistrationDirs(output, filepath.Dir(output))
}

func registrationSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readRegistrationJSON(path string, value any) ([]byte, os.FileMode, error) {
	data, mode, err := readRegistrationBytes(path)
	if err == nil {
		err = decodeStrictJSON(data, value)
	}
	return data, mode, err
}

func readRegistrationBytes(path string) ([]byte, os.FileMode, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, 0, backupstore.ErrUnsafe
	}
	data, err := io.ReadAll(io.LimitReader(f, 16<<20+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(data)) != info.Size() {
		return nil, 0, backupstore.ErrChanged
	}
	return data, info.Mode().Perm(), nil
}

func writeRegistrationFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	return errors.Join(writeErr, f.Close())
}

func syncRegistrationDirs(paths ...string) error {
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = errors.Join(f.Sync(), f.Close())
		if err != nil {
			return err
		}
	}
	return nil
}
