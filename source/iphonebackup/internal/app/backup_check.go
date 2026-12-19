package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"iphonebackup/internal/i18n"
)

var errBackupCheckMetadataMissing = errors.New("required backup metadata missing")

var backupCheckDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var backupCheckSourceRefPattern = regexp.MustCompile(`^(point|work):[0-9a-f]{32}$`)

const (
	backupQuickCheckTimeout    = 30 * time.Second
	backupManifestCheckTimeout = 15 * time.Minute
)

// 检查结果只保存覆盖范围与计数；不保存备份内部路径，也不承诺内容哈希或恢复兼容性。
type backupCheckResult struct {
	LastCompleted      *backupCheckResult `json:"last_completed,omitempty"`
	ID                 string             `json:"id,omitempty"`
	Kind               string             `json:"kind"`
	State              string             `json:"state"`
	PlistFile          string             `json:"plist_file,omitempty"`
	PlistLimitMiB      int                `json:"plist_limit_mib,omitempty"`
	Reason             string             `json:"reason,omitempty"`
	StartedAt          time.Time          `json:"started_at"`
	CompletedAt        time.Time          `json:"completed_at,omitempty"`
	SourceKey          string             `json:"source_key,omitempty"`
	SourceIdentity     string             `json:"source_identity,omitempty"`
	SourceFingerprint  string             `json:"source_fingerprint,omitempty"`
	SourceRef          string             `json:"source_ref,omitempty"`
	Freshness          string             `json:"freshness"`
	MetadataComplete   bool               `json:"metadata_complete"`
	ManifestComplete   bool               `json:"manifest_complete"`
	RecordsChecked     int64              `json:"records_checked"`
	ObjectsChecked     int64              `json:"objects_checked"`
	MissingObjects     int64              `json:"missing_objects"`
	InvalidRecords     int64              `json:"invalid_records"`
	UnsupportedRecords int64              `json:"unsupported_records"`
	// Depth 为空表示旧版只核对对象存在；manifest 另核对大小，content 再比对 Digest。
	Depth                string `json:"depth,omitempty"`
	SizesChecked         int64  `json:"sizes_checked,omitempty"`
	SizeMismatches       int64  `json:"size_mismatches,omitempty"`
	ObjectsHashed        int64  `json:"objects_hashed,omitempty"`
	DigestMismatches     int64  `json:"digest_mismatches,omitempty"`
	ObjectsWithoutDigest int64  `json:"objects_without_digest,omitempty"`
}

func backupCheckError(err error) (string, string) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "unavailable", "timeout"
	case errors.Is(err, context.Canceled):
		return "unavailable", "cancelled"
	case errors.Is(err, errBackupCheckPasswordInvalid):
		return "unavailable", "password_invalid"
	case errors.Is(err, errBackupCheckMetadataMissing), errors.Is(err, errBackupIndexMissing):
		return "issues", "metadata_missing"
	case errors.Is(err, errBackupIndexCorrupt):
		return "issues", "metadata_invalid"
	case errors.Is(err, errBackupIndexLimit):
		return "unavailable", "resource_limit"
	case errors.Is(err, errBackupIndexUnsafeSource):
		return "unavailable", "unsafe_source"
	default:
		return "unavailable", "read_failed"
	}
}

func (limit plistReadLimit) readPlist(ctx context.Context, root *os.Root, name string, converter backupPlistConverter) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, info, err := openBackupIndexRegular(root, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(errBackupCheckMetadataMissing, err)
	}
	if err != nil {
		return nil, indexReadError(i18n.BackupIndexUnavailable, errBackupIndexUnavailable, err)
	}
	if info.Size() > int64(limit) {
		file.Close()
		return nil, &plistLimitError{file: name, limit: limit}
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	values, err := limit.parseBackupPlist(ctx, data, converter)
	if errors.Is(err, errPlistTooLarge) {
		return nil, &plistLimitError{file: name, limit: limit}
	}
	return values, err
}

type backupCheckObservation struct {
	Stage, File, Outcome string
	Record               *backupIndexRecord
	Result               backupCheckResult
	Error                error
}

// 调用者持有来源占用；独立读取器不访问设备、不修改清单或备份对象。
func (limit plistReadLimit) runBackupCheck(ctx context.Context, src backupIndexSource, kind string, converter backupPlistConverter, streamer backupManifestRowStreamer, observers ...func(backupCheckObservation)) backupCheckResult {
	return limit.runBackupCheckWith(ctx, src, kind, backupCheckOptions{}, converter, streamer, observers...)
}

