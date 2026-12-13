package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"iphonebackup/internal/backupstore"
)

type registrationJournalEntry struct {
	Sequence int       `json:"sequence"`
	Time     time.Time `json:"time"`
	Step     string    `json:"step"`
	State    string    `json:"state"`
	From     string    `json:"from,omitempty"`
	To       string    `json:"to,omitempty"`
	Error    string    `json:"error,omitempty"`
}

func (p *registrationPublication) publish(ctx context.Context, ops registrationApplyOps) (retErr error) {
	o := p.options
	if err := p.checkDirectories(); err != nil {
		return err
	}
	for _, image := range p.images {
		if err := image.unchanged(); err != nil {
			return err
		}
	}
	if err := p.fingerprint(ctx); err != nil {
		return err
	}
	if err := registrationProcessesStopped(o.ServiceBinary); err != nil {
		return err
	}
	runID, err := backupstore.NewID()
	if err != nil {
		return err
	}
	prefix := ".history-publish-" + o.WorkID + "-" + runID + "-"
	for _, f := range p.files {
		f.temporary = filepath.Join(filepath.Dir(f.dest), prefix+filepath.Base(f.dest)+".candidate")
		f.retained = filepath.Join(filepath.Dir(f.dest), prefix+filepath.Base(f.dest)+".original")
		for _, path := range []string{f.temporary, f.retained} {
			if err := registrationAbsent(path); err != nil {
				return err
			}
		}
	}
	retainedTX := filepath.Join(o.Store, prefix+"transaction.original.json")
	if err := registrationAbsent(retainedTX); err != nil {
		return err
	}
	object := filepath.Join(o.Store, "objects", o.WorkID)
	if err := registrationAbsent(object); err != nil {
		return err
	}
	journalPath := filepath.Join(o.Output, "apply-"+o.WorkID+".jsonl")
	journal, err := registrationOpen(journalPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, journal.Close()) }()
	sequence := 0
	record := func(step, state, from, to string, cause error) error {
		sequence++
		e := registrationJournalEntry{Sequence: sequence, Time: time.Now().UTC(), Step: step, State: state, From: from, To: to}
		if cause != nil {
			e.Error = cause.Error()
		}
		if err := json.NewEncoder(journal).Encode(e); err != nil {
			return err
		}
		return ops.sync(journal)
	}
	syncDir := func(path string) error {
		f, err := registrationDirectory(path)
		if err != nil {
			return err
		}
		return errors.Join(ops.sync(f), f.Close())
	}
	if err = record("apply", "started", o.Candidate, o.Store, nil); err != nil {
		return err
	}
	if err = syncDir(o.Output); err != nil {
		return err
	}
	step := func(name, from, to string, action func() error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := record(name, "intent", from, to, nil); err != nil {
			return err
		}
		err := ops.step(name + ".before")
		if err == nil {
			err = action()
		}
		if err == nil {
			err = ops.step(name + ".after")
		}
		if err != nil {
			return errors.Join(err, record(name, "failed", from, to, err))
		}
		return record(name, "done", from, to, nil)
	}
	rename := func(name, from, to string) error {
		return step(name, from, to, func() error {
			if err := p.checkDirectories(); err != nil {
				return err
			}
			if err := registrationProcessesStopped(o.ServiceBinary); err != nil {
				return err
			}
			if err := registrationAbsent(to); err != nil {
				return err
			}
			// An error is uncertain even if the syscall actually moved the entry.
			// Never guess, retry this rename, or continue to the generation gate.
			if err := ops.rename(from, to); err != nil {
				return fmt.Errorf("rename outcome uncertain; preserve scene: %w", err)
			}
			if err := syncDir(filepath.Dir(from)); err != nil {
				return err
			}
			if filepath.Dir(from) != filepath.Dir(to) {
				if err := syncDir(filepath.Dir(to)); err != nil {
					return err
				}
			}
			return nil
		})
	}
	// Stage every new small file on its destination filesystem before moving any
	// original metadata. No payload file is copied, replaced, or chmod/chowned.
	staged := map[*registrationPublishFile]registrationImage{}
	for _, file := range p.files {
		f := file
		if err := step("stage-"+f.name, "", f.temporary, func() error {
			if err := p.checkDirectories(); err != nil {
				return err
			}
			if err := f.after.unchanged(); err != nil {
				return err
			}
			out, err := registrationOpen(f.temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, f.mode)
			if err != nil {
				return err
			}
			// Correct only the brand-new inode for umask; never touch originals.
			writeErr := out.Chmod(f.mode)
			if writeErr == nil {
				info, e := out.Stat()
				writeErr = e
				if e == nil && !registrationOwnerMode(info, f.owner, f.mode) {
					writeErr = fmt.Errorf("new inode would change owner/group/mode: %w", backupstore.ErrUnsafe)
				}
			}
			if writeErr == nil {
				_, writeErr = out.Write(f.after.data)
			}
			if writeErr == nil {
				writeErr = ops.sync(out)
			}
			if err = errors.Join(writeErr, out.Close()); err != nil {
				return err
			}
			if err = syncDir(filepath.Dir(f.temporary)); err != nil {
				return err
			}
			image, err := registrationRead(f.temporary)
			if err != nil {
				return err
			}
			if !bytes.Equal(image.data, f.after.data) {
				return backupstore.ErrChanged
			}
			staged[f] = image
			return nil
		}); err != nil {
			return err
		}
	}
	// Recheck approved bytes and evidence immediately before the first publish.
	for _, image := range p.images {
		if err := image.unchanged(); err != nil {
			return err
		}
	}
	if err := p.fingerprint(ctx); err != nil {
		return err
	}
	publish := func(f *registrationPublishFile) error {
		if err := f.after.unchanged(); err != nil {
			return err
		}
		if err := staged[f].unchanged(); err != nil {
			return err
		}
		if f.before != nil {
			if err := f.before.unchanged(); err != nil {
				return err
			}
			if err := rename("retain-"+f.name, f.dest, f.retained); err != nil {
				return err
			}
			if err := registrationVerifyRetained(f.retained, *f.before); err != nil {
				return err
			}
		}
		return rename("publish-"+f.name, f.temporary, f.dest)
	}
	// Stop-service configuration first, including its fallback copy.
	if err := publish(p.files[0]); err != nil {
		return err
	}
	if err := publish(p.files[6]); err != nil {
		return err
	}
	if err := p.fingerprint(ctx); err != nil {
		return err
	}
	work := filepath.Join(o.Store, "work", o.WorkID)
	current, err := os.Lstat(work)
	if err != nil {
		return err
	}
	if !os.SameFile(current, p.workInfo) {
		return backupstore.ErrChanged
	}
	if err := rename("move-work", work, object); err != nil {
		return err
	}
	delete(p.directories, work) // Expected path change, lock still pins its inode.
	if err := p.captureDirectory(object); err != nil {
		return err
	}
	for _, index := range []int{1, 2, 3, 4} {
		if err := publish(p.files[index]); err != nil {
			return err
		}
	}
	if err := p.transaction.unchanged(); err != nil {
		return err
	}
	if err := rename("retain-transaction", p.transaction.path, retainedTX); err != nil {
		return err
	}
	// Verify everything already installed, including inode preservation, before
	// opening the final generation gate. This does not call Recover or Commit.
	if err := step("verify-before-generation", "", "", func() error { return p.verifyInstalled(false, retainedTX, object) }); err != nil {
		return err
	}
	if err := publish(p.files[5]); err != nil {
		return err
	}
	if err := step("verify-final", "", "", func() error {
		if err := p.verifyInstalled(true, retainedTX, object); err != nil {
			return err
		}
		for path := range p.directories {
			if err := syncDir(path); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := record("apply", "completed", "", object, nil); err != nil {
		return err
	}
	return nil
}

func (p *registrationPublication) checkDirectories() error {
	for path, before := range p.directories {
		f, err := registrationDirectory(path)
		if err != nil {
			return err
		}
		now, err := f.Stat()
		f.Close()
		if err != nil {
			return err
		}
		if !os.SameFile(before, now) || !registrationOwnerMode(now, before, before.Mode().Perm()) {
			return backupstore.ErrChanged
		}
	}
	return nil
}

func registrationOwnerMode(got, original os.FileInfo, mode os.FileMode) bool {
	a, aok := got.Sys().(*syscall.Stat_t)
	b, bok := original.Sys().(*syscall.Stat_t)
	return aok && bok && a.Uid == b.Uid && a.Gid == b.Gid && got.Mode().Perm() == mode && got.Mode()&^os.ModePerm == original.Mode()&^os.ModePerm
}

func registrationVerifyRetained(path string, before registrationImage) error {
	after, err := registrationRead(path)
	if err != nil {
		return err
	}
	if !os.SameFile(before.info, after.info) || !registrationOwnerMode(after.info, before.info, before.info.Mode().Perm()) || !bytes.Equal(before.data, after.data) || !before.info.ModTime().Equal(after.info.ModTime()) {
		return backupstore.ErrChanged
	}
	return nil
}

func (p *registrationPublication) verifyInstalled(final bool, retainedTX, object string) error {
	if err := p.checkDirectories(); err != nil {
		return err
	}
	for index, f := range p.files {
		if index == 5 && !final {
			if err := f.before.unchanged(); err != nil {
				return err
			}
			continue
		}
		installed, err := registrationRead(f.dest)
		if err != nil {
			return err
		}
		if !bytes.Equal(installed.data, f.after.data) || !registrationOwnerMode(installed.info, f.owner, f.mode) {
			return backupstore.ErrChanged
		}
		if f.before != nil {
			if err := registrationVerifyRetained(f.retained, *f.before); err != nil {
				return err
			}
		}
		if err := registrationAbsent(f.temporary); err != nil {
			return err
		}
	}
	if err := registrationVerifyRetained(retainedTX, p.transaction); err != nil {
		return err
	}
	if err := registrationAbsent(p.transaction.path); err != nil {
		return err
	}
	for _, dir := range []string{filepath.Join(p.options.Store, "transactions"), filepath.Join(p.options.Store, "work")} {
		f, err := registrationDirectory(dir)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err != nil {
			return err
		}
		if len(names) != 0 {
			return backupstore.ErrUncertain
		}
	}
	info, err := os.Lstat(object)
	if err != nil {
		return err
	}
	if !os.SameFile(info, p.workInfo) || !registrationOwnerMode(info, p.workInfo, p.workInfo.Mode().Perm()) {
		return backupstore.ErrChanged
	}
	// Bytes match already validated typed metadata, not merely hashes from plan.
	var cat backupstore.Catalog
	data, err := registrationRead(filepath.Join(p.options.Store, "catalog.json"))
	if err != nil {
		return err
	}
	if err := registrationDecode(data.data, &cat); err != nil {
		return err
	}
	if cat.Validate(p.identity) != nil || cat.Points[p.point.ID] != p.point {
		return backupstore.ErrInvalid
	}
	if final {
		var gen backupGenerations
		data, err := registrationRead(p.files[5].dest)
		if err != nil {
			return err
		}
		if err := registrationDecode(data.data, &gen); err != nil {
			return err
		}
		if validateBackupGenerations(gen, p.identity.UDID) != nil {
			return backupstore.ErrInvalid
		}
	}
	return nil
}
