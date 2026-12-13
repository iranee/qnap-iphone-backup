package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	restoreTaskMaxRecords   = 10000
	restoreTaskMaxFileBytes = 64 << 10
	restoreTaskMaxLineBytes = 8 << 10
)

var (
	restoreTaskIDPattern        = regexp.MustCompile(`^rst-[0-9a-f]{32}$`)
	restoreTaskHashPattern      = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	restoreTaskDeviceIDPattern  = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)
	restoreTaskBackupIDPattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	restoreTaskErrorCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,95}$`)
	errRestoreTaskInvalid       = errors.New("invalid restore task record")
	errRestoreTaskUnsafe        = errors.New("unsafe restore task storage")
	errRestoreTaskCorrupt       = errors.New("corrupt restore task storage")
	errRestoreTaskPersistence   = errors.New("restore task persistence failed")
	errRestoreTaskDuplicate     = errors.New("restore task or confirmation already exists")
	errRestoreTaskLimit         = errors.New("restore task storage limit reached")
	errRestoreTaskTransition    = errors.New("invalid restore task transition")
)

// Deliberately no password, confirmation token, path, or raw tool output fields.
// Persistence is owned by the store: saved on disk, error on uncertain writes.
type restoreTask struct {
	ID               string     `json:"id"`
	DeviceID         string     `json:"deviceId"`
	DeviceName       string     `json:"deviceName"`
	SourceDeviceID   string     `json:"sourceDeviceId"`
	SourceDeviceName string     `json:"sourceDeviceName"`
	BackupID         string     `json:"backupId"`
	Transport        string     `json:"transport"`
	State            string     `json:"state"`
	Phase            string     `json:"phase"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
	ErrorCode        string     `json:"errorCode,omitempty"`
	DoneBytes        int64      `json:"doneBytes"`
	TotalBytes       int64      `json:"totalBytes"`
	DoneFiles        int64      `json:"doneFiles"`
	TotalFiles       int64      `json:"totalFiles"`
	Persistence      string     `json:"persistence"`
}

type restoreTaskRecord struct {
	Task             restoreTask `json:"task"`
	ConfirmationHash string      `json:"confirmationHash"`
}

// 阶段起始时间取自每次落盘的记录，重启后仍可重建；手机报告的进度只放内存，
// 不进任务记录文件，旧版本读同一份记录不受影响。
type restoreTaskStep struct {
	Phase string    `json:"phase"`
	At    time.Time `json:"at"`
}

type restorePhoneProgress struct {
	Percent   float64   `json:"percent"`
	SentBytes int64     `json:"sentBytes"`
	At        time.Time `json:"at"`
}

type restoreTaskView struct {
	restoreTask
	Steps []restoreTaskStep     `json:"steps"`
	Phone *restorePhoneProgress `json:"phone,omitempty"`
}

type restoreTaskDiskState struct {
	info   os.FileInfo
	digest [sha256.Size]byte
}

// One instance owns a dedicated directory. No worker, persistent handles, atomic
// replacement, truncation, removal, pruning, or app.mu dependency. Small appends
// and their fsync run under this independent mutex; callers must not hold app.mu.
type restoreTaskStore struct {
	mu            sync.Mutex
	root          string
	rootInfo      os.FileInfo
	now           func() time.Time
	records       map[string]restoreTaskRecord
	confirmations map[string]string
	disk          map[string]restoreTaskDiskState
	blocked       map[string]bool
	steps         map[string][]restoreTaskStep
	phone         map[string]restorePhoneProgress
	partial       bool
	writeRecord   func(*os.File, []byte) error // Includes Sync; injectable for failure tests.
}

