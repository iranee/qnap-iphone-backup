package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 子进程仅检查独立 CLI 的必填参数、转发和帮助，不接触应用配置。
func TestHistoryRegisterCLIChild(t *testing.T) {
	encoded := os.Getenv("IPHONEBACKUP_REGISTER_CLI_CHILD_ARGS")
	if encoded == "" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(encoded), &args); err != nil {
		t.Fatal(err)
	}
	os.Args = append([]string{os.Args[0]}, args...)
	main()
	os.Exit(0)
}

func TestHistoryRegisterCLIPlistutil(t *testing.T) {
	dir := t.TempDir()
	nonexecutable := filepath.Join(dir, "PRIVATE-nonexecutable")
	if err := os.WriteFile(nonexecutable, []byte("PRIVATE"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"required", nil, 2, "请指定 -plistutil"},
		{"relative", []string{"-plistutil", "PRIVATE-relative"}, 1, "必须用 plistutil"},
		{"absent", []string{"-plistutil", filepath.Join(dir, "PRIVATE-absent")}, 1, "指定的 plistutil"},
		{"nonexecutable", []string{"-plistutil", nonexecutable}, 1, "指定的 plistutil"},
		{"directory", []string{"-plistutil", dir}, 1, "指定的 plistutil"},
		{"help", []string{"-h"}, 0, "绝对路径（必填）"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestHistoryRegisterCLIChild$")
			cmd.Env = append(os.Environ(), "IPHONEBACKUP_REGISTER_CLI_CHILD_ARGS="+string(args))
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err = cmd.Run()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			output := stdout.String() + stderr.String()
			if code != tc.code || !strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), "plistutil") || strings.Contains(output, "PRIVATE") || strings.Contains(output, dir) || strings.Contains(output, "候选登记已生成") {
				t.Fatalf("unsafe or incorrect CLI result: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
		})
	}
}
