package update

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	stagedWebUIFiles = []string{"next.html", "login.html", "onboarding.html", "notifications.html", "ui-messages.json", "app-version.json"}
	stagedWebUIDirs  = []string{"css", "js", "images"}

	// 文件系统操作做成包内变量，测试用它们注入失败以验证回滚。
	renamePath    = os.Rename
	removeAllPath = os.RemoveAll
)

// isPermissionProblem 识别"当前用户或文件系统不允许原地替换"的错误。
func isPermissionProblem(err error) bool {
	return os.IsPermission(err) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.EXDEV)
}

func isNotDirectory(err error) bool {
	return errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EISDIR)
}

// wrapWriteError 把权限类写入错误包装成 ErrPackageRequired，其余原样返回。
func wrapWriteError(err error) error {
	if err == nil || errors.Is(err, ErrPackageRequired) || !isPermissionProblem(err) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrPackageRequired, err)
}

func checkRoot(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", packageRequiredf("application root is not an absolute path")
	}
	root = filepath.Clean(root)
	info, err := os.Stat(root)
	if err != nil {
		return "", wrapWriteError(fmt.Errorf("inspect application root: %w", err))
	}
	if !info.IsDir() {
		return "", packageRequiredf("application root is not a directory")
	}
	return root, nil
}

func stagingDir(root string) string {
	return filepath.Join(root, "var", "update")
}

// PrepareStaging 建立并清空暂存目录 root/var/update（0700），返回它的路径。
// 只清这个目录里面的内容；目录解析后不在应用根目录内时拒绝。
func PrepareStaging(root string) (string, error) {
	root, err := checkRoot(root)
	if err != nil {
		return "", err
	}
	dir := stagingDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", wrapWriteError(fmt.Errorf("create staging directory: %w", err))
	}
	if err := checkStagingDir(root, dir); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", wrapWriteError(fmt.Errorf("restrict staging directory: %w", err))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", wrapWriteError(fmt.Errorf("list staging directory: %w", err))
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return "", wrapWriteError(fmt.Errorf("clear staging directory: %w", err))
		}
	}
	return dir, nil
}

// checkStagingDir 确认暂存目录是真实目录并且位于应用根目录内（防止经符号链接写到别处）。
func checkStagingDir(root, dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return wrapWriteError(fmt.Errorf("inspect staging directory: %w", err))
	}
	if !info.IsDir() {
		return packageRequiredf("staging path is not a directory")
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return wrapWriteError(fmt.Errorf("resolve application root: %w", err))
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return wrapWriteError(fmt.Errorf("resolve staging directory: %w", err))
	}
	if realDir != filepath.Join(realRoot, "var", "update") {
		return packageRequiredf("staging directory is outside the application root")
	}
	return nil
}

// Staged 是已经解包并通过校验、等待切换的更新。
type Staged struct {
	root      string
	stageDir  string
	hasBinary bool
	done      bool
}

// HasBinary 报告更新包里是否带主程序。
func (s *Staged) HasBinary() bool { return s.hasBinary }

// WebUIDir 返回暂存的网页目录，供调用方在切换前做额外检查。
func (s *Staged) WebUIDir() string { return filepath.Join(s.stageDir, "webui") }

// Discard 删除暂存内容。
func (s *Staged) Discard() {
	if !s.done {
		s.done = true
		_ = os.RemoveAll(s.stageDir)
	}
}

// Stage 把 archivePath 解到 root/var/update/stage 并校验内容；version 是清单版本。
func Stage(root, archivePath, version string) (*Staged, error) {
	root, err := checkRoot(root)
	if err != nil {
		return nil, err
	}
	if !ValidVersion(version) {
		return nil, invalidf("manifest version is not dotted numeric")
	}
	dir := stagingDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, wrapWriteError(fmt.Errorf("create staging directory: %w", err))
	}
	if err := checkStagingDir(root, dir); err != nil {
		return nil, err
	}
	stageDir := filepath.Join(dir, "stage")
	if err := os.RemoveAll(stageDir); err != nil {
		return nil, wrapWriteError(fmt.Errorf("clear stage directory: %w", err))
	}
	if err := os.Mkdir(stageDir, 0o700); err != nil {
		return nil, wrapWriteError(fmt.Errorf("create stage directory: %w", err))
	}
	staged := &Staged{root: root, stageDir: stageDir}
	staged.hasBinary, err = extractArchive(archivePath, stageDir)
	if err == nil {
		err = staged.validate(version)
	}
	if err != nil {
		staged.Discard()
		return nil, err
	}
	return staged, nil
}