// On corruption, the non-nil store contains only safely decoded prefixes and is
// partial. The error must disable restore submission, even if a caller keeps the
// store for displaying history. Never turn a broken journal into an empty store.
func openRestoreTaskStore(root string, now func() time.Time) (*restoreTaskStore, error) {
	if now == nil {
		now = time.Now
	}
	s := &restoreTaskStore{root: root, now: now, records: make(map[string]restoreTaskRecord), confirmations: make(map[string]string), disk: make(map[string]restoreTaskDiskState), blocked: make(map[string]bool), steps: make(map[string][]restoreTaskStep), phone: make(map[string]restorePhoneProgress), writeRecord: writeRestoreTaskRecord}
	dir, err := openRestoreTaskRoot(root, true)
	if err != nil {
		s.partial = true
		return s, errRestoreTaskUnsafe
	}
	s.rootInfo, err = dir.Stat(".")
	if err == nil {
		err = s.loadUnsafe(dir)
	}
	closeErr := dir.Close()
	if err != nil || closeErr != nil {
		s.partial = true
	}
	// A corrupt suffix may describe an unobserved transition. Do not append over
	// it. All active snapshots still become interrupted in memory, never runnable.
	for id, record := range s.records {
		if restoreTaskTerminal(record.Task.State) {
			continue
		}
		task := record.Task
		at := s.now()
		if at.Before(task.UpdatedAt) {
			at = task.UpdatedAt
		}
		task.State, task.Phase, task.ErrorCode = "interrupted", "finished", "restore_process_restarted"
		task.UpdatedAt, task.FinishedAt, task.Persistence = at, &at, "saved"
		if s.partial || s.persistUnsafe(task, record.ConfirmationHash, false) != nil {
			s.partial, s.blocked[id], task.Persistence = true, true, "error"
		}
		record.Task = cloneRestoreTask(task)
		s.records[id] = record
		s.noteStepUnsafe(task)
	}
	if s.partial {
		return s, errRestoreTaskCorrupt
	}
	return s, nil
}

func (s *restoreTaskStore) add(task restoreTask, confirmationHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	task = cloneRestoreTask(task)
	task.Persistence = "saved"
	if !validRestoreTask(task) || !restoreTaskHashPattern.MatchString(confirmationHash) {
		return errRestoreTaskInvalid
	}
	hash := strings.ToLower(confirmationHash)
	if _, exists := s.records[task.ID]; exists {
		return errRestoreTaskDuplicate
	}
	if _, exists := s.confirmations[hash]; exists {
		return errRestoreTaskDuplicate
	}
	if s.partial {
		return errRestoreTaskPersistence
	}
	if len(s.records) >= restoreTaskMaxRecords {
		return errRestoreTaskLimit
	}
	if err := s.persistUnsafe(task, hash, true); err != nil {
		// A failed fsync may already have written a full or partial initial line.
		// Reserve both keys, retain the evidence, and never let this submission run.
		at := s.now()
		if at.Before(task.UpdatedAt) {
			at = task.UpdatedAt
		}
		task.State, task.Phase, task.ErrorCode = "failed", "finished", "restore_persistence_failed"
		task.UpdatedAt, task.FinishedAt, task.Persistence = at, &at, "error"
		s.records[task.ID] = restoreTaskRecord{cloneRestoreTask(task), hash}
		s.confirmations[hash] = task.ID
		s.partial, s.blocked[task.ID] = true, true
		s.noteStepUnsafe(task)
		return err
	}
	s.records[task.ID] = restoreTaskRecord{task, hash}
	s.confirmations[hash] = task.ID
	s.noteStepUnsafe(task)
	return nil
}

func (s *restoreTaskStore) update(task restoreTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[task.ID]
	if !exists {
		return errRestoreTaskInvalid
	}
	task = cloneRestoreTask(task)
	task.Persistence = "saved"
	if task.DoneBytes < 0 || task.TotalBytes < 0 || task.DoneFiles < 0 || task.TotalFiles < 0 {
		return errRestoreTaskTransition
	}
	// Executor snapshots can predate copy progress. Never lose newer counters.
	task.DoneBytes = max(task.DoneBytes, record.Task.DoneBytes)
	task.TotalBytes = max(task.TotalBytes, record.Task.TotalBytes)
	task.DoneFiles = max(task.DoneFiles, record.Task.DoneFiles)
	task.TotalFiles = max(task.TotalFiles, record.Task.TotalFiles)
	if task.UpdatedAt.Before(record.Task.UpdatedAt) {
		task.UpdatedAt = record.Task.UpdatedAt
	}
	if !validRestoreTask(task) || !validRestoreTaskTransition(record.Task, task) {
		return errRestoreTaskTransition
	}
	err := errRestoreTaskPersistence
	if !s.blocked[task.ID] {
		err = s.persistUnsafe(task, record.ConfirmationHash, false)
	}
	if err != nil {
		// Execution state is authoritative even if persistence failed. Publish it
		// with an explicit error, return failure, and never append to an unsure tail.
		task.Persistence = "error"
		s.partial, s.blocked[task.ID] = true, true
	}
	record.Task = task
	s.records[task.ID] = record
	s.noteStepUnsafe(task)
	return err
}

