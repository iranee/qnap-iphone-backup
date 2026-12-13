package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	"iphonebackup/internal/backupstore"
)

// HistoryRegistrationApplyOptions contains only explicit local paths. Candidate
// and Output must be existing directories. Output is for durable JSONL evidence.
// The caller must keep the service stopped for the entire operation; /proc is a
// fail-closed observation, not a service-start interlock.
type HistoryRegistrationApplyOptions struct {
	Configs, Store, WorkID, Check, Candidate, Output, Plistutil, ServiceBinary string
}

// ApplyHistoryRegistration publishes only the narrowly validated initial-work
// repair. No recovery, deletion, rollback, process control or resume is attempted.
func ApplyHistoryRegistration(ctx context.Context, o HistoryRegistrationApplyOptions) error {
	return applyHistoryRegistration(ctx, o, registrationApplyOps{})
}

// Unexported per-call fault hooks: production callers cannot disable checks.
type registrationApplyOps struct {
	rename func(string, string) error
	sync   func(*os.File) error
	step   func(string) error
}

type registrationPublishFile struct {
	name, dest, temporary, retained string
	before                          *registrationImage
	after                           registrationImage
	mode                            os.FileMode
	owner                           os.FileInfo
}

type registrationPublication struct {
	options     HistoryRegistrationApplyOptions
	plan        historyRegistrationPlan
	identity    backupstore.Identity
	point       backupstore.Point
	files       []*registrationPublishFile
	images      []registrationImage
	transaction registrationImage
	workInfo    os.FileInfo
	workLock    *os.File
	store       *backupstore.Store
	directories map[string]os.FileInfo
}

func applyHistoryRegistration(ctx context.Context, o HistoryRegistrationApplyOptions, ops registrationApplyOps) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := registrationApplyPaths(o); err != nil {
		return err
	}
	if err := registrationProcessesStopped(o.ServiceBinary); err != nil {
		return err
	}
	p := &registrationPublication{options: o, directories: map[string]os.FileInfo{}}
	defer func() {
		if p.workLock != nil {
			retErr = errors.Join(retErr, p.workLock.Close())
		}
		if p.store != nil {
			retErr = errors.Join(retErr, p.store.Close())
		}
	}()
	if err := p.validate(ctx); err != nil {
		return fmt.Errorf("apply preflight refused (no automatic resume): %w", err)
	}
	if ops.rename == nil {
		ops.rename = registrationRenameNoReplace
	}
	if ops.sync == nil {
		ops.sync = func(f *os.File) error { return f.Sync() }
	}
	if ops.step == nil {
		ops.step = func(string) error { return nil }
	}
	return p.publish(ctx, ops)
}

