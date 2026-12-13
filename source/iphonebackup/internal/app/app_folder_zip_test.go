package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAppFolderZIPHeader(t *testing.T) {
	for _, name := range []string{"", ".", "..", "/absolute", "a/../b", "a/./b", "a//b", "a/", "a\\b", "C:/file", "a:x", "a\x00b", "a\x7fb", "a\xff"} {
		if _, err := appFolderZIPHeader(name, false, time.Time{}); err == nil {
			t.Errorf("unsafe name accepted: %q", name)
		}
	}
	for _, directory := range []bool{false, true} {
		h, err := appFolderZIPHeader("文件夹/资料", directory, time.Unix(1700000000, 0))
		if err != nil || h.Mode().IsDir() != directory || h.Modified.Unix() != 1700000000 {
			t.Fatalf("header: %+v %v", h, err)
		}
		if directory && (h.Name != "文件夹/资料/" || h.Method != zip.Store) || !directory && (h.Name != "文件夹/资料" || h.Method != zip.Deflate) {
			t.Fatalf("header type: %+v", h)
		}
	}
}

func TestAppFolderZIPResponse(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(method, "/folder", nil)
			called := false
			streamAppFolderZIP(w, r, r.Context(), "中文文件夹.zip", func(z *zip.Writer) error {
				called = true
				h, err := appFolderZIPHeader("中文文件夹/资料.txt", false, time.Time{})
				if err != nil {
					return err
				}
				out, err := z.CreateHeader(h)
				if err != nil {
					return err
				}
				_, err = io.WriteString(out, "完整内容")
				return err
			})
			disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
			if err != nil || disposition != "attachment" || params["filename"] != "中文文件夹.zip" || w.Header().Get("Content-Type") != "application/zip" || w.Header().Get("Accept-Ranges") != "none" || w.Header().Get("Content-Length") != "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal(w.Header(), err)
			}
			if method == http.MethodHead {
				if called || w.Body.Len() != 0 {
					t.Fatal("HEAD wrote archive")
				}
				return
			}
			z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
			if err != nil || len(z.File) != 1 || z.File[0].Name != "中文文件夹/资料.txt" {
				t.Fatalf("archive: %+v %v", z, err)
			}
			f, err := z.File[0].Open()
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			data, err := io.ReadAll(f)
			if err != nil || string(data) != "完整内容" {
				t.Fatal(string(data), err)
			}
		})
	}
}

func TestAppFolderZIPFailureNeverClosesArchive(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/folder", nil)
		ctx, cancel := context.WithCancel(r.Context())
		func() {
			defer func() {
				if got := recover(); got != http.ErrAbortHandler {
					t.Fatalf("expected aborted response, got %v", got)
				}
			}()
			streamAppFolderZIP(w, r, ctx, "folder.zip", func(z *zip.Writer) error {
				out, err := z.Create("folder/a.txt")
				if err != nil {
					return err
				}
				if _, err := io.WriteString(out, "partial"); err != nil {
					return err
				}
				if cancelRequest {
					cancel()
					return nil
				}
				return errors.New("source read failed")
			})
		}()
		cancel()
		if _, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err == nil {
			t.Fatal("failed response contains a complete ZIP")
		}
	}
}