func (limit plistReadLimit) runBackupCheckWith(ctx context.Context, src backupIndexSource, kind string, opts backupCheckOptions, converter backupPlistConverter, streamer backupManifestRowStreamer, observers ...func(backupCheckObservation)) (result backupCheckResult) {
	result = backupCheckResult{Kind: kind, State: "passed", Freshness: "current", StartedAt: time.Now().UTC(), SourceKey: src.Key, SourceIdentity: src.Identity, SourceFingerprint: src.Fingerprint}
	if kind == "manifest" {
		result.Depth = opts.depth()
	}
	report := func(stage, file, outcome string, record *backupIndexRecord, err error) {
		snapshot := result
		if stage == "started" {
			snapshot.State = "running"
		}
		for _, observe := range observers {
			if observe != nil {
				observe(backupCheckObservation{Stage: stage, File: file, Outcome: outcome, Record: record, Result: snapshot, Error: err})
			}
		}
	}
	var checkErr error
	defer func() {
		result.CompletedAt = time.Now().UTC()
		report("completed", "", result.State, nil, checkErr)
	}()
	report("started", "", "running", nil, nil)
	fail := func(err error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		checkErr = err
		result.State, result.Reason = backupCheckError(err)
		var sizeErr *plistLimitError
		if errors.As(err, &sizeErr) {
			result.PlistFile = sizeErr.file
			result.PlistLimitMiB = int(sizeErr.limit >> 20)
		}
		report("error", "", "failed", nil, err)
	}
	if err := ctx.Err(); err != nil {
		fail(err)
		return
	}
	if kind != "quick" && kind != "manifest" {
		result.State, result.Reason = "unavailable", "unsupported_check"
		return
	}
	root, err := openBackupIndexRoot(src)
	if err != nil {
		fail(err)
		return
	}
	defer root.Close()
	fingerprint, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		fail(err)
		return
	}
	result.SourceFingerprint = fingerprint
	defer func() {
		after, err := backupIndexSourceFingerprint(ctx, src)
		if err != nil {
			if result.State == "passed" {
				fail(err)
			}
			result.Freshness = "unknown"
			return
		}
		if fingerprint != after {
			result.State, result.Reason, result.Freshness = "unavailable", "source_changed", "stale"
			result.ManifestComplete = false
		}
	}()
	readMetadata := func(name string) (map[string]any, error) {
		report("metadata", name, "reading", nil, nil)
		values, err := limit.readPlist(ctx, root, name, converter)
		outcome := "read"
		if err != nil {
			outcome = "failed"
		}
		report("metadata", name, outcome, nil, err)
		return values, err
	}
	manifest, err := readMetadata("Manifest.plist")
	if err != nil {
		fail(err)
		return
	}
	encrypted, ok := manifest["IsEncrypted"].(bool)
	if !ok {
		result.State, result.Reason = "issues", "metadata_invalid"
		return
	}
	if _, err = readMetadata("Info.plist"); err != nil {
		fail(err)
		return
	}
	status, err := readMetadata("Status.plist")
	if err != nil {
		fail(err)
		return
	}
	state, ok := status["SnapshotState"].(string)
	if !ok {
		result.State, result.Reason = "issues", "metadata_invalid"
		return
	}
	if state != "finished" {
		result.State, result.Reason = "issues", "not_finished"
		return
	}
	report("metadata", "Manifest.db", "opening", nil, nil)
	file, _, err := openBackupIndexRegular(root, "Manifest.db")
	if errors.Is(err, os.ErrNotExist) {
		err = errors.Join(errBackupCheckMetadataMissing, err)
	}
	if err != nil {
		fail(err)
		return
	}
	info, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil {
		fail(statErr)
		return
	}
	if closeErr != nil {
		fail(closeErr)
		return
	}
	if info.Size() == 0 {
		result.State, result.Reason = "issues", "metadata_invalid"
		return
	}
	if err = ctx.Err(); err != nil {
		fail(err)
		return
	}
	report("metadata", "Manifest.db", "nonempty_regular_file", nil, nil)
	result.MetadataComplete = true
	if kind == "quick" {
		return
	}
	var keys backupCheckKeys
	var onRecord func(backupIndexRecord) error
	scan := func() (int, error) {
		if !opts.Sizes {
			return streamLocalBackupIndex(ctx, src, &encrypted, streamer, onRecord)
		}
		return streamLocalBackupIndexQuery(ctx, src, &encrypted, streamer, backupManifestCheckRowsSQL, onRecord)
	}
	if encrypted {
		if !opts.Sizes || opts.Password == "" {
			result.State, result.Reason = "unavailable", "encrypted_manifest"
			return
		}
		report("metadata", "Manifest.db", "unlocking", nil, nil)
		var manifestKey []byte
		keys, manifestKey, err = openBackupCheckKeys(ctx, manifest, opts.Password)
		if err != nil {
			fail(err)
			return
		}
		defer keys.close()
		scan = func() (int, error) {
			if err := requireStableBackupManifest(root, "Manifest.db"); err != nil {
				clear(manifestKey)
				return 0, err
			}
			plain, err := decryptBackupManifest(ctx, root, manifestKey, opts.TempDir)
			clear(manifestKey)
			if err != nil {
				return 0, err
			}
			defer plain.Close()
			count, err := streamBackupIndexFile(ctx, plain, filepath.Join(src.Directory, "Manifest.db"), streamer, backupManifestCheckRowsSQL, onRecord)
			if err == nil {
				err = requireStableBackupManifest(root, "Manifest.db")
			}
			return count, err
		}
	}
	onRecord = func(row backupIndexRecord) error {
		result.RecordsChecked++
		outcome := "metadata_only"
		var objectErr error
		defer func() { report("record", "", outcome, &row, objectErr) }()
		if !backupFileIDPattern.MatchString(row.FileID) {
			result.InvalidRecords++
			outcome = "invalid_record"
			return nil
		}
		switch row.Flags {
		case 1:
			file, info, err := openBackupObject(root, strings.ToLower(row.FileID))
			objectErr = err
			if errors.Is(err, os.ErrNotExist) {
				result.MissingObjects++
				outcome = "missing_object"
				return nil
			}
			if err != nil {
				outcome = "read_failed"
				return err
			}
			defer file.Close()
			result.ObjectsChecked++
			outcome = "object_opened"
			if !opts.Sizes {
				return nil
			}
			meta, ok := parseBackupFileMetadata(row.File)
			if opts.Content && (!ok || len(meta.Digest) == 0) {
				result.ObjectsWithoutDigest++
			}
			if ok && meta.SizeKnown {
				result.SizesChecked++
				// 备份期间仍在写入的数据库大小可能变化，只作提醒，不判定为异常。
				if !backupObjectSizeMatches(info.Size(), meta.Size, meta.EncryptionKey != nil) {
					result.SizeMismatches++
					outcome = "size_mismatch"
					return nil
				}
			}
			if !opts.Content {
				return nil
			}
			if !ok || len(meta.Digest) == 0 {
				outcome = "digest_missing"
				return nil
			}
			matched, err := backupObjectDigestMatches(ctx, file, meta, keys)
			if err != nil {
				objectErr = err
				outcome = "read_failed"
				return err
			}
			result.ObjectsHashed++
			if matched {
				outcome = "content_verified"
			} else {
				result.DigestMismatches++
				outcome = "digest_mismatch"
			}
		case 2, 4: // 目录与符号链接的恢复信息在清单中，不要求普通文件对象。
		default:
			result.UnsupportedRecords++
			outcome = "unsupported_record"
		}
		return nil
	}
	report("manifest", "Manifest.db", "scanning", nil, nil)
	if _, err = scan(); err != nil {
		fail(err)
		return
	}
	if result.UnsupportedRecords > 0 {
		result.State, result.Reason = "unavailable", "unsupported_records"
	} else {
		result.ManifestComplete = true
	}
	if result.InvalidRecords > 0 {
		result.State, result.Reason = "issues", "invalid_records"
	} else if result.MissingObjects > 0 {
		result.State, result.Reason = "issues", "missing_objects"
	} else if result.DigestMismatches > 0 {
		result.State, result.Reason = "issues", "content_mismatch"
	}
	return
}

