package app

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"time"
)

const (
	backupContentCheckTimeout = 12 * time.Hour
	backupCheckChunkBytes     = 1 << 20
)

var errBackupCheckPasswordInvalid = errors.New("backup password does not unlock the keybag")

// Sizes 打开清单层的大小核对；Content 再逐个读取对象比对 Digest。零值保持原有的对象存在性检查。
type backupCheckOptions struct {
	Sizes    bool
	Content  bool
	Password string
	TempDir  string
}

func (o backupCheckOptions) depth() string {
	switch {
	case o.Content:
		return "content"
	case o.Sizes:
		return "manifest"
	}
	return ""
}

func backupCheckDepth(value string) (string, bool) {
	switch value {
	case "", "manifest":
		return "manifest", true
	case "content":
		return "content", true
	}
	return "", false
}

func (o backupCheckOptions) withDepth(depth string) backupCheckOptions {
	o.Sizes = true
	o.Content = depth == "content"
	return o
}

func backupCheckTimeout(depth string) time.Duration {
	if depth == "content" {
		return backupContentCheckTimeout
	}
	return backupManifestCheckTimeout
}

func backupPasswordFromEnv(env []string) string {
	for _, value := range env {
		if len(value) > len("BACKUP_PASSWORD=") && value[:len("BACKUP_PASSWORD=")] == "BACKUP_PASSWORD=" {
			return value[len("BACKUP_PASSWORD="):]
		}
	}
	return ""
}

// 按类别编号保存的类别密钥；用完必须 close 清零。
type backupCheckKeys map[uint32][]byte

func (k backupCheckKeys) close() {
	for _, key := range k {
		clear(key)
	}
}

// 解开 4 字节小端类别号 + 40 字节 RFC 3394 包装的 32 字节密钥。
func (k backupCheckKeys) unwrap(wrapped []byte) ([]byte, bool) {
	if len(wrapped) != 44 {
		return nil, false
	}
	classKey := k[binary.LittleEndian.Uint32(wrapped[:4])]
	if classKey == nil {
		return nil, false
	}
	key, ok := backupUnwrapKey(classKey, wrapped[4:])
	if !ok || len(key) != 32 {
		clear(key)
		return nil, false
	}
	return key, true
}

// 密码错误单独报出；密钥包格式不受支持或 ManifestKey 损坏按元数据无效处理。
func openBackupCheckKeys(ctx context.Context, manifest map[string]any, password string) (backupCheckKeys, []byte, error) {
	keybag, ok := manifest["BackupKeyBag"].([]byte)
	if !ok {
		return nil, nil, errBackupIndexCorrupt
	}
	wrapped, ok := manifest["ManifestKey"].([]byte)
	if !ok || len(wrapped) != 44 {
		return nil, nil, errBackupIndexCorrupt
	}
	if _, ok := parseBackupKeybag(keybag); !ok {
		return nil, nil, errBackupIndexCorrupt
	}
	classes, ok := backupKeybagClassKeys(ctx, keybag, password)
	if err := ctx.Err(); err != nil {
		backupCheckKeys(classes).close()
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errBackupCheckPasswordInvalid
	}
	keys := backupCheckKeys(classes)
	manifestKey, ok := keys.unwrap(wrapped)
	if !ok {
		keys.close()
		return nil, nil, errBackupIndexCorrupt
	}
	return keys, manifestKey, nil
}