func (s *restoreTaskStore) noteStepUnsafe(task restoreTask) {
	steps := s.steps[task.ID]
	if n := len(steps); n == 0 || steps[n-1].Phase != task.Phase {
		s.steps[task.ID] = append(steps, restoreTaskStep{task.Phase, task.UpdatedAt})
	}
}

// phoneProgress 记录手机在还原阶段报告的整体百分比；只增不减，不写盘。
func (s *restoreTaskStore) phoneProgress(id string, percent float64) bool {
	if !(percent >= 0 && percent <= 100) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	phone, known := s.phone[id]
	if !s.restoringUnsafe(id) || known && percent <= phone.Percent {
		return false
	}
	phone.Percent, phone.At = percent, s.now()
	s.phone[id] = phone
	return true
}

// phoneSent 记录工具累计发给手机的文件字节数；只增不减，不写盘。
func (s *restoreTaskStore) phoneSent(id string, bytes int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	phone := s.phone[id]
	if !s.restoringUnsafe(id) || bytes <= phone.SentBytes {
		return false
	}
	phone.SentBytes, phone.At = bytes, s.now()
	s.phone[id] = phone
	return true
}

// 调用时持有 s.mu。
func (s *restoreTaskStore) restoringUnsafe(id string) bool {
	record, exists := s.records[id]
	return exists && record.Task.State == "running" && record.Task.Phase == "restoring"
}

func (s *restoreTaskStore) views() []restoreTaskView {
	tasks := s.list()
	s.mu.Lock()
	defer s.mu.Unlock()
	views := make([]restoreTaskView, 0, len(tasks))
	for _, task := range tasks {
		views = append(views, s.viewUnsafe(task))
	}
	return views
}

func (s *restoreTaskStore) viewUnsafe(task restoreTask) restoreTaskView {
	view := restoreTaskView{restoreTask: cloneRestoreTask(task), Steps: append([]restoreTaskStep{}, s.steps[task.ID]...)}
	if phone, ok := s.phone[task.ID]; ok {
		view.Phone = &phone
	}
	return view
}

func (s *restoreTaskStore) view(task restoreTask) restoreTaskView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewUnsafe(task)
}

func (s *restoreTaskStore) progress(id string, doneBytes, totalBytes, doneFiles, totalFiles int64) {
	if doneBytes < 0 || totalBytes < 0 || doneFiles < 0 || totalFiles < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[id]
	if !exists || restoreTaskTerminal(record.Task.State) {
		return
	}
	record.Task.DoneBytes = max(record.Task.DoneBytes, doneBytes)
	record.Task.TotalBytes = max(record.Task.TotalBytes, totalBytes)
	record.Task.DoneFiles = max(record.Task.DoneFiles, doneFiles)
	record.Task.TotalFiles = max(record.Task.TotalFiles, totalFiles)
	if at := s.now(); at.After(record.Task.UpdatedAt) {
		record.Task.UpdatedAt = at
	}
	s.records[id] = record // Intentionally no disk I/O, including stat.
}

func (s *restoreTaskStore) get(id string) (restoreTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	return cloneRestoreTask(record.Task), ok
}

func (s *restoreTaskStore) list() []restoreTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]restoreTask, 0, len(s.records))
	for _, record := range s.records {
		out = append(out, cloneRestoreTask(record.Task))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func (s *restoreTaskStore) byConfirmation(hash string) (restoreTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[s.confirmations[strings.ToLower(hash)]]
	return cloneRestoreTask(record.Task), ok
}

func (s *restoreTaskStore) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.partial {
		return "partial"
	}
	return "available"
}

func cloneRestoreTask(task restoreTask) restoreTask {
	if task.FinishedAt != nil {
		at := *task.FinishedAt
		task.FinishedAt = &at
	}
	return task
}

func restoreTaskTerminal(state string) bool {
	return state == "succeeded" || state == "failed" || state == "interrupted"
}

func restoreTaskPhaseOrder(phase string) int {
	switch phase {
	case "preparing":
		return 0
	case "validating":
		return 1
	case "restoring":
		return 2
	case "finished":
		return 3
	default:
		return -1
	}
}

