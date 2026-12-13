package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHistoryInspectCLIArguments(t *testing.T) {
	base := []string{"-udid", "SYNTHETIC", "-parent", "/synthetic/parent", "-sqlite", "/synthetic/sqlite", "-plistutil", "/synthetic/plistutil"}
	for _, tc := range []struct {
		name string
		args []string
		want time.Duration
	}{
		{"default", base, 6 * time.Hour},
		{"override", append(append([]string{}, base...), "-timeout", "30m"), 30 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			called := false
			err := run(context.Background(), tc.args, &out, &stderr, func(ctx context.Context, udid, parent, sqlite, plistutil string, writer io.Writer) error {
				called = true
				if udid != "SYNTHETIC" || parent != "/synthetic/parent" || sqlite != "/synthetic/sqlite" || plistutil != "/synthetic/plistutil" || writer != &out {
					t.Fatal("flags or writer not forwarded")
				}
				deadline, ok := ctx.Deadline()
				left := time.Until(deadline)
				if !ok || left > tc.want || left < tc.want-time.Second {
					t.Fatalf("wrong deadline: %v", left)
				}
				return nil
			})
			if err != nil || !called || out.Len() != 0 || stderr.Len() != 0 {
				t.Fatalf("run: called=%t err=%v", called, err)
			}
		})
	}
}

func TestHistoryInspectCLIRejectsArguments(t *testing.T) {
	base := []string{"-udid", "SYNTHETIC", "-parent", "/synthetic/parent", "-sqlite", "/synthetic/sqlite", "-plistutil", "/synthetic/plistutil"}
	for _, args := range [][]string{
		nil,
		base[:len(base)-2], // 不再兼容缺少显式 plistutil 的旧命令。
		{"-udid", "SYNTHETIC", "-parent", "/synthetic/parent"},
		{"-unknown", "PRIVATE"},
		append(append([]string{}, base...), "-timeout", "PRIVATE"),
		append(append([]string{}, base...), "-timeout", "0"),
		append(append([]string{}, base...), "-timeout", "-1s"),
		append(append([]string{}, base...), "PRIVATE"),
	} {
		var out, stderr bytes.Buffer
		err := run(context.Background(), args, &out, &stderr, func(context.Context, string, string, string, string, io.Writer) error {
			t.Fatal("invalid flags invoked inspector")
			return nil
		})
		if err == nil || strings.Contains(err.Error(), "PRIVATE") || out.Len() != 0 || strings.Contains(stderr.String(), "PRIVATE") {
			t.Fatalf("invalid arguments not safely rejected: %v", err)
		}
	}
}

func TestHistoryInspectCLIHelp(t *testing.T) {
	var out, stderr bytes.Buffer
	err := run(context.Background(), []string{"-h"}, &out, &stderr, nil)
	if err != nil || out.Len() != 0 || !strings.Contains(stderr.String(), "不证明全内容可还原") || !strings.Contains(stderr.String(), "-plistutil 绝对可执行路径") {
		t.Fatalf("help: %v %s", err, stderr.String())
	}
}

// 只作为本测试二进制的子进程运行真实 main，不启动应用或读取真实备份。
func TestHistoryInspectCLIChild(t *testing.T) {
	encoded := os.Getenv("IPHONEBACKUP_INSPECT_CLI_CHILD_ARGS")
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

func TestHistoryInspectCLISignals(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			parent := t.TempDir()
			tool := filepath.Join(parent, "blocking-synthetic-sqlite")
			if err := os.WriteFile(tool, []byte("#!/bin/sh\ntrap 'exit 130' INT TERM\nwhile :; do sleep 0.02; done\n"), 0700); err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(parent, "SYNTHETIC")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{
				"Manifest.db":    "SQLite format 3\x00synthetic",
				"Manifest.plist": `<plist><dict><key>IsEncrypted</key><false/></dict></plist>`,
				"Info.plist":     `<plist><dict/></plist>`,
				"Status.plist":   `<plist><dict><key>SnapshotState</key><string>finished</string></dict></plist>`,
			} {
				if err := os.WriteFile(filepath.Join(directory, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args, err := json.Marshal([]string{"-udid", "SYNTHETIC", "-parent", parent, "-sqlite", tool, "-plistutil", tool})
			if err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestHistoryInspectCLIChild$")
			cmd.Env = append(os.Environ(), "IPHONEBACKUP_INSPECT_CLI_CHILD_ARGS="+string(args))
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(stdout)
			started, readErr := reader.ReadString('\n')
			if readErr == nil {
				err = cmd.Process.Signal(sig)
			}
			rest, restErr := io.ReadAll(reader)
			waitErr := cmd.Wait()
			var exit *exec.ExitError
			if readErr != nil || restErr != nil || err != nil || !strings.Contains(started, `"event":"started"`) || !errors.As(waitErr, &exit) || exit.ExitCode() != 1 || !bytes.Contains(rest, []byte(`"reason":"cancelled"`)) || !strings.Contains(stderr.String(), "核验失败") || strings.Contains(stderr.String(), parent) {
				t.Fatalf("signal did not produce safe failed JSONL: read=%v/%v signal=%v wait=%v stdout=%s%s stderr=%s", readErr, restErr, err, waitErr, started, rest, stderr.String())
			}
		})
	}
}

func TestHistoryInspectCLIContext(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if canceled {
			cancel()
		}
		err := run(ctx, []string{"-udid", "SYNTHETIC", "-parent", "/synthetic", "-sqlite", "/synthetic/sqlite", "-plistutil", "/synthetic/plistutil", "-timeout", "1ms"}, io.Discard, io.Discard,
			func(ctx context.Context, _, _, _, _ string, _ io.Writer) error {
				<-ctx.Done()
				return ctx.Err()
			})
		cancel()
		want := context.DeadlineExceeded
		if canceled {
			want = context.Canceled
		}
		if !errors.Is(err, want) {
			t.Fatalf("context error not propagated: %v", err)
		}
	}
}