func (s *Staged) validate(version string) error {
	webui := s.WebUIDir()
	for _, name := range stagedWebUIFiles {
		info, err := os.Lstat(filepath.Join(webui, name))
		if err != nil || !info.Mode().IsRegular() {
			return invalidf("update package is missing webui/%s", name)
		}
	}
	for _, name := range stagedWebUIDirs {
		info, err := os.Lstat(filepath.Join(webui, name))
		if err != nil || !info.IsDir() {
			return invalidf("update package is missing webui/%s/", name)
		}
	}
	packaged, err := ReadInstalledVersion(webui)
	if err != nil {
		return invalidf("update package has an unreadable webui/app-version.json")
	}
	if packaged != version {
		return invalidf("update package version %s does not match manifest version %s", packaged, version)
	}
	if s.hasBinary {
		if err := validateBinary(filepath.Join(s.stageDir, filepath.FromSlash(archiveBinaryEntry))); err != nil {
			return err
		}
	}
	return nil
}

// validateBinary 要求主程序是 x86-64 的 ELF 可执行文件。
func validateBinary(path string) error {
	file, err := elf.Open(path)
	if err != nil {
		return invalidf("packaged program is not an ELF file: %v", err)
	}
	defer file.Close()
	if file.Class != elf.ELFCLASS64 || file.Data != elf.ELFDATA2LSB || file.Machine != elf.EM_X86_64 {
		return invalidf("packaged program is not built for x86-64")
	}
	if file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN {
		return invalidf("packaged program is not an executable")
	}
	return nil
}

func copyFile(source, target string, mode os.FileMode) (err error) {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Chmod(mode); err != nil {
		return err
	}
	return out.Sync()
}

func syncDir(path string) {
	if dir, err := os.Open(path); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
}

func switchError(step string, err error, rollback ...error) error {
	failed := make([]string, 0, len(rollback))
	for _, rollbackErr := range rollback {
		if rollbackErr != nil {
			failed = append(failed, rollbackErr.Error())
		}
	}
	err = fmt.Errorf("%s: %w", step, err)
	if len(failed) > 0 {
		// 回滚本身失败时不能再建议"换安装包重试就好"，保留原始错误供排查。
		return fmt.Errorf("%w (rollback failed: %s)", err, strings.Join(failed, "; "))
	}
	return wrapWriteError(err)
}

// Commit 把暂存内容切换进应用根目录，返回是否替换了主程序。
// 任何一步失败都回滚到切换前的状态；权限不足类失败返回 ErrPackageRequired。
// 成功后保留 webui.old 与 bin/iphonebackup.old。
func (s *Staged) Commit() (replacedBinary bool, err error) {
	if s.done {
		return false, errors.New("update: staged update was already committed or discarded")
	}
	webui := filepath.Join(s.root, "webui")
	webuiOld := filepath.Join(s.root, "webui.old")
	stagedWebUI := s.WebUIDir()
	binary := filepath.Join(s.root, "bin", "iphonebackup")
	binaryNew := binary + ".new"
	binaryOld := binary + ".old"

	if info, err := os.Lstat(webui); err != nil || !info.IsDir() {
		if err == nil {
			err = errors.New("not a directory")
		}
		return false, switchError("inspect installed webui", err)
	}
	if s.hasBinary {
		info, err := os.Lstat(binary)
		if err == nil && !info.Mode().IsRegular() {
			err = errors.New("not a regular file")
		}
		if err != nil {
			return false, switchError("inspect installed program", err)
		}
		// 先把不影响现状的准备做完：新主程序落到 .new，现有主程序留一份 .old。
		if err := copyFile(filepath.Join(s.stageDir, filepath.FromSlash(archiveBinaryEntry)), binaryNew, 0o755); err != nil {
			_ = os.Remove(binaryNew)
			return false, switchError("write new program", err)
		}
		if err := copyFile(binary, binaryOld, 0o755); err != nil {
			_ = os.Remove(binaryNew)
			return false, switchError("keep previous program", err)
		}
	}
	discardNewBinary := func() {
		if s.hasBinary {
			_ = os.Remove(binaryNew)
		}
	}
	if err := removeAllPath(webuiOld); err != nil {
		discardNewBinary()
		return false, switchError("remove previous webui.old", err)
	}
	if err := renamePath(webui, webuiOld); err != nil {
		discardNewBinary()
		return false, switchError("move webui aside", err)
	}
	if err := renamePath(stagedWebUI, webui); err != nil {
		rollbackErr := renamePath(webuiOld, webui)
		discardNewBinary()
		return false, switchError("install new webui", err, rollbackErr)
	}
	if s.hasBinary {
		if err := renamePath(binaryNew, binary); err != nil {
			rollbackErr := renamePath(webui, stagedWebUI)
			if rollbackErr == nil {
				rollbackErr = renamePath(webuiOld, webui)
			}
			discardNewBinary()
			return false, switchError("install new program", err, rollbackErr)
		}
		syncDir(filepath.Dir(binary))
	}
	syncDir(s.root)
	s.done = true
	_ = os.RemoveAll(s.stageDir)
	return s.hasBinary, nil
}

// Apply 解包、校验并切换：等价于 Stage 之后立即 Commit。
func Apply(root, archivePath, version string) (replacedBinary bool, err error) {
	staged, err := Stage(root, archivePath, version)
	if err != nil {
		return false, err
	}
	replacedBinary, err = staged.Commit()
	if err != nil {
		staged.Discard()
	}
	return replacedBinary, err
}
