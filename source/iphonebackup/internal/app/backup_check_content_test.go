package app

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 合成 NSKeyedArchiver 形状的 MBFile：Digest 直接是数据，EncryptionKey 套一层 NS.data。
func testMBFile(size int64, digest, encryptionKey []byte) []byte {
	var objects [][]byte
	add := func(b []byte) byte { objects = append(objects, b); return byte(len(objects) - 1) }
	str := func(s string) byte { return add(append([]byte{0x50 | byte(len(s))}, s...)) }
	data := func(b []byte) byte {
		if len(b) < 15 {
			return add(append([]byte{0x40 | byte(len(b))}, b...))
		}
		return add(append([]byte{0x4f, 0x10, byte(len(b))}, b...))
	}
	uid := func(n byte) byte { return add([]byte{0x80, n}) }
	dict := func(keys, values []byte) byte {
		return add(append(append([]byte{0xd0 | byte(len(keys))}, keys...), values...))
	}
	top := add(nil)
	var keys, values []byte
	if size >= 0 {
		sizeValue := make([]byte, 9)
		sizeValue[0] = 0x13
		binary.BigEndian.PutUint64(sizeValue[1:], uint64(size))
		keys, values = append(keys, str("Size")), append(values, add(sizeValue))
	}
	if digest != nil {
		keys, values = append(keys, str("Digest")), append(values, data(digest))
	}
	if encryptionKey != nil {
		wrapper := dict([]byte{str("NS.data")}, []byte{data(encryptionKey)})
		keys, values = append(keys, str("EncryptionKey")), append(values, wrapper)
	}
	file := dict(keys, values)
	null := str("$null")
	archivedRefs := []byte{null, file}
	array := add(append([]byte{0xa0 | byte(len(archivedRefs))}, archivedRefs...))
	topDict := dict([]byte{str("root")}, []byte{uid(1)})
	objects[top] = append([]byte{0xd2, str("$top"), str("$objects")}, topDict, array)
	out := []byte("bplist00")
	offsets := make([]uint16, len(objects))
	for i, b := range objects {
		offsets[i] = uint16(len(out))
		out = append(out, b...)
	}
	table := len(out)
	for _, offset := range offsets {
		out = binary.BigEndian.AppendUint16(out, offset)
	}
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 2, 1
	binary.BigEndian.PutUint64(trailer[8:], uint64(len(objects)))
	binary.BigEndian.PutUint64(trailer[16:], uint64(top))
	binary.BigEndian.PutUint64(trailer[24:], uint64(table))
	return append(out, trailer...)
}

func testCBCEncrypt(key, plain []byte) []byte {
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	cipher.NewCBCEncrypter(block, make([]byte, aes.BlockSize)).CryptBlocks(padded, padded)
	return padded
}

func testClassWrapped(class uint32, classKey, key []byte) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, class), testWrappedKey(classKey, key)...)
}

func writeCheckObject(t *testing.T, dir, id string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, id[:2]), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id[:2], id), body, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestBackupMBFileParsesSizeDigestAndWrappedKey(t *testing.T) {
	digest, key := bytes.Repeat([]byte{7}, 20), bytes.Repeat([]byte{9}, 44)
	meta, ok := parseBackupFileMetadata(testMBFile(1234, digest, key))
	if !ok || !meta.SizeKnown || meta.Size != 1234 || !bytes.Equal(meta.Digest, digest) || !bytes.Equal(meta.EncryptionKey, key) {
		t.Fatalf("meta=%+v ok=%v", meta, ok)
	}
	meta, ok = parseBackupFileMetadata(testMBFile(5, nil, nil))
	if !ok || meta.Size != 5 || meta.Digest != nil || meta.EncryptionKey != nil {
		t.Fatalf("plain meta=%+v ok=%v", meta, ok)
	}
	for _, blob := range [][]byte{nil, []byte("bplist00"), testMBFile(5, nil, nil)[:40]} {
		if _, ok := parseBackupFileMetadata(blob); ok {
			t.Fatalf("truncated blob accepted: %q", blob)
		}
	}
}

func TestBackupCheckDepthOptions(t *testing.T) {
	for value, want := range map[string]string{"": "manifest", "manifest": "manifest", "content": "content"} {
		got, ok := backupCheckDepth(value)
		if !ok || got != want || (backupCheckOptions{}).withDepth(got).depth() != want {
			t.Fatalf("depth %q => %q %v", value, got, ok)
		}
	}
	if _, ok := backupCheckDepth("full"); ok {
		t.Fatal("unknown depth accepted")
	}
	if backupCheckTimeout("content") <= backupCheckTimeout("manifest") {
		t.Fatal("content verification needs the longer timeout")
	}
	if !backupObjectSizeMatches(16, 11, true) || !backupObjectSizeMatches(32, 16, true) || backupObjectSizeMatches(16, 11, false) || !backupObjectSizeMatches(11, 11, false) {
		t.Fatal("encrypted padding rule")
	}
}