func validRestoreTask(task restoreTask) bool {
	if !restoreTaskIDPattern.MatchString(task.ID) || !restoreTaskDeviceIDPattern.MatchString(task.DeviceID) || !restoreTaskDeviceIDPattern.MatchString(task.SourceDeviceID) {
		return false
	}
	if task.BackupID != "latest:"+task.SourceDeviceID && !restoreTaskBackupIDPattern.MatchString(task.BackupID) {
		return false
	}
	for _, name := range []string{task.DeviceName, task.SourceDeviceName} {
		if len(name) > 256 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return false
		}
	}
	if task.Transport != "usb" && task.Transport != "network" {
		return false
	}
	terminal := restoreTaskTerminal(task.State)
	if !terminal && task.State != "queued" && task.State != "running" {
		return false
	}
	if restoreTaskPhaseOrder(task.Phase) < 0 || terminal != (task.Phase == "finished") || terminal != (task.FinishedAt != nil) {
		return false
	}
	if task.CreatedAt.IsZero() || task.UpdatedAt.IsZero() || task.UpdatedAt.Before(task.CreatedAt) {
		return false
	}
	if task.FinishedAt != nil && (task.FinishedAt.IsZero() || task.FinishedAt.Before(task.CreatedAt) || task.FinishedAt.After(task.UpdatedAt)) {
		return false
	}
	if task.ErrorCode != "" && (!terminal || task.State == "succeeded" || !restoreTaskErrorCodePattern.MatchString(task.ErrorCode)) {
		return false
	}
	return task.DoneBytes >= 0 && task.TotalBytes >= 0 && task.DoneFiles >= 0 && task.TotalFiles >= 0 && task.Persistence == "saved"
}

func validRestoreTaskTransition(before, after restoreTask) bool {
	return !restoreTaskTerminal(before.State) && !(before.State == "running" && after.State == "queued") &&
		before.ID == after.ID && before.DeviceID == after.DeviceID && before.DeviceName == after.DeviceName &&
		before.SourceDeviceID == after.SourceDeviceID && before.SourceDeviceName == after.SourceDeviceName &&
		before.BackupID == after.BackupID && before.Transport == after.Transport && before.CreatedAt.Equal(after.CreatedAt) &&
		!after.UpdatedAt.Before(before.UpdatedAt) && restoreTaskPhaseOrder(after.Phase) >= restoreTaskPhaseOrder(before.Phase) &&
		after.DoneBytes >= before.DoneBytes && after.TotalBytes >= before.TotalBytes && after.DoneFiles >= before.DoneFiles && after.TotalFiles >= before.TotalFiles
}

// Strict shape validation also rejects duplicate keys, case aliases, missing
// zero-valued fields, nulls, and unknown secret-bearing properties.
func restoreTaskJSONObject(raw []byte, required, optional []string) (map[string]json.RawMessage, error) {
	allowed := make(map[string]bool, len(required)+len(optional))
	for _, key := range append(append([]string(nil), required...), optional...) {
		allowed[key] = true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errRestoreTaskCorrupt
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || !allowed[key] || fields[key] != nil {
			return nil, errRestoreTaskCorrupt
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, errRestoreTaskCorrupt
		}
		fields[key] = value
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') {
		return nil, errRestoreTaskCorrupt
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, errRestoreTaskCorrupt
	}
	for _, key := range required {
		if fields[key] == nil {
			return nil, errRestoreTaskCorrupt
		}
	}
	return fields, nil
}

func decodeRestoreTaskRecord(line []byte) (restoreTaskRecord, error) {
	var record restoreTaskRecord
	if len(line) == 0 || len(line)+1 > restoreTaskMaxLineBytes || !utf8.Valid(line) {
		return record, errRestoreTaskCorrupt
	}
	fields, err := restoreTaskJSONObject(line, []string{"task", "confirmationHash"}, nil)
	if err != nil {
		return record, err
	}
	_, err = restoreTaskJSONObject(fields["task"], []string{"id", "deviceId", "deviceName", "sourceDeviceId", "sourceDeviceName", "backupId", "transport", "state", "phase", "createdAt", "updatedAt", "doneBytes", "totalBytes", "doneFiles", "totalFiles", "persistence"}, []string{"finishedAt", "errorCode"})
	if err != nil || json.Unmarshal(line, &record) != nil || !validRestoreTask(record.Task) || !restoreTaskHashPattern.MatchString(record.ConfirmationHash) || record.ConfirmationHash != strings.ToLower(record.ConfirmationHash) {
		return restoreTaskRecord{}, errRestoreTaskCorrupt
	}
	return record, nil
}