func registrationApplyPaths(o HistoryRegistrationApplyOptions) error {
	if !backupstore.ValidID(o.WorkID) {
		return backupstore.ErrInvalid
	}
	for _, path := range []string{o.Configs, o.Store, o.Check, o.Candidate, o.Output, o.Plistutil, o.ServiceBinary} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
			return fmt.Errorf("apply requires explicit canonical absolute paths: %w", backupstore.ErrUnsafe)
		}
	}
	for _, path := range []string{o.Configs, o.Store, o.Candidate, o.Output} {
		f, err := registrationDirectory(path)
		if err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
	}
	roots := []string{o.Configs, o.Store, o.Candidate, o.Output}
	for i, a := range roots {
		for _, b := range roots[i+1:] {
			if a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
				return fmt.Errorf("overlapping apply roots: %w", backupstore.ErrUnsafe)
			}
		}
	}
	for _, path := range []string{o.Plistutil, o.ServiceBinary} {
		f, err := registrationOpen(path, os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		info, e := f.Stat()
		f.Close()
		if e != nil {
			return e
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || stat.Nlink != 1 {
			return backupstore.ErrUnsafe
		}
	}
	return validateHistoryPlistutil(o.Plistutil)
}

func (p *registrationPublication) read(path string, value any) (registrationImage, error) {
	r, err := registrationRead(path)
	if err == nil && value != nil {
		err = registrationDecode(r.data, value)
	}
	if err == nil {
		p.images = append(p.images, r)
	}
	return r, err
}

func (p *registrationPublication) validate(ctx context.Context) error {
	o := p.options
	if _, err := p.read(filepath.Join(o.Candidate, "plan.json"), &p.plan); err != nil {
		return err
	}
	if _, err := p.read(filepath.Join(o.Store, "store.json"), &p.identity); err != nil {
		return err
	}
	i := p.identity
	if p.plan.Schema != 1 || p.plan.Store != o.Store || p.plan.WorkID != o.WorkID || p.plan.UDID != i.UDID || len(p.plan.Files) != 6 || filepath.Base(o.Store) != i.UDID || filepath.Base(filepath.Dir(o.Store)) != "v1" || filepath.Base(filepath.Dir(filepath.Dir(o.Store))) != ".iosbackup-history" {
		return backupstore.ErrInvalid
	}
	if _, err := p.read(filepath.Join(o.Store, "lock"), nil); err != nil {
		return err
	}
	var err error
	p.store, err = backupstore.Open(o.Store, i.UDID, i.ID)
	if err != nil {
		return err
	}
	var tx struct {
		Schema  int    `json:"schema"`
		ID      string `json:"id"`
		StoreID string `json:"store_id"`
		JobID   string `json:"job_id"`
		Phase   string `json:"phase"`
	}
	p.transaction, err = p.read(filepath.Join(o.Store, "transactions", o.WorkID+".json"), &tx)
	if err != nil {
		return err
	}
	if tx.Schema != 1 || tx.ID != o.WorkID || tx.StoreID != i.ID || tx.Phase != "work" || !backupJobIDPattern.MatchString(tx.JobID) || tx.JobID != p.plan.JobID || registrationSHA(p.transaction.data) != p.plan.TransactionSHA256 {
		return backupstore.ErrChanged
	}
	originalTX, err := p.read(filepath.Join(o.Candidate, "transaction.original.json"), nil)
	if err != nil {
		return err
	}
	if !bytes.Equal(originalTX.data, p.transaction.data) {
		return backupstore.ErrChanged
	}
	names := []string{"backup_configs.json", "descriptor.json", "catalog.json", "history-stores.json", "summary.json", "generation.json"}
	paths := []string{filepath.Join(o.Configs, "backup_configs.json"), filepath.Join(o.Store, "descriptors", o.WorkID+".json"), filepath.Join(o.Store, "catalog.json"), filepath.Join(o.Configs, "history-stores.json"), filepath.Join(o.Configs, "backup-jobs", "v1", tx.JobID+".summary.json"), filepath.Join(o.Configs, "backup-generations", "v1", i.UDID+".json")}
	allowed := map[string]bool{"plan.json": true, "transaction.original.json": true}
	entries := map[string]historyRegistrationFile{}
	for _, e := range p.plan.Files {
		if _, exists := entries[e.Name]; exists {
			return backupstore.ErrInvalid
		}
		entries[e.Name] = e
	}
	for n, name := range names {
		e, ok := entries[name]
		if !ok || e.Source != paths[n] {
			return fmt.Errorf("plan source outside fixed whitelist: %w", backupstore.ErrUnsafe)
		}
		f := &registrationPublishFile{name: name, dest: paths[n], mode: os.FileMode(e.Mode)}
		if e.Mode&^uint32(0777) != 0 {
			return backupstore.ErrUnsafe
		}
		f.after, err = p.read(filepath.Join(o.Candidate, name), nil)
		if err != nil {
			return err
		}
		allowed[name] = true
		if registrationSHA(f.after.data) != e.AfterSHA256 || f.after.info.Mode().Perm() != f.mode {
			return backupstore.ErrChanged
		}
		if name == "descriptor.json" {
			if e.BeforeSHA256 != "" || e.Mode != 0600 {
				return backupstore.ErrInvalid
			}
			if err := registrationAbsent(f.dest); err != nil {
				return err
			}
		} else {
			before, err := p.read(f.dest, nil)
			if err != nil {
				return err
			}
			original, err := p.read(filepath.Join(o.Candidate, name+".original"), nil)
			if err != nil {
				return err
			}
			allowed[name+".original"] = true
			if registrationSHA(before.data) != e.BeforeSHA256 || !bytes.Equal(original.data, before.data) || before.info.Mode().Perm() != f.mode || original.info.Mode().Perm() != f.mode {
				return backupstore.ErrChanged
			}
			f.before, f.owner = &before, before.info
		}
		p.files = append(p.files, f)
	}
	d, err := registrationDirectory(o.Candidate)
	if err != nil {
		return err
	}
	list, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return err
	}
	if len(list) != len(allowed) {
		return fmt.Errorf("unexpected candidate entries: %w", backupstore.ErrUnsafe)
	}
	for _, name := range list {
		if !allowed[name] {
			return backupstore.ErrUnsafe
		}
	}
	p.files[1].owner = p.files[2].owner
	last, err := p.read(paths[0]+".last-good", nil)
	if err != nil {
		return err
	}
	if !bytes.Equal(last.data, p.files[0].before.data) {
		return fmt.Errorf("last-good differs from plan original config: %w", backupstore.ErrChanged)
	}
	p.files = append(p.files, &registrationPublishFile{name: "last-good", dest: last.path, before: &last, after: p.files[0].after, mode: last.info.Mode().Perm(), owner: last.info})
	if err := p.validateValues(ctx); err != nil {
		return err
	}
	parent := filepath.Join(o.Store, "work", o.WorkID)
	p.workInfo, err = os.Lstat(parent)
	if err != nil {
		return err
	}
	inspected, lock, err := p.store.InspectRetainedWorkHeld(ctx, o.WorkID, p.point)
	if err != nil {
		return err
	}
	p.workLock = lock
	inspected.CommittedAt = p.point.CommittedAt // The sole allowed inspection-time difference.
	if inspected != p.point {
		return fmt.Errorf("descriptor/bytes differ from retained work: %w", backupstore.ErrChanged)
	}
	lockedInfo, err := lock.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(p.workInfo, lockedInfo) {
		return backupstore.ErrChanged
	}
	if err := p.fingerprint(ctx); err != nil {
		return err
	}
	for _, f := range p.files {
		if err := p.captureDirectory(filepath.Dir(f.dest)); err != nil {
			return err
		}
	}
	for _, dir := range []string{o.Store, filepath.Join(o.Store, "work"), filepath.Join(o.Store, "objects"), filepath.Join(o.Store, "transactions"), parent, o.Candidate, o.Output} {
		if err := p.captureDirectory(dir); err != nil {
			return err
		}
	}
	// Any earlier attempt, even with another output directory, blocks a retry.
	prefix := ".history-publish-" + o.WorkID + "-"
	for dir := range p.directories {
		f, err := registrationDirectory(dir)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err != nil {
			return err
		}
		for _, n := range names {
			if strings.HasPrefix(n, prefix) {
				return fmt.Errorf("partial/prior apply retained at %s; manual diagnosis required: %w", dir, backupstore.ErrConflict)
			}
		}
	}
	return registrationAbsent(filepath.Join(o.Output, "apply-"+o.WorkID+".jsonl"))
}