func TestBackupCheckManifestSizesAreWarningsOnly(t *testing.T) {
	_, src, dir := checkFixture(t)
	id := strings.Repeat("a", 40)
	writeCheckObject(t, dir, id, []byte("bytes"))
	run := func(size int64, depth string, digest []byte) backupCheckResult {
		opts := backupCheckOptions{}.withDepth(depth)
		return testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", opts, nil, checkRows(backupManifestRow{FileID: id, Flags: 1, File: testMBFile(size, digest, nil)}, backupManifestRow{FileID: strings.Repeat("b", 40), Flags: 2}))
	}
	got := run(5, "manifest", nil)
	if got.State != "passed" || got.Depth != "manifest" || got.SizesChecked != 1 || got.SizeMismatches != 0 || got.ObjectsHashed != 0 || !got.ManifestComplete {
		t.Fatalf("matching size=%+v", got)
	}
	got = run(9, "manifest", nil)
	if got.State != "passed" || got.Reason != "" || got.SizeMismatches != 1 {
		t.Fatalf("size difference must only warn: %+v", got)
	}
	got = run(9, "content", bytes.Repeat([]byte{1}, 20))
	if got.State != "passed" || got.SizeMismatches != 1 || got.ObjectsHashed != 0 || got.DigestMismatches != 0 {
		t.Fatalf("object with changed size is not hashed: %+v", got)
	}
	if !validBackupCheckResult(got) {
		t.Fatal("content result rejected by validation")
	}
	got = run(9, "content", nil)
	if got.State != "passed" || got.SizeMismatches != 1 || got.ObjectsWithoutDigest != 1 || got.ObjectsHashed != 0 {
		t.Fatalf("changed size must still count missing digest: %+v", got)
	}
}