// 解密结果写入应用私有目录下立即取消链接的临时文件，只经继承描述符交给 sqlite3。
func decryptBackupManifest(ctx context.Context, root *os.Root, key []byte, tempDir string) (*os.File, error) {
	if tempDir == "" {
		return nil, errors.New("no private directory for decrypted manifest")
	}
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return nil, err
	}
	in, _, err := openBackupIndexRegular(root, "Manifest.db")
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(errBackupCheckMetadataMissing, err)
	}
	if err != nil {
		return nil, err
	}
	defer in.Close()
	out, err := os.CreateTemp(tempDir, ".check-manifest-*")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			out.Close()
		}
	}()
	if err := os.Remove(out.Name()); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	mode := cipher.NewCBCDecrypter(block, make([]byte, aes.BlockSize))
	buf := make([]byte, backupCheckChunkBytes)
	defer clear(buf)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, readErr := io.ReadFull(in, buf)
		if n%aes.BlockSize != 0 {
			return nil, errBackupIndexCorrupt
		}
		if n > 0 {
			mode.CryptBlocks(buf[:n], buf[:n])
			if _, err := out.Write(buf[:n]); err != nil {
				return nil, err
			}
			total += int64(n)
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	if total < aes.BlockSize {
		return nil, errBackupIndexCorrupt
	}
	tail := make([]byte, aes.BlockSize)
	if _, err := out.ReadAt(tail, total-aes.BlockSize); err != nil {
		return nil, err
	}
	// SQLite 页对齐，PKCS#7 填充恰为一整块 0x10；其他尾部保持原样交给 SQLite 判断。
	if bytes.Equal(tail, bytes.Repeat([]byte{aes.BlockSize}, aes.BlockSize)) {
		if err := out.Truncate(total - aes.BlockSize); err != nil {
			return nil, err
		}
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	keep = true
	return out, nil
}

// 加密对象在磁盘上按 16 字节补齐（PKCS#7 至少一块）；少数对象以原长保存。
func backupObjectSizeMatches(disk, size int64, encrypted bool) bool {
	if disk == size {
		return true
	}
	return encrypted && disk == (size/aes.BlockSize+1)*aes.BlockSize
}

// 单次读取同时计算密文与明文（截到 Size）的 SHA1，任一与 Digest 相同即通过。
func backupObjectDigestMatches(ctx context.Context, file io.Reader, meta backupFileMetadata, keys backupCheckKeys) (bool, error) {
	raw := sha1.New()
	var plain interface {
		io.Writer
		Sum([]byte) []byte
	}
	var mode cipher.BlockMode
	if keys != nil && meta.SizeKnown && meta.EncryptionKey != nil {
		if key, ok := keys.unwrap(meta.EncryptionKey); ok {
			block, err := aes.NewCipher(key)
			clear(key)
			if err == nil {
				mode = cipher.NewCBCDecrypter(block, make([]byte, aes.BlockSize))
				plain = sha1.New()
			}
		}
	}
	remaining := meta.Size
	buf := make([]byte, backupCheckChunkBytes)
	defer clear(buf)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n, readErr := io.ReadFull(file, buf)
		if n > 0 {
			raw.Write(buf[:n])
			if mode != nil && n%aes.BlockSize == 0 {
				mode.CryptBlocks(buf[:n], buf[:n])
				take := int64(n)
				if take > remaining {
					take = remaining
				}
				plain.Write(buf[:take])
				remaining -= take
			} else {
				mode = nil
			}
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return false, readErr
		}
	}
	if subtle.ConstantTimeCompare(raw.Sum(nil), meta.Digest) == 1 {
		return true, nil
	}
	return mode != nil && remaining == 0 && subtle.ConstantTimeCompare(plain.Sum(nil), meta.Digest) == 1, nil
}

// 同时兼容分桶及旧版平铺对象；不跟随对象目录或文件的链接。
func openBackupObject(root *os.Root, id string) (*os.File, os.FileInfo, error) {
	bucket, err := root.Lstat(id[:2])
	if err == nil {
		if !bucket.IsDir() || bucket.Mode()&os.ModeSymlink != 0 {
			return nil, nil, errBackupIndexUnsafeSource
		}
		file, info, openErr := openBackupIndexRegular(root, id[:2]+"/"+id)
		if openErr == nil {
			return file, info, nil
		}
		if !errors.Is(openErr, os.ErrNotExist) {
			return nil, nil, openErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	return openBackupIndexRegular(root, id)
}
