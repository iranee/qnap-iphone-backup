//go:build linux

package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"iphonebackup/internal/backupstore"
)

// The caller owns configPersistMu, the affected store locks, target exclusion,
// uncertain-state admission blocking, and memory publication. This primitive
// knows no source paths: source/target overlap MUST be checked by the caller.
// It never copies credentials, deletes remnants, or repairs a third-party image.
var errBackupTransferCommitUncertain = errors.New("backup transfer commit uncertain")

const (
	transferJournalMetadataLimit = 8 << 20 // Each complete before/after image.
	transferJournalPlanLimit     = 96 << 20
	transferJournalTargetLimit   = 1024
	transferJournalCountLimit    = 4096
)

type transferJournalIdentity struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

type transferJournalImage struct {
	Exists bool   `json:"exists"`
	Data   []byte `json:"data"`
}

type transferJournalReplacement struct {
	Name   string               `json:"name"`
	Before transferJournalImage `json:"before"`
	After  transferJournalImage `json:"after"`
}

type transferJournalTarget struct {
	Path     string                  `json:"path"`
	Identity transferJournalIdentity `json:"identity"`
	Digest   string                  `json:"digest"`
	// Linked 目标以硬链接建立时，Digest 是不读内容的元数据指纹。
	Linked bool `json:"linked,omitempty"`
}

type transferJournalPlan struct {
	Schema          int                          `json:"schema"`
	ID              string                       `json:"id"`
	UDID            string                       `json:"udid"`
	ConfigsRoot     string                       `json:"configsRoot"`
	ConfigFile      string                       `json:"configFile"`
	RootIdentity    transferJournalIdentity      `json:"rootIdentity"`
	JournalIdentity transferJournalIdentity      `json:"journalIdentity"`
	Targets         []transferJournalTarget      `json:"targets"`
	Replacements    []transferJournalReplacement `json:"replacements"`
}

type backupTransferJournal struct {
	root, configFile, id, hash string
	// Per-instance fault seam: before and after real filesystem boundaries.
	// Production callers leave this nil. No package-global fault state.
	step      func(string) error
	attempted bool // Sticky for this handle, including failed O_EXCL attempts.
}

type transferJournalIO struct{ step func(string) error }

func (x transferJournalIO) run(name string, fn func() error) error {
	if x.step != nil {
		if err := x.step(name + ":before"); err != nil {
			return fmt.Errorf("%s before: %w", name, err)
		}
	}
	if err := fn(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if x.step != nil {
		if err := x.step(name + ":after"); err != nil {
			return fmt.Errorf("%s after: %w", name, err)
		}
	}
	return nil
}

func transferJournalUncertain(err error) error {
	return errors.Join(errBackupTransferCommitUncertain, err)
}

func transferJournalID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func transferJournalHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}

func transferJournalPaths(root, configFile string) (string, error) {
	if !transferJournalAbsolute(root) || root == "/" {
		return "", errors.New("invalid configs root")
	}
	if filepath.Base(configFile) == configFile {
		configFile = filepath.Join(root, configFile)
	}
	if !transferJournalAbsolute(configFile) || filepath.Dir(configFile) != root {
		return "", errors.New("config file must be directly inside configs root")
	}
	name := filepath.Base(configFile)
	if name == "history-stores.json" || name == "backup-generations" || name == "backup-transfers" || strings.HasSuffix(name, ".last-good") {
		return "", errors.New("config file collides with journal metadata names")
	}
	return configFile, nil
}

func transferJournalAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && len(path) <= 32<<10 && !strings.ContainsAny(path, "\\\x00")
}

func transferJournalOrder(configFile, udid string) []string {
	return []string{"backup-generations/v1/" + udid + ".json", "history-stores.json", filepath.Base(configFile), filepath.Base(configFile) + ".last-good"}
}