func (s *restoreTaskStore) loadUnsafe(root *os.Root) error {
	names, scanErr := restoreTaskFileNames(root)
	for _, name := range names {
		id := strings.TrimSuffix(name, ".jsonl")
		file, info, err := openRestoreTaskFile(root, name, os.O_RDONLY)
		if err != nil {
			s.partial = true
			continue
		}
		data, readErr := readRestoreTaskFile(file, info)
		closeErr := file.Close()
		if readErr != nil || closeErr != nil {
			s.partial = true
			continue
		}
		bad := len(data) == 0
		remaining := data
		for len(remaining) > 0 {
			end := bytes.IndexByte(remaining, '\n')
			if end < 0 {
				bad = true
				break
			}
			record, err := decodeRestoreTaskRecord(remaining[:end])
			previous, exists := s.records[id]
			if err != nil || record.Task.ID != id || (exists && (record.ConfirmationHash != previous.ConfirmationHash || !validRestoreTaskTransition(previous.Task, record.Task))) {
				bad = true
				break
			}
			if owner, exists := s.confirmations[record.ConfirmationHash]; exists && owner != id {
				bad = true
				break
			}
			s.records[id] = record
			s.confirmations[record.ConfirmationHash] = id
			s.noteStepUnsafe(record.Task)
			remaining = remaining[end+1:]
		}
		if bad {
			s.partial, s.blocked[id] = true, true
			if record, ok := s.records[id]; ok {
				record.Task.Persistence = "error"
				s.records[id] = record
			}
			continue
		}
		s.disk[id] = restoreTaskDiskState{info, sha256.Sum256(data)}
	}
	if scanErr != nil || s.partial {
		return errRestoreTaskCorrupt
	}
	return nil
}

func restoreTaskFileNames(root *os.Root) ([]string, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, errRestoreTaskUnsafe
	}
	defer dir.Close()
	names := make([]string, 0)
	var problem error
	count := 0
	for {
		entries, readErr := dir.ReadDir(128)
		for _, entry := range entries {
			count++
			if count > restoreTaskMaxRecords {
				return names, errRestoreTaskLimit
			}
			name := entry.Name()
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || !strings.HasSuffix(name, ".jsonl") || !restoreTaskIDPattern.MatchString(strings.TrimSuffix(name, ".jsonl")) {
				problem = errRestoreTaskUnsafe
				continue
			}
			names = append(names, name)
		}
		if readErr == io.EOF {
			sort.Strings(names)
			return names, problem
		}
		if readErr != nil {
			return names, errRestoreTaskUnsafe
		}
	}
}

// Traverse from the filesystem root, anchoring and validating every component.
// Only newly created directories receive mode 0755; existing modes are untouched.
func openRestoreTaskRoot(path string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errRestoreTaskUnsafe
	}
	base := filepath.VolumeName(path) + string(filepath.Separator)
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, errRestoreTaskUnsafe
	}
	for _, component := range strings.Split(strings.TrimPrefix(path, base), string(filepath.Separator)) {
		if component == "" {
			continue
		}
		created := false
		before, err := root.Lstat(component)
		if errors.Is(err, os.ErrNotExist) && create {
			err = root.Mkdir(component, 0755)
			created = err == nil
			if err == nil || errors.Is(err, os.ErrExist) {
				before, err = root.Lstat(component)
			}
		}
		if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, errRestoreTaskUnsafe
		}
		next, err := root.OpenRoot(component)
		if err != nil {
			root.Close()
			return nil, errRestoreTaskUnsafe
		}
		opened, statErr := next.Stat(".")
		after, afterErr := root.Lstat(component)
		if statErr != nil || afterErr != nil || !after.IsDir() || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, opened) || !os.SameFile(after, opened) {
			next.Close()
			root.Close()
			return nil, errRestoreTaskUnsafe
		}
		if created {
			err = chmodRestoreDirectory(next, ".")
			if err == nil {
				err = syncRestoreTaskDirectory(root)
			}
		}
		closeErr := root.Close()
		if err != nil || closeErr != nil {
			next.Close()
			return nil, errRestoreTaskPersistence
		}
		root = next
	}
	return root, nil
}

func chmodRestoreDirectory(root *os.Root, name string) error {
	// QTS kernels can reject Root.Chmod's fchmodat2 syscall with EFAULT.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	err = file.Chmod(0755)
	return errors.Join(err, file.Close())
}