func validBackupCheckResult(result backupCheckResult) bool {
	if result.SourceRef != "" && !backupCheckSourceRefPattern.MatchString(result.SourceRef) {
		return false
	}
	if previous := result.LastCompleted; previous != nil {
		if previous.LastCompleted != nil || previous.State != "passed" && previous.State != "issues" || !validBackupCheckResult(*previous) {
			return false
		}
	}
	if result.ID != "" && !backupJobIDPattern.MatchString(result.ID) {
		return false
	}
	if result.Kind != "quick" && result.Kind != "manifest" {
		return false
	}
	switch result.State {
	case "running", "passed", "issues", "unavailable":
	default:
		return false
	}
	switch result.Freshness {
	case "current", "stale", "unknown":
	default:
		return false
	}
	switch result.Reason {
	case "", "timeout", "cancelled", "metadata_missing", "metadata_invalid", "resource_limit", "unsafe_source", "read_failed", "unsupported_check", "not_finished", "encrypted_manifest", "unsupported_records", "invalid_records", "missing_objects", "content_mismatch", "password_invalid", "source_changed", "process_restarted", "unknown_source_time":
	default:
		return false
	}
	switch result.Depth {
	case "", "manifest":
	case "content":
		if result.Kind != "manifest" {
			return false
		}
	default:
		return false
	}
	for _, value := range []string{result.SourceKey, result.SourceIdentity, result.SourceFingerprint} {
		if value != "" && !backupCheckDigestPattern.MatchString(value) {
			return false
		}
	}
	for _, n := range []int64{result.SizesChecked, result.SizeMismatches, result.ObjectsHashed, result.DigestMismatches, result.ObjectsWithoutDigest} {
		if n < 0 {
			return false
		}
	}
	return result.RecordsChecked >= 0 && result.ObjectsChecked >= 0 && result.MissingObjects >= 0 && result.InvalidRecords >= 0 && result.UnsupportedRecords >= 0
}