func TestBackupCheckContentComparesDigest(t *testing.T) {
	_, src, dir := checkFixture(t)
	id := strings.Repeat("a", 40)
	writeCheckObject(t, dir, id, []byte("bytes"))
	sum := sha1.Sum([]byte("bytes"))
	run := func(digest []byte) backupCheckResult {
		return testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", backupCheckOptions{}.withDepth("content"), nil, checkRows(backupManifestRow{FileID: id, Flags: 1, File: testMBFile(5, digest, nil)}))
	}
	got := run(sum[:])
	if got.State != "passed" || got.Depth != "content" || got.ObjectsHashed != 1 || got.DigestMismatches != 0 {
		t.Fatalf("matching digest=%+v", got)
	}
	got = run(bytes.Repeat([]byte{1}, 20))
	if got.State != "issues" || got.Reason != "content_mismatch" || got.DigestMismatches != 1 || !got.ManifestComplete {
		t.Fatalf("digest mismatch=%+v", got)
	}
	got = run(nil)
	if got.State != "passed" || got.ObjectsWithoutDigest != 1 || got.ObjectsHashed != 0 {
		t.Fatalf("missing digest counts as unverified: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, id[:2], id)); err != nil {
		t.Fatal(err)
	}
	if got = run(sum[:]); got.Reason != "missing_objects" || got.MissingObjects != 1 {
		t.Fatalf("missing object outranks content: %+v", got)
	}
}

func TestBackupCheckContentUnknownSizeDoesNotVerifyEmptyPlaintext(t *testing.T) {
	classKey, fileKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	keys := backupCheckKeys{1: classKey}
	digest := sha1.Sum(nil)
	wrapped := testClassWrapped(1, classKey, fileKey)
	meta, ok := parseBackupFileMetadata(testMBFile(-1, digest[:], wrapped))
	if !ok || meta.SizeKnown {
		t.Fatalf("missing size metadata=%+v ok=%v", meta, ok)
	}
	body := testCBCEncrypt(fileKey, []byte("not empty"))
	matched, err := backupObjectDigestMatches(context.Background(), bytes.NewReader(body), meta, keys)
	if err != nil || matched {
		t.Fatalf("unknown size accepted empty plaintext: matched=%v err=%v", matched, err)
	}
	_, src, dir := checkFixture(t)
	id := strings.Repeat("d", 40)
	writeCheckObject(t, dir, id, body)
	got := testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", (backupCheckOptions{}).withDepth("content"), nil, checkRows(backupManifestRow{FileID: id, Flags: 1, File: testMBFile(-1, digest[:], wrapped)}))
	if got.State != "issues" || got.Reason != "content_mismatch" || got.SizesChecked != 0 || got.ObjectsHashed != 1 || got.DigestMismatches != 1 {
		t.Fatalf("unknown size content result=%+v", got)
	}
}

func TestBackupCheckEncryptedManifestWithSavedPassword(t *testing.T) {
	const password, seed = "correct horse", byte(40)
	_, src, dir := checkFixture(t)
	classKey := bytes.Repeat([]byte{seed + 1}, 32)
	manifestKey, fileKey := bytes.Repeat([]byte{0x31}, 32), bytes.Repeat([]byte{0x52}, 32)
	b64 := base64.StdEncoding.EncodeToString
	manifest := `<plist><dict><key>IsEncrypted</key><true/><key>BackupKeyBag</key><data>` + b64(testBackupKeybag(password, seed, false)) +
		`</data><key>ManifestKey</key><data>` + b64(testClassWrapped(1, classKey, manifestKey)) + `</data></dict></plist>`
	if err := os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	// 明文恰为整块，解密后带一整块 PKCS#7 填充，检验截掉填充的路径。
	if err := os.WriteFile(filepath.Join(dir, "Manifest.db"), testCBCEncrypt(manifestKey, []byte("SQLite format 3\x00encryptedtest!!!")), 0600); err != nil {
		t.Fatal(err)
	}
	id, plain := strings.Repeat("c", 40), []byte("hello world")
	writeCheckObject(t, dir, id, testCBCEncrypt(fileKey, plain))
	sum := sha1.Sum(plain)
	row := backupManifestRow{FileID: id, Flags: 1, File: testMBFile(int64(len(plain)), sum[:], testClassWrapped(1, classKey, fileKey))}
	var seen []string
	streamer := func(_ context.Context, path string, emit func(backupManifestRow) error) error {
		seen = append(seen, path)
		return emit(row)
	}
	opts := func(depth, pw string) backupCheckOptions {
		o := backupCheckOptions{TempDir: t.TempDir(), Password: pw}.withDepth(depth)
		return o
	}
	got := testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", opts("content", password), nil, streamer)
	if got.State != "passed" || got.SizesChecked != 1 || got.SizeMismatches != 0 || got.ObjectsHashed != 1 || got.DigestMismatches != 0 || !got.ManifestComplete || len(seen) != 1 {
		t.Fatalf("encrypted content=%+v seen=%v", got, seen)
	}
	got = testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", opts("manifest", password), nil, streamer)
	if got.State != "passed" || got.ObjectsChecked != 1 || got.SizesChecked != 1 || got.ObjectsHashed != 0 {
		t.Fatalf("encrypted manifest=%+v", got)
	}
	got = testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", opts("manifest", "wrong"), nil, streamer)
	if got.State != "unavailable" || got.Reason != "password_invalid" || got.ObjectsChecked != 0 {
		t.Fatalf("wrong password=%+v", got)
	}
	got = testPlistLimit.runBackupCheckWith(context.Background(), src, "manifest", opts("manifest", ""), nil, streamer)
	if got.State != "unavailable" || got.Reason != "encrypted_manifest" {
		t.Fatalf("no password=%+v", got)
	}
	if got := testPlistLimit.runBackupCheck(context.Background(), src, "quick", nil, nil); got.State != "passed" {
		t.Fatalf("encrypted quick without password=%+v", got)
	}
}

func TestBackupCheckContentCanCancel(t *testing.T) {
	app, _, _ := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	started := make(chan struct{})
	app.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	id, err := app.startBackupCheck("OFFLINE", "content")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("content check did not start")
	}
	if _, _, err := app.acquireLocalBackupOp("OFFLINE", true); err == nil {
		t.Fatal("write admitted during content check")
	}
	app.mu.RLock()
	run := app.backupChecks["OFFLINE"]
	app.mu.RUnlock()
	if run.id != id {
		t.Fatal("content check identity changed")
	}
	run.cancel()
	select {
	case <-run.done:
	case <-time.After(5 * time.Second):
		t.Fatal("content check did not stop")
	}
	app.mu.RLock()
	defer app.mu.RUnlock()
	result := app.backupCheckResults["OFFLINE"]
	if app.backupInProgress["OFFLINE"] || result.State != "unavailable" || result.Reason != "cancelled" || result.Depth != "content" {
		t.Fatalf("cancelled content result=%+v", result)
	}
}

func TestBackupCheckRoutesRejectUnknownDepth(t *testing.T) {
	app, _, _ := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	if rr := backupControlRequest(t, app, "/api/backup-check/OFFLINE", `{"action":"start","depth":"full"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("current depth=%d %s", rr.Code, rr.Body)
	}
	a, h, p := historyHTTPFixture(t)
	s, _ := a.backupStorage.store(p.StoreID)
	c, _ := s.Snapshot()
	if w := historyRequest(t, a, h, "POST", "/api/backup-point/"+p.ID+"/check", map[string]any{"revision": c.Revision, "action": "start", "depth": "full"}); w.Code != http.StatusBadRequest {
		t.Fatalf("history depth=%d %s", w.Code, w.Body)
	}
	w := historyRequest(t, a, h, "POST", "/api/backup-point/"+p.ID+"/check", map[string]any{"revision": c.Revision, "action": "start", "depth": "content"})
	if w.Code != http.StatusAccepted {
		t.Fatal(w.Code, w.Body)
	}
	service := a.historyService()
	service.mu.Lock()
	run := service.reviews[p.ID]
	service.mu.Unlock()
	select {
	case <-run.done:
	case <-time.After(5 * time.Second):
		t.Fatal("check not completed")
	}
	c, _ = s.Snapshot()
	if run.Result.Depth != "content" || c.Points[p.ID].ReviewAttempt.Depth != "content" {
		t.Fatalf("depth lost: run=%+v saved=%+v", run.Result, c.Points[p.ID].ReviewAttempt)
	}
}