func (p *registrationPublication) validateValues(ctx context.Context) error {
	i, o := p.identity, p.options
	var cfg, cfgAfter backupConfigEnvelope
	var cat, catAfter backupstore.Catalog
	var locs, locsAfter historyLocations
	var sum, sumAfter backupJobSummary
	var gen, genAfter backupGenerations
	before := []any{&cfg, nil, &cat, &locs, &sum, &gen}
	after := []any{&cfgAfter, &p.point, &catAfter, &locsAfter, &sumAfter, &genAfter}
	for n := 0; n < 6; n++ {
		if before[n] != nil {
			if err := registrationDecode(p.files[n].before.data, before[n]); err != nil {
				return err
			}
		}
		if err := registrationDecode(p.files[n].after.data, after[n]); err != nil {
			return err
		}
	}
	if cat.Validate(i) != nil || cat.Revision != 1 || len(cat.Points) != 0 || len(cat.Baselines) != 0 {
		return backupstore.ErrConflict
	}
	st, ok := locs.Devices[i.UDID]
	if !ok || locs.Schema != 1 || len(locs.Stores) != 1 || len(locs.Devices) != 1 || locs.Stores[0] != (historyLocation{ID: i.ID, UDID: i.UDID, Path: o.Store}) || st.StoreID != i.ID || st.Phase != "active" || !st.MigrationDone || st.LatestPoint != "" || st.LatestStore != "" || st.WritableID != "" || st.WritableStore != "" || st.RetiredWork != "" || st.RetiredStore != "" || st.MigratingWork != "" || st.MigratingStore != "" || st.PointDeletion != nil || st.CurrentDeleted || st.CurrentReset || st.TransitionSource != "" || st.Count < 1 || st.Count > 365 || !backupstore.ValidID(st.EpochID) || filepath.Join(st.Root, ".iosbackup-history", "v1", i.UDID) != o.Store {
		return backupstore.ErrConflict
	}
	c, exists := cfg.Configs[i.UDID]
	if cfg.SchemaVersion != 1 || len(cfg.Configs) != 2 || !exists || c.UDID != i.UDID || c.BackupDirectory != st.Root || !c.History.Enabled {
		return backupstore.ErrInvalid
	}
	for id, c := range cfg.Configs {
		if !udidPattern.MatchString(id) || c.UDID != id {
			return backupstore.ErrInvalid
		}
		c.AutoBackupEnabled = false
		cfg.Configs[id] = c
	}
	if !reflect.DeepEqual(cfg, cfgAfter) {
		return fmt.Errorf("config changes exceed AutoBackupEnabled: %w", backupstore.ErrInvalid)
	}
	g := gen.Generations[gen.Current]
	if g.Kind != "unencrypted" || g.KeybagDigest == "" || g.CredentialRef != "" || g.CredentialVerified || gen.Pending != nil || len(gen.Unresolved) != 0 {
		return backupstore.ErrConflict
	}
	src, err := locateBackupIndexSourceAt(ctx, i.UDID, filepath.Join(o.Store, "work", o.WorkID))
	if err != nil {
		return err
	}
	root, err := openBackupIndexRoot(src)
	if err != nil {
		return err
	}
	manifest, err := historyInspectPlistLimit.readPlist(ctx, root, "Manifest.plist", func(ctx context.Context, data []byte) ([]byte, error) {
		return historyInspectPlistLimit.convertBackupBinaryPlistCommand(ctx, o.Plistutil, data)
	})
	root.Close()
	if err != nil {
		return err
	}
	encrypted, valid := manifest["IsEncrypted"].(bool)
	if !valid || encrypted || historyKeybagDigest(manifest) != g.KeybagDigest {
		return backupstore.ErrChanged
	}
	g.KeybagDigest = ""
	gen.Generations[gen.Current] = g
	if validateBackupGenerations(gen, i.UDID) != nil || validateBackupGenerations(genAfter, i.UDID) != nil || !reflect.DeepEqual(gen, genAfter) {
		return backupstore.ErrInvalid
	}
	var evidence historyInspectionResult
	if _, err := p.read(o.Check, &evidence); err != nil {
		return err
	}
	check := evidence.Result
	fingerprint, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		return err
	}
	if evidence.Event != "completed" || evidence.Integrity != "passed" || !validBackupCheckResult(check) || check.State != "passed" || check.Kind != "manifest" || !check.MetadataComplete || !check.ManifestComplete || check.Freshness != "current" || check.RecordsChecked == 0 || check.SourceKey != src.Key || check.SourceIdentity != src.Identity || check.SourceFingerprint != fingerprint || fingerprint != p.plan.SourceFingerprint || check.MissingObjects != 0 || check.InvalidRecords != 0 || check.UnsupportedRecords != 0 || check.CompletedAt.IsZero() || check.CompletedAt.After(time.Now().Add(time.Minute)) {
		return backupstore.ErrChanged
	}
	if !validBackupJobSummary(sum) || sum.ID != p.plan.JobID || sum.UDID != i.UDID || sum.ExecutionState != "succeeded" || sum.State != "succeeded" || sum.HistoryState != "failed" || sum.HistoryPhase != "commit" || sum.HistoryCommitted || sum.PointID != "" || sum.ExecutionCompletedAt.IsZero() || sum.Check == nil || sum.Check.State != "passed" || !sum.Check.MetadataComplete || check.CompletedAt.Before(sum.ExecutionCompletedAt) {
		return backupstore.ErrConflict
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return err
	}
	expected := backupstore.Point{ID: o.WorkID, StoreID: i.ID, UDID: i.UDID, JobID: sum.ID, Generation: g, EpochID: st.EpochID, CompletedAt: sum.ExecutionCompletedAt.UTC(), CommittedAt: p.point.CommittedAt, Day: sum.ExecutionCompletedAt.In(zone).Format("2006-01-02"), Timezone: zone.String(), State: "normal", Check: historyCheckEvidence(check), Bytes: p.point.Bytes, BytesKnown: true}
	expected.Generation.CreatedAt = expected.Generation.CreatedAt.UTC()
	expected.Check.CheckedAt = expected.Check.CheckedAt.UTC()
	if expected != p.point || p.point.Validate(i) != nil || p.point.CommittedAt.After(time.Now().Add(time.Minute)) {
		return backupstore.ErrInvalid
	}
	cat.Revision++
	cat.Points[p.point.ID] = p.point
	cat.Baselines[g.ID] = p.point.ID
	if catAfter.Validate(i) != nil || !reflect.DeepEqual(cat, catAfter) {
		return backupstore.ErrInvalid
	}
	st.LatestPoint, st.LatestStore = p.point.ID, p.point.StoreID
	locs.Devices[i.UDID] = st
	if !reflect.DeepEqual(locs, locsAfter) {
		return backupstore.ErrInvalid
	}
	sum.PointLinkVersion, sum.PointID, sum.HistoryCommitted = backupJobPointLinkVersion, p.point.ID, true
	sum.HistoryState, sum.HistoryPhase = "saved", "completed"
	check.ID, check.SourceRef, check.Freshness = sum.ID, "point:"+p.point.ID, "unknown"
	check.SourceKey, check.SourceIdentity, check.SourceFingerprint = "", "", ""
	sum.Check = &check
	sum.Revision++
	if !validBackupJobSummary(sumAfter) || !reflect.DeepEqual(sum, sumAfter) {
		return backupstore.ErrInvalid
	}
	return nil
}