func openRestoreTaskFile(root *os.Root, name string, flags int) (*os.File, os.FileInfo, error) {
	before, err := root.Lstat(name)
	if err != nil || !restoreTaskRegularFile(before) {
		return nil, nil, errRestoreTaskUnsafe
	}
	file, err := root.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errRestoreTaskUnsafe
	}
	opened, statErr := file.Stat()
	after, afterErr := root.Lstat(name)
	if statErr != nil || afterErr != nil || !restoreTaskRegularFile(opened) || !restoreTaskRegularFile(after) || !os.SameFile(before, opened) || !os.SameFile(after, opened) {
		file.Close()
		return nil, nil, errRestoreTaskUnsafe
	}
	return file, opened, nil
}

func restoreTaskRegularFile(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > restoreTaskMaxFileBytes {
		return false
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink != 1 {
		return false
	}
	return true
}

func readRestoreTaskFile(file *os.File, before os.FileInfo) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, restoreTaskMaxFileBytes+1))
	after, statErr := file.Stat()
	if err != nil || statErr != nil || len(data) > restoreTaskMaxFileBytes || !restoreTaskRegularFile(after) || int64(len(data)) != before.Size() || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, errRestoreTaskCorrupt
	}
	return data, nil
}

func (s *restoreTaskStore) persistUnsafe(task restoreTask, hash string, create bool) error {
	data, err := json.Marshal(restoreTaskRecord{task, hash})
	if err != nil || len(data)+1 > restoreTaskMaxLineBytes {
		return errRestoreTaskInvalid
	}
	data = append(data, '\n')
	root, err := openRestoreTaskRoot(s.root, false)
	if err != nil {
		return errRestoreTaskUnsafe
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || s.rootInfo == nil || !os.SameFile(s.rootInfo, info) {
		return errRestoreTaskUnsafe
	}
	name := task.ID + ".jsonl"
	var file *os.File
	var previous []byte
	if create {
		names, err := restoreTaskFileNames(root)
		if err != nil || len(names) != len(s.records) {
			return errRestoreTaskUnsafe
		}
		if len(names) >= restoreTaskMaxRecords {
			return errRestoreTaskLimit
		}
		for _, name := range names {
			if _, exists := s.records[strings.TrimSuffix(name, ".jsonl")]; !exists {
				return errRestoreTaskUnsafe
			}
		}
		file, err = root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0755)
		if err != nil {
			return errRestoreTaskPersistence
		}
		// Only this new, exclusively created file is chmod'ed. Failed files stay.
		if err = file.Chmod(0755); err != nil {
			file.Close()
			return errRestoreTaskPersistence
		}
	} else {
		var info os.FileInfo
		file, info, err = openRestoreTaskFile(root, name, os.O_RDWR|os.O_APPEND)
		if err != nil {
			return err
		}
		expected, ok := s.disk[task.ID]
		previous, err = readRestoreTaskFile(file, info)
		if !ok || err != nil || !os.SameFile(expected.info, info) || sha256.Sum256(previous) != expected.digest {
			file.Close()
			return errRestoreTaskCorrupt
		}
	}
	if len(previous)+len(data) > restoreTaskMaxFileBytes {
		file.Close()
		return errRestoreTaskLimit
	}
	err = s.writeRecord(file, data)
	written, statErr := file.Stat()
	linked, linkErr := root.Lstat(name)
	closeErr := file.Close()
	if err != nil || statErr != nil || linkErr != nil || closeErr != nil || !restoreTaskRegularFile(written) || !restoreTaskRegularFile(linked) || !os.SameFile(written, linked) || written.Size() != int64(len(previous)+len(data)) {
		return errRestoreTaskPersistence
	}
	if create && syncRestoreTaskDirectory(root) != nil {
		return errRestoreTaskPersistence
	}
	s.disk[task.ID] = restoreTaskDiskState{written, sha256.Sum256(append(previous, data...))}
	return nil
}

func writeRestoreTaskRecord(file *os.File, data []byte) error {
	n, err := file.Write(data)
	if err != nil {
		return errRestoreTaskPersistence
	}
	if n != len(data) {
		return errRestoreTaskPersistence
	}
	if file.Sync() != nil {
		return errRestoreTaskPersistence
	}
	return nil
}

func syncRestoreTaskDirectory(root *os.Root) error {
	file, err := root.Open(".")
	if err != nil {
		return errRestoreTaskPersistence
	}
	err = file.Sync()
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errRestoreTaskPersistence
	}
	return nil
}
