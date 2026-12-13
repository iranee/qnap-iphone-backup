package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"iphonebackup/internal/app"
)

func main() {
	configs := flag.String("configs", "", "应用配置目录")
	store := flag.String("store", "", "指定历史库目录")
	work := flag.String("work", "", "指定未提交工作标识")
	check := flag.String("check", "", "完整清单核验结果文件")
	mode := flag.String("mode", "prepare", "prepare（默认）或 apply（离线保留原件发布）")
	candidate := flag.String("candidate", "", "apply：已审核候选目录的绝对路径")
	serviceBinary := flag.String("service-binary", "", "apply：本机主服务二进制的绝对路径；必须已停服")
	output := flag.String("output", "", "prepare：尚不存在的候选目录；apply：已存在的 JSONL 日志目录")
	plistutil := flag.String("plistutil", "", "plistutil 可执行文件的绝对路径（必填）")
	timeout := flag.Duration("timeout", 6*time.Hour, "封存检查/离线发布总时限")
	flag.Parse()
	if flag.NArg() != 0 || *timeout <= 0 || *plistutil == "" || (*mode != "prepare" && *mode != "apply") || (*mode == "prepare" && (*candidate != "" || *serviceBinary != "")) || (*mode == "apply" && (*candidate == "" || *serviceBinary == "" || *configs == "" || *store == "" || *work == "" || *check == "" || *output == "")) {
		fmt.Fprintln(os.Stderr, "参数无效：请指定 -plistutil 绝对可执行路径、明确的目录、工作标识与正数检查时限。")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	if *mode == "apply" {
		fmt.Println("离线发布：必须保持主服务停止；关闭两台设备自动备份并同步 last-good，保留全部原件，不删除、不回滚、不启停进程。")
		err := app.ApplyHistoryRegistration(ctx, app.HistoryRegistrationApplyOptions{Configs: *configs, Store: *store, WorkID: *work, Check: *check, Candidate: *candidate, Output: *output, Plistutil: *plistutil, ServiceBinary: *serviceBinary})
		if err != nil {
			fmt.Fprintln(os.Stderr, "发布未完成；保留现场，禁止自动重试/恢复，请检查输出目录 JSONL：", err)
			os.Exit(1)
		}
		fmt.Println("离线发布及读取校验完成；原件和逐步骤 JSONL 已保留，服务仍须保持停止等待后续审核。")
		return
	}
	fmt.Println("开始只读封存检查；仅在指定输出目录保存原登记副本和候选文件，不发布、不删除。")
	if err := app.PrepareHistoryRegistration(ctx, *configs, *store, *work, *check, *output, *plistutil); err != nil {
		fmt.Fprintln(os.Stderr, "准备未完成；保留所有已生成文件，未更改原登记：", err)
		os.Exit(1)
	}
	fmt.Println("候选登记已生成；原备份及原登记尚未修改，须另行审核后发布。")
}