func transferJournalStat(f *os.File) (transferJournalIdentity, error) {
	s, err := f.Stat()
	if err != nil {
		return transferJournalIdentity{}, err
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !ok || !s.IsDir() {
		return transferJournalIdentity{}, errors.New("not a local directory")
	}
	return transferJournalIdentity{Device: uint64(st.Dev), Inode: st.Ino}, nil
}

// All components are opened relative to pinned descriptors, never following
// symlinks. O_NONBLOCK prevents a substituted FIFO from blocking a read.
func transferJournalOpenAt(parent *os.File, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := syscall.Openat(int(parent.Fd()), name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func transferJournalDirectory(path string) (*os.File, error) {
	if !transferJournalAbsolute(path) {
		return nil, errors.New("noncanonical directory")
	}
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	root := os.NewFile(uintptr(fd), "/")
	if path == "/" {
		return root, nil
	}
	defer root.Close()
	return (transferJournalIO{}).directoryAt(root, strings.TrimPrefix(path, "/"), false)
}

func (x transferJournalIO) directoryAt(parent *os.File, relative string, create bool) (*os.File, error) {
	current, err := transferJournalOpenAt(parent, ".", syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	if relative == "." || relative == "" {
		return current, nil
	}
	for _, part := range strings.Split(relative, "/") {
		if part == "" || part == "." || part == ".." {
			current.Close()
			return nil, errors.New("invalid relative directory")
		}
		next, e := transferJournalOpenAt(current, part, syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
		if errors.Is(e, syscall.ENOENT) && create {
			e = x.run("mkdir:"+part, func() error { return syscall.Mkdirat(int(current.Fd()), part, 0755) })
			if e == nil {
				next, e = transferJournalOpenAt(current, part, syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
			}
		}
		if e == nil && create {
			// Sync existing parents too: they may be leftovers from a failed mkdir.
			e = x.run("sync-dir:"+part, next.Sync)
			if e == nil {
				e = x.run("sync-parent:"+part, current.Sync)
			}
		}
		current.Close()
		if e != nil {
			if next != nil {
				next.Close()
			}
			return nil, e
		}
		current = next
	}
	return current, nil
}

func transferJournalSameDirectory(path string, pinned *os.File) error {
	actual, err := transferJournalDirectory(path)
	if err != nil {
		return err
	}
	defer actual.Close()
	a, err := transferJournalStat(actual)
	if err != nil {
		return err
	}
	b, err := transferJournalStat(pinned)
	if err != nil {
		return err
	}
	if a != b {
		return errors.New("directory identity changed")
	}
	return nil
}

func transferJournalRegular(f *os.File, limit int64) (os.FileInfo, error) {
	s, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !ok || !s.Mode().IsRegular() || s.Mode() != s.Mode().Perm() || st.Nlink != 1 || s.Size() > limit {
		return nil, errors.New("linked, special, or oversized journal file")
	}
	return s, nil
}

func transferJournalReadAt(parent *os.File, name string, limit int64) (image transferJournalImage, retErr error) {
	f, err := transferJournalOpenAt(parent, name, syscall.O_RDONLY, 0)
	if errors.Is(err, syscall.ENOENT) {
		return image, nil
	}
	if err != nil {
		return image, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	before, err := transferJournalRegular(f, limit)
	if err != nil {
		return image, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return image, err
	}
	after, err := transferJournalRegular(f, limit)
	if err != nil {
		return image, err
	}
	a, b := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
	if int64(len(data)) != before.Size() || before.Size() != after.Size() || a.Mtim != b.Mtim || a.Ctim != b.Ctim || before.Mode() != after.Mode() {
		return image, errors.New("file changed while reading")
	}
	return transferJournalImage{Exists: true, Data: data}, nil
}

func transferJournalReadMetadata(root *os.File, name string) (transferJournalImage, error) {
	parent, err := (transferJournalIO{}).directoryAt(root, filepath.Dir(name), false)
	if errors.Is(err, syscall.ENOENT) {
		return transferJournalImage{}, nil
	}
	if err != nil {
		return transferJournalImage{}, err
	}
	defer parent.Close()
	return transferJournalReadAt(parent, filepath.Base(name), transferJournalMetadataLimit)
}

func transferJournalEqual(a, b transferJournalImage) bool {
	return a.Exists == b.Exists && bytes.Equal(a.Data, b.Data)
}

func (x transferJournalIO) newFile(parent *os.File, name, label string, data []byte) (retErr error) {
	var f *os.File
	err := x.run("create:"+label, func() (e error) {
		f, e = transferJournalOpenAt(parent, name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL, 0755)
		return e
	})
	if f != nil {
		defer func() { retErr = errors.Join(retErr, f.Close()) }()
	}
	if err != nil {
		return err
	}
	if err = x.run("write:"+label, func() error {
		n, e := f.Write(data)
		if e == nil && n != len(data) {
			e = io.ErrShortWrite
		}
		return e
	}); err != nil {
		return err
	}
	return x.run("sync-file:"+label, f.Sync)
}

func transferJournalMarshal(p *transferJournalPlan) ([]byte, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func transferJournalHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func transferJournalTargetSnapshot(ctx context.Context, root string, rootID transferJournalIdentity, path string, linked bool) (transferJournalTarget, error) {
	t := transferJournalTarget{Path: path, Linked: linked}
	if !transferJournalAbsolute(path) || path == "/" || path == root || strings.HasPrefix(path, root+"/") || strings.HasPrefix(root, path+"/") {
		return t, errors.New("target overlaps configs root or is noncanonical")
	}
	dir, err := transferJournalDirectory(path)
	if err != nil {
		return t, err
	}
	defer dir.Close()
	t.Identity, err = transferJournalStat(dir)
	if err != nil {
		return t, err
	}
	// Reject aliases of ConfigsRoot in the entire target ancestry as well.
	for ancestor := path; ; ancestor = filepath.Dir(ancestor) {
		d, e := transferJournalDirectory(ancestor)
		if e != nil {
			return t, e
		}
		id, e := transferJournalStat(d)
		d.Close()
		if e != nil {
			return t, e
		}
		if id == rootID {
			return t, errors.New("target aliases configs root")
		}
		if ancestor == "/" {
			break
		}
	}
	if linked {
		sum, err := backupstore.LinkTreeDigest(ctx, path)
		if err != nil {
			return t, err
		}
		t.Digest = hex.EncodeToString(sum[:])
		return t, transferJournalSameDirectory(path, dir)
	}
	files, err := backupstore.ContentManifest(ctx, path)
	if err != nil {
		return t, err
	}
	// Streaming canonical JSON records avoid a second full manifest allocation.
	// ContentManifest supplies a bounded, path-sorted, complete SHA256 inventory
	// with its documented root-level derived-artifact exclusions.
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return t, err
		}
		if err := encoder.Encode(file); err != nil {
			return t, err
		}
	}
	t.Digest = hex.EncodeToString(h.Sum(nil))
	return t, transferJournalSameDirectory(path, dir)
}

func prepareBackupTransferJournal(ctx context.Context, configsRoot, configFile, udid string, replacements map[string][]byte, targets []string) (*backupTransferJournal, error) {
	return prepareBackupTransferJournalWithStep(ctx, configsRoot, configFile, udid, replacements, targets, nil)
}

func prepareBackupTransferJournalWithStep(ctx context.Context, configsRoot, configFile, udid string, replacements map[string][]byte, targets []string, step func(string) error) (*backupTransferJournal, error) {
	return prepareBackupTransferJournalMode(ctx, configsRoot, configFile, udid, replacements, targets, false, step)
}

func prepareBackupTransferJournalMode(ctx context.Context, configsRoot, configFile, udid string, replacements map[string][]byte, targets []string, linked bool, step func(string) error) (*backupTransferJournal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	configFile, err := transferJournalPaths(configsRoot, configFile)
	if err != nil {
		return nil, err
	}
	if !udidPattern.MatchString(udid) || len(replacements) == 0 || len(replacements) > 4 || len(targets) == 0 || len(targets) > transferJournalTargetLimit {
		return nil, errors.New("invalid journal inputs")
	}
	root, err := transferJournalDirectory(configsRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	p := &transferJournalPlan{Schema: 1, UDID: udid, ConfigsRoot: configsRoot, ConfigFile: configFile}
	p.RootIdentity, err = transferJournalStat(root)
	if err != nil {
		return nil, err
	}
	for _, name := range transferJournalOrder(configFile, udid) {
		data, ok := replacements[name]
		if !ok {
			continue
		}
		if len(data) > transferJournalMetadataLimit {
			return nil, errors.New("replacement exceeds limit")
		}
		before, err := transferJournalReadMetadata(root, name)
		if err != nil {
			return nil, err
		}
		p.Replacements = append(p.Replacements, transferJournalReplacement{Name: name, Before: before, After: transferJournalImage{Exists: true, Data: append([]byte{}, data...)}})
	}
	if len(p.Replacements) != len(replacements) {
		return nil, errors.New("unknown or noncanonical replacement name")
	}
	for _, path := range targets { // Preserve caller order, reject aliases below.
		t, err := transferJournalTargetSnapshot(ctx, configsRoot, p.RootIdentity, path, linked)
		if err != nil {
			return nil, err
		}
		for _, previous := range p.Targets {
			if previous.Identity == t.Identity || previous.Path == t.Path || strings.HasPrefix(t.Path, previous.Path+"/") || strings.HasPrefix(previous.Path, t.Path+"/") {
				return nil, errors.New("duplicate, aliased, or overlapping targets")
			}
		}
		p.Targets = append(p.Targets, t)
	}
	p.ID, err = transferJournalID()
	if err != nil {
		return nil, err
	}
	x := transferJournalIO{step: step}
	base, err := x.directoryAt(root, "backup-transfers/v1", true)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	// Unlike parent directories, the randomly named transaction must be new.
	if err = x.run("mkdir:journal", func() error { return syscall.Mkdirat(int(base.Fd()), p.ID, 0755) }); err != nil {
		return nil, err
	}
	dir, err := x.directoryAt(base, p.ID, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	p.JournalIdentity, err = transferJournalStat(dir)
	if err != nil {
		return nil, err
	}
	data, err := transferJournalMarshal(p)
	if err != nil || len(data) > transferJournalPlanLimit {
		return nil, errors.Join(errors.New("cannot encode bounded plan"), err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = x.newFile(dir, "plan.json", "plan", data); err != nil {
		return nil, err
	}
	j := &backupTransferJournal{root: configsRoot, configFile: configFile, id: p.ID, hash: transferJournalHash(data), step: step}
	if err = j.syncAncestry(root, dir); err != nil {
		return nil, err
	}
	if err = transferJournalSameDirectory(configsRoot, root); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return j, nil
}

func (j *backupTransferJournal) syncAncestry(root, dir *os.File) error {
	x := transferJournalIO{j.step}
	if err := x.run("sync-dir:journal", dir.Sync); err != nil {
		return err
	}
	for _, path := range []string{"backup-transfers/v1", "backup-transfers", "."} {
		d, err := x.directoryAt(root, path, false)
		if err != nil {
			return err
		}
		err = x.run("sync-ancestor:"+path, d.Sync)
		d.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (j *backupTransferJournal) load(root, dir *os.File) (*transferJournalPlan, error) {
	image, err := transferJournalReadAt(dir, "plan.json", transferJournalPlanLimit)
	if err != nil || !image.Exists {
		return nil, errors.Join(errors.New("missing or unreadable plan"), err)
	}
	hash := transferJournalHash(image.Data)
	if j.hash != "" && j.hash != hash {
		return nil, errors.New("prepared plan hash changed")
	}
	var p transferJournalPlan
	d := json.NewDecoder(bytes.NewReader(image.Data))
	d.DisallowUnknownFields()
	if err = d.Decode(&p); err != nil {
		return nil, err
	}
	canonical, err := transferJournalMarshal(&p)
	// Exact canonical encoding rejects duplicate/case-aliased/missing fields,
	// trailing data, null containers, and noncanonical encodings.
	if err != nil || !bytes.Equal(canonical, image.Data) {
		return nil, errors.New("noncanonical journal plan")
	}
	if p.Schema != 1 || p.ID != j.id || !transferJournalHex(p.ID, 32) || p.ConfigsRoot != j.root || p.ConfigFile != j.configFile || !udidPattern.MatchString(p.UDID) {
		return nil, errors.New("journal plan identity mismatch")
	}
	rootID, err := transferJournalStat(root)
	if err != nil {
		return nil, err
	}
	dirID, err := transferJournalStat(dir)
	if err != nil {
		return nil, err
	}
	if p.RootIdentity != rootID || p.JournalIdentity != dirID {
		return nil, errors.New("journal directory identity mismatch")
	}
	if len(p.Targets) == 0 || len(p.Targets) > transferJournalTargetLimit || len(p.Replacements) == 0 || len(p.Replacements) > 4 {
		return nil, errors.New("journal counts out of bounds")
	}
	for i, t := range p.Targets {
		if !transferJournalAbsolute(t.Path) || t.Path == "/" || t.Path == j.root || strings.HasPrefix(t.Path, j.root+"/") || strings.HasPrefix(j.root, t.Path+"/") || !transferJournalHex(t.Digest, 64) || t.Identity.Inode == 0 {
			return nil, errors.New("invalid target record")
		}
		for _, prior := range p.Targets[:i] {
			if prior.Path == t.Path || prior.Identity == t.Identity || strings.HasPrefix(t.Path, prior.Path+"/") || strings.HasPrefix(prior.Path, t.Path+"/") {
				return nil, errors.New("duplicate or overlapping target record")
			}
		}
	}
	order := transferJournalOrder(j.configFile, p.UDID)
	last := -1
	for _, r := range p.Replacements {
		index := -1
		for i, name := range order {
			if r.Name == name {
				index = i
			}
		}
		if index <= last || !r.After.Exists || r.After.Data == nil || !r.Before.Exists && r.Before.Data != nil || r.Before.Exists && r.Before.Data == nil || len(r.Before.Data) > transferJournalMetadataLimit || len(r.After.Data) > transferJournalMetadataLimit {
			return nil, errors.New("invalid, duplicate, or unordered replacement")
		}
		last = index
	}
	if err := transferJournalSameDirectory(filepath.Join(j.root, "backup-transfers/v1", j.id), dir); err != nil {
		return nil, err
	}
	j.hash = hash
	return &p, nil
}

func (j *backupTransferJournal) marker(name string) []byte {
	return []byte("backup-transfer " + name + " v1 " + j.hash + "\n")
}

func (j *backupTransferJournal) checkMarker(dir *os.File, name string) (bool, error) {
	image, err := transferJournalReadAt(dir, name, 256)
	if err != nil {
		return image.Exists, err
	}
	if image.Exists && !bytes.Equal(image.Data, j.marker(name)) {
		return true, fmt.Errorf("invalid %s marker", name)
	}
	return image.Exists, nil
}

func (j *backupTransferJournal) syncExisting(dir *os.File, name string, limit int64) (retErr error) {
	f, err := transferJournalOpenAt(dir, name, syscall.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	if _, err := transferJournalRegular(f, limit); err != nil {
		return err
	}
	x := transferJournalIO{j.step}
	if err := x.run("sync-existing:"+name, f.Sync); err != nil {
		return err
	}
	return x.run("sync-parent-existing:"+name, dir.Sync)
}

func (j *backupTransferJournal) targets(ctx context.Context, p *transferJournalPlan) error {
	for _, want := range p.Targets {
		got, err := transferJournalTargetSnapshot(ctx, j.root, p.RootIdentity, want.Path, want.Linked)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("target identity/content changed: %s", want.Path)
		}
	}
	return nil
}

func (j *backupTransferJournal) metadata(root *os.File, p *transferJournalPlan, afterOnly bool) error {
	for _, r := range p.Replacements {
		actual, err := transferJournalReadMetadata(root, r.Name)
		if err != nil {
			return err
		}
		if !transferJournalEqual(actual, r.After) && (afterOnly || !transferJournalEqual(actual, r.Before)) {
			return fmt.Errorf("third-party metadata image: %s", r.Name)
		}
	}
	return transferJournalSameDirectory(j.root, root)
}

func (j *backupTransferJournal) Commit(ctx context.Context) (retErr error) {
	defer func() {
		if retErr != nil && j.attempted && !errors.Is(retErr, errBackupTransferCommitUncertain) {
			retErr = transferJournalUncertain(retErr)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := transferJournalDirectory(j.root)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := (transferJournalIO{}).directoryAt(root, "backup-transfers/v1/"+j.id, false)
	if err != nil {
		return err
	}
	defer dir.Close()
	p, err := j.load(root, dir)
	if err != nil {
		// A caller retrying a previously attempted commit must remain blocked.
		return transferJournalUncertain(err)
	}
	committed, err := j.checkMarker(dir, "COMMIT")
	j.attempted = j.attempted || committed
	if err != nil {
		return transferJournalUncertain(err)
	}
	done, err := j.checkMarker(dir, "DONE")
	if err != nil || done && !committed {
		return transferJournalUncertain(errors.Join(errors.New("invalid journal completion"), err))
	}
	if done {
		// Never reinstall an old snapshot after a later legitimate configuration.
		return j.doneSync(dir)
	}
	checkCtx := ctx
	if committed {
		checkCtx = context.WithoutCancel(ctx)
	}
	if err = j.targets(checkCtx, p); err == nil {
		err = j.metadata(root, p, false)
	}
	if err != nil {
		if committed {
			return transferJournalUncertain(err)
		}
		return err
	}
	if !committed {
		if err = ctx.Err(); err != nil {
			return err
		}
		// From before the O_EXCL attempt onward, ALL errors are uncertain, even
		// when the syscall returned an error or only an empty marker remains.
		j.attempted = true
		if err = (transferJournalIO{j.step}).newFile(dir, "COMMIT", "COMMIT", j.marker("COMMIT")); err != nil {
			return transferJournalUncertain(err)
		}
	}
	if err = j.syncExisting(dir, "COMMIT", 256); err == nil {
		err = j.syncAncestry(root, dir)
	}
	if err != nil {
		return transferJournalUncertain(err)
	}
	return j.rollForward(context.WithoutCancel(ctx), root, dir, p)
}

func (j *backupTransferJournal) doneSync(dir *os.File) error {
	if err := j.syncExisting(dir, "DONE", 256); err != nil {
		return transferJournalUncertain(err)
	}
	return nil
}

func (j *backupTransferJournal) replace(root *os.File, r transferJournalReplacement) error {
	x := transferJournalIO{j.step}
	parent, err := x.directoryAt(root, filepath.Dir(r.Name), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	name := filepath.Base(r.Name)
	current, err := transferJournalReadAt(parent, name, transferJournalMetadataLimit)
	if err != nil {
		return err
	}
	if transferJournalEqual(current, r.After) {
		if err = j.syncExisting(parent, name, transferJournalMetadataLimit); err != nil {
			return err
		}
	} else {
		if !transferJournalEqual(current, r.Before) {
			return fmt.Errorf("third-party metadata image: %s", r.Name)
		}
		id, err := transferJournalID()
		if err != nil {
			return err
		}
		temp := ".backup-transfer-" + j.id + "-" + id
		if err = x.newFile(parent, temp, "temp:"+r.Name, r.After.Data); err != nil {
			return err
		}
		// Both operands use this same real parent descriptor, even if an
		// ancestor is renamed. No pathname-based Rename or auth-file copy.
		if err = x.run("rename:"+r.Name, func() error {
			// Recheck at the rename boundary as well as the all-file preflight.
			// The caller's exclusion must span these checks and publication;
			// ordinary filesystems do not offer compare-content-and-rename CAS.
			latest, e := transferJournalReadAt(parent, name, transferJournalMetadataLimit)
			if e != nil {
				return e
			}
			if !transferJournalEqual(latest, r.Before) && !transferJournalEqual(latest, r.After) {
				return fmt.Errorf("metadata changed before rename: %s", r.Name)
			}
			return syscall.Renameat(int(parent.Fd()), temp, int(parent.Fd()), name)
		}); err != nil {
			return err
		}
		if err = x.run("sync-published:"+r.Name, parent.Sync); err != nil {
			return err
		}
	}
	return transferJournalSameDirectory(filepath.Join(j.root, filepath.Dir(r.Name)), parent)
}

func (j *backupTransferJournal) rollForward(ctx context.Context, root, dir *os.File, p *transferJournalPlan) error {
	x := transferJournalIO{j.step}
	err := x.run("publish", func() error {
		if err := transferJournalSameDirectory(filepath.Join(j.root, "backup-transfers/v1", j.id), dir); err != nil {
			return err
		}
		if err := j.targets(ctx, p); err != nil {
			return err
		}
		return j.metadata(root, p, false)
	})
	if err != nil {
		return transferJournalUncertain(err)
	}
	for _, r := range p.Replacements { // generation -> registry -> main -> last-good
		if err := j.replace(root, r); err != nil {
			return transferJournalUncertain(err)
		}
	}
	// Recheck immediately before completion/publication by the caller.
	if err = j.targets(ctx, p); err == nil {
		err = j.metadata(root, p, true)
	}
	if err == nil {
		err = transferJournalSameDirectory(filepath.Join(j.root, "backup-transfers/v1", j.id), dir)
	}
	if err == nil {
		err = x.newFile(dir, "DONE", "DONE", j.marker("DONE"))
	}
	if err == nil {
		err = x.run("sync-parent:DONE", dir.Sync)
	}
	if err != nil {
		return transferJournalUncertain(err)
	}
	return nil
}

// Enumeration is read-only and bounded. No-COMMIT debris (even an unfinished
// plan) is retained and ignored. Validate every entry before any replay writes.
func recoverBackupTransferJournals(ctx context.Context, configsRoot, configFile string) error {
	return recoverBackupTransferJournalsWithStep(ctx, configsRoot, configFile, nil)
}

func recoverBackupTransferJournalsWithStep(ctx context.Context, configsRoot, configFile string, step func(string) error) (retErr error) {
	defer func() {
		if retErr != nil {
			retErr = transferJournalUncertain(retErr)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	configFile, err := transferJournalPaths(configsRoot, configFile)
	if err != nil {
		return err
	}
	root, err := transferJournalDirectory(configsRoot)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	base, err := (transferJournalIO{}).directoryAt(root, "backup-transfers/v1", false)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer base.Close()
	entries, err := base.ReadDir(transferJournalCountLimit + 1)
	if err != nil && err != io.EOF {
		return err
	}
	if len(entries) > transferJournalCountLimit {
		return errors.New("too many transfer journals")
	}
	var pending *backupTransferJournal
	var completed []*backupTransferJournal
	pendingCount := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !transferJournalHex(entry.Name(), 32) || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("invalid transfer journal directory entry")
		}
		j := &backupTransferJournal{root: configsRoot, configFile: configFile, id: entry.Name(), step: step}
		committed, done, e := j.inspect(root, base)
		if e != nil {
			return transferJournalUncertain(e)
		}
		if committed && !done {
			j.attempted = true
			ctx = context.WithoutCancel(ctx)
			pendingCount++
			if pending == nil {
				pending = j
			}
		}
		if done {
			completed = append(completed, j)
		}
	}
	if pendingCount > 1 {
		return transferJournalUncertain(errors.New("multiple unfinished COMMIT journals; replay order is unknown"))
	}
	if pending != nil {
		// Recheck targets and ALL images before even syncing older DONE logs.
		if err := pending.Commit(ctx); err != nil {
			return err
		}
		ctx = context.WithoutCancel(ctx)
	}
	for _, j := range completed {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Visible DONE bytes might survive a failed file/parent Sync. Complete
		// that durability, but NEVER reapply the historical metadata/targets.
		if err := j.finishDone(root); err != nil {
			return transferJournalUncertain(err)
		}
	}
	return nil
}

func (j *backupTransferJournal) finishDone(root *os.File) error {
	dir, err := (transferJournalIO{}).directoryAt(root, "backup-transfers/v1/"+j.id, false)
	if err != nil {
		return err
	}
	defer dir.Close()
	if _, err = j.load(root, dir); err != nil {
		return err
	}
	for _, marker := range []string{"COMMIT", "DONE"} {
		present, err := j.checkMarker(dir, marker)
		if err != nil || !present {
			return errors.Join(errors.New("completed journal marker changed"), err)
		}
	}
	if err = transferJournalSameDirectory(j.root, root); err != nil {
		return err
	}
	if err = transferJournalSameDirectory(filepath.Join(j.root, "backup-transfers/v1", j.id), dir); err != nil {
		return err
	}
	return j.doneSync(dir)
}

func (j *backupTransferJournal) inspect(root, base *os.File) (committed, done bool, retErr error) {
	dir, err := (transferJournalIO{}).directoryAt(base, j.id, false)
	if err != nil {
		return false, false, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(4)
	if err != nil && err != io.EOF {
		return false, false, err
	}
	if len(entries) > 3 {
		return false, false, errors.New("unexpected journal files")
	}
	for _, entry := range entries {
		if entry.Name() != "plan.json" && entry.Name() != "COMMIT" && entry.Name() != "DONE" {
			return false, false, errors.New("unexpected journal file")
		}
		// Even ignored logs may not hide links, devices, or unbounded files.
		f, err := transferJournalOpenAt(dir, entry.Name(), syscall.O_RDONLY, 0)
		if err != nil {
			return false, false, err
		}
		limit := int64(256)
		if entry.Name() == "plan.json" {
			limit = transferJournalPlanLimit
		}
		_, err = transferJournalRegular(f, limit)
		f.Close()
		if err != nil {
			return false, false, err
		}
		committed = committed || entry.Name() == "COMMIT"
	}
	if !committed {
		return false, false, nil
	}
	if _, err = j.load(root, dir); err != nil {
		return true, false, err
	}
	present, err := j.checkMarker(dir, "COMMIT")
	if err != nil || !present {
		return true, false, errors.Join(errors.New("COMMIT disappeared or is invalid"), err)
	}
	done, err = j.checkMarker(dir, "DONE")
	return true, done, err
}
