package app

import (
	"archive/zip"
	"context"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

type liveAppsFolderDirectory struct {
	path, revision string
}

type liveAppsFolderMember struct {
	item   liveAppsItem
	header *zip.FileHeader
}

func (app *application) liveAppsFolderCurrent(ctx context.Context, d *device) error {
	if !app.liveMediaCurrent(d) {
		return errLiveMediaChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return app.rootCtx.Err()
}

// 设备连接变化时也要取消阻塞中的读取，不能等下一批数据才发现。
func (app *application) liveAppsFolderContext(parent context.Context, d *device) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-app.rootCtx.Done():
				cancel()
				return
			case <-ticker.C:
				if !app.liveMediaCurrent(d) {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

func (app *application) serveLiveAppFolder(w http.ResponseWriter, r *http.Request, d *device, id, dir, revision string) {
	ctx, closeContext := app.liveAppsFolderContext(r.Context(), d)
	defer closeContext()
	if app.liveAppsReplyError(w, r, d, app.liveAppsFolderCurrent(ctx, d)) {
		return
	}
	items, actual, err := app.liveAppsDirectory(ctx, d, id, dir)
	if app.liveAppsReplyError(w, r, d, err) {
		return
	}
	if actual != revision {
		liveAppsError(w, r, http.StatusConflict, "live_changed")
		return
	}
	top := path.Base(dir)
	if dir == "" {
		top = id + "-Documents"
	}
	root, err := appFolderZIPHeader(top, true, time.Time{})
	if app.liveAppsReplyError(w, r, d, err) {
		return
	}
	var directories []liveAppsFolderDirectory
	var members []liveAppsFolderMember
	if r.Method != http.MethodHead {
		directories, members, err = app.liveAppsFolderPlan(ctx, d, id, dir, top, actual, items)
		if app.liveAppsReplyError(w, r, d, err) {
			return
		}
	}
	if app.liveAppsReplyError(w, r, d, app.liveAppsFolderCurrent(ctx, d)) {
		return
	}
	streamAppFolderZIP(w, r, ctx, top+".zip", func(archive *zip.Writer) error {
		if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
			return err
		}
		if _, err := archive.CreateHeader(root); err != nil {
			return err
		}
		for _, member := range members {
			if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
				return err
			}
			if member.item.Kind == "directory" {
				if _, err := archive.CreateHeader(member.header); err != nil {
					return err
				}
				continue
			}
			if err := app.writeLiveAppFolderFile(ctx, d, id, archive, member); err != nil {
				return err
			}
		}
		// 复查目录变化，但实时读取不等于手机的原子快照。
		for i := len(directories) - 1; i >= 0; i-- {
			if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
				return err
			}
			directory := directories[i]
			_, current, err := app.liveAppsDirectory(ctx, d, id, directory.path)
			if err != nil {
				return err
			}
			if current != directory.revision {
				return errLiveMediaChanged
			}
		}
		return app.liveAppsFolderCurrent(ctx, d)
	})
}

// 先列完目录再发压缩包响应，目录读取失败时仍能返回错误。
func (app *application) liveAppsFolderPlan(ctx context.Context, d *device, id, dir, top, revision string, items []liveAppsItem) ([]liveAppsFolderDirectory, []liveAppsFolderMember, error) {
	var directories []liveAppsFolderDirectory
	var members []liveAppsFolderMember
	var visit func(string, string, []liveAppsItem) error
	visit = func(currentDir, currentRevision string, children []liveAppsItem) error {
		if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
			return err
		}
		directories = append(directories, liveAppsFolderDirectory{currentDir, currentRevision})
		for _, item := range children {
			if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
				return err
			}
			relative := item.Path
			if dir != "" {
				if !strings.HasPrefix(relative, dir+"/") {
					return errLiveAppsData
				}
				relative = strings.TrimPrefix(relative, dir+"/")
			}
			modified, err := time.Parse(time.RFC3339Nano, item.Modified)
			if err != nil {
				return err
			}
			header, err := appFolderZIPHeader(top+"/"+relative, item.Kind == "directory", modified)
			if err != nil {
				return err
			}
			members = append(members, liveAppsFolderMember{item, header})
			if item.Kind == "directory" {
				childItems, childRevision, err := app.liveAppsDirectory(ctx, d, id, item.Path)
				if err != nil {
					return err
				}
				if err := visit(item.Path, childRevision, childItems); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(dir, revision, items); err != nil {
		return nil, nil, err
	}
	return directories, members, nil
}

func (app *application) writeLiveAppFolderFile(ctx context.Context, d *device, id string, archive *zip.Writer, member liveAppsFolderMember) error {
	metadata, err := app.liveAppStat(ctx, d, id, member.item.Path)
	if err != nil {
		return err
	}
	// 分开秒和纳秒，避免将 uint64 时间戳转成 UnixNano 时溢出。
	ns, err := strconv.ParseUint(metadata.ModifiedNS, 10, 64)
	if err != nil {
		return err
	}
	modified := time.Unix(int64(ns/1_000_000_000), int64(ns%1_000_000_000))
	if metadata.Size != member.item.Size || !modified.Equal(member.header.Modified) {
		return errLiveMediaChanged
	}
	if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
		return err
	}
	reader, closeRead, err := app.openLiveAppRange(ctx, d, id, member.item.Path, metadata, 0, metadata.Size)
	if err != nil {
		return err
	}
	defer closeRead() // Wait for helper exit before the next member/lease release.
	if err := app.liveAppsFolderCurrent(ctx, d); err != nil {
		return err
	}
	writer, err := archive.CreateHeader(member.header)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(writer, reader, metadata.Size); err != nil {
		return err
	}
	// EOF 同时确认辅助程序正常退出，零字节文件也要检查。
	if err := liveMediaEOF(reader); err != nil {
		return err
	}
	return app.liveAppsFolderCurrent(ctx, d)
}
