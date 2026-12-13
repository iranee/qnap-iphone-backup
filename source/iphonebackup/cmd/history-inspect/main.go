package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"iphonebackup/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, app.InspectHistoryWork); err != nil {
		fmt.Fprintln(os.Stderr, "核验失败："+err.Error())
		os.Exit(1)
	}
}

type inspectFunc func(context.Context, string, string, string, string, io.Writer) error

func run(ctx context.Context, args []string, out, errOut io.Writer, inspect inspectFunc) error {
	flags := flag.NewFlagSet("history-inspect", flag.ContinueOnError)
	// flag 默认错误会复述用户输入；改用不包含路径或设备信息的中文错误。
	flags.SetOutput(io.Discard)
	udid := flags.String("udid", "", "备份目录对应的 UDID（必填）")
	parent := flags.String("parent", "", "包含 UDID 目录的绝对父路径（必填）")
	sqlite := flags.String("sqlite", "", "私有 sqlite 可执行文件的绝对路径（必填）")
	plistutil := flags.String("plistutil", "", "plistutil 可执行文件的绝对路径（必填）")
	timeout := flags.Duration("timeout", 6*time.Hour, "核验时限，例如 6h、30m（必须大于零）")
	flags.Usage = func() {
		fmt.Fprintln(errOut, "用法：history-inspect -udid UDID -parent 绝对父路径 -sqlite 绝对工具路径 -plistutil 绝对可执行路径 [-timeout 6h]")
		fmt.Fprintln(errOut, "仅核验清单结构及对象存在且可打开；不读取对象内容、不校验对象 SHA、不证明全内容可还原。来源须保持静止。")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errors.New("命令参数无效，请使用 -h 查看用法")
	}
	if flags.NArg() != 0 {
		return errors.New("不接受位置参数，请使用 -h 查看用法")
	}
	if *udid == "" || *parent == "" || *sqlite == "" || *plistutil == "" {
		return errors.New("必须指定 -udid、-parent、-sqlite 和 -plistutil")
	}
	if *timeout <= 0 {
		return errors.New("timeout 必须大于零")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	return inspect(ctx, *udid, *parent, *sqlite, *plistutil, out)
}