func (p *registrationPublication) fingerprint(ctx context.Context) error {
	src, err := locateBackupIndexSourceAt(ctx, p.identity.UDID, filepath.Join(p.options.Store, "work", p.options.WorkID))
	if err != nil {
		return err
	}
	fp, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		return err
	}
	if fp != p.plan.SourceFingerprint {
		return backupstore.ErrChanged
	}
	return nil
}

func (p *registrationPublication) captureDirectory(path string) error {
	f, err := registrationDirectory(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err == nil {
		p.directories[path] = info
	}
	return err
}

// Check comm/argv tool names before inspecting executable names and inodes.
func registrationProcessesStopped(service string) error {
	f, err := registrationOpen(service, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	f.Close()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	proc := registrationProcessFiles{os.ReadFile, os.Readlink, os.Stat}
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil || pid == os.Getpid() {
			continue
		}
		e = registrationProcessStopped(filepath.Join("/proc", entry.Name()), service, info, os.Geteuid(), proc)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return fmt.Errorf("cannot establish stopped state for pid %d: %w", pid, e)
		}
	}
	return nil
}

type registrationProcessFiles struct {
	readFile func(string) ([]byte, error)
	readlink func(string) (string, error)
	stat     func(string) (os.FileInfo, error)
}

func registrationProcessStopped(base, service string, info os.FileInfo, uid int, proc registrationProcessFiles) error {
	args, err := proc.readFile(filepath.Join(base, "cmdline"))
	if err != nil {
		return err
	}
	comm, err := proc.readFile(filepath.Join(base, "comm"))
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(string(comm), "\n")
	shortService := filepath.Base(service)
	if len(shortService) > 15 {
		shortService = shortService[:15]
	}
	if registrationBlockedProcess(name, service) || strings.EqualFold(name, shortService) {
		return backupstore.ErrBusy
	}
	for _, arg := range bytes.Split(args, []byte{0}) {
		if registrationBlockedProcess(string(arg), service) {
			return backupstore.ErrBusy
		}
	}
	if len(args) == 0 {
		return nil // Kernel threads and zombies cannot write.
	}
	exe, err := proc.readlink(filepath.Join(base, "exe"))
	if err == nil {
		if registrationBlockedProcess(strings.TrimSuffix(exe, " (deleted)"), service) {
			return backupstore.ErrBusy
		}
		var live os.FileInfo
		live, err = proc.stat(filepath.Join(base, "exe"))
		if err == nil {
			if os.SameFile(info, live) {
				return backupstore.ErrBusy
			}
			return nil
		}
	}
	if !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
		return err
	}
	status, statusErr := proc.readFile(filepath.Join(base, "status"))
	if statusErr != nil {
		return statusErr
	}
	for _, line := range strings.Split(string(status), "\n") {
		if !strings.HasPrefix(line, "Uid:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 5 {
			return backupstore.ErrInvalid
		}
		sameUser := false
		for _, field := range fields[1:] {
			id, parseErr := strconv.ParseUint(field, 10, 32)
			if parseErr != nil {
				return parseErr
			}
			sameUser = sameUser || id == uint64(uid)
		}
		if sameUser {
			ancestor, checkErr := registrationSSHSessionAncestor(base, name, args, proc.readFile)
			if checkErr != nil {
				return checkErr
			}
			if !ancestor {
				return err
			}
		}
		// Unreadable exe links leave comm/argv checks, not global inode visibility.
		return nil
	}
	return backupstore.ErrInvalid
}

