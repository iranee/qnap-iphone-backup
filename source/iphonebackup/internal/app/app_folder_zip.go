package app

import (
	"archive/zip"
	"context"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

func appFolderZIPHeader(name string, directory bool, modified time.Time) (*zip.FileHeader, error) {
	if !fs.ValidPath(name) || name == "." || !utf8.ValidString(name) || strings.ContainsAny(name, "\\:") || strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 }) {
		return nil, errBackupIndexCorrupt
	}
	header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified}
	header.SetMode(0o644)
	if directory {
		header.Name += "/"
		header.Method = zip.Store
		header.SetMode(fs.ModeDir | 0o755)
	}
	return header, nil
}

func streamAppFolderZIP(w http.ResponseWriter, r *http.Request, ctx context.Context, filename string, write func(*zip.Writer) error) {
	controller := http.NewResponseController(w)
	var deadlineMu sync.Mutex
	var sent atomic.Int64
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		deadlineMu.Lock()
		defer deadlineMu.Unlock()
		_ = controller.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-done
		}
		_ = controller.SetWriteDeadline(time.Time{})
	}()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "none")
	if r.Method == http.MethodHead {
		return
	}
	writer := &backupExportWriter{ctx: ctx, w: w, controller: controller, bytes: &sent, deadlineMu: &deadlineMu}
	archive := zip.NewWriter(writer)
	// 失败时不写中央目录，避免将缺文件的压缩包标成下载成功。
	if err := write(archive); err != nil || ctx.Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if err := archive.Close(); err != nil || ctx.Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		panic(http.ErrAbortHandler)
	}
}