func registrationSSHSessionAncestor(base, name string, args []byte, readFile func(string) ([]byte, error)) (bool, error) {
	argv := bytes.Split(bytes.TrimRight(args, "\x00"), []byte{0})
	if name != "sshd" || len(argv) != 1 || !strings.HasPrefix(string(argv[0]), "sshd: ") || !strings.HasSuffix(string(argv[0]), "@notty") {
		return false, nil
	}
	target, err := strconv.Atoi(filepath.Base(base))
	if err != nil {
		return false, err
	}
	seen := map[int]bool{}
	for pid := os.Getppid(); pid > 1; {
		if pid == target {
			return true, nil
		}
		if seen[pid] || len(seen) >= 64 {
			return false, backupstore.ErrInvalid
		}
		seen[pid] = true
		data, err := readFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
		if err != nil {
			return false, err
		}
		parent := -1
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "PPid:") {
				parent, err = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "PPid:")))
				if err != nil {
					return false, err
				}
				break
			}
		}
		if parent < 0 {
			return false, backupstore.ErrInvalid
		}
		pid = parent
	}
	return false, nil
}

func registrationBlockedProcess(arg, service string) bool {
	if strings.ContainsAny(arg, "\n\r\t ") {
		return false
	}
	name := strings.ToLower(filepath.Base(arg))
	return name == strings.ToLower(filepath.Base(service)) || name == "iphonebackup" || name == "idevicebackup" || name == "idevicebackup2" || name == "idevicerestore" || name == "backup" || name == "restore" || strings.HasPrefix(name, "history-")
}
