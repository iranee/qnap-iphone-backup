# 第三方组件和商标说明

本项目自己的代码按 AGPL-3.0-only 发布，全文在 [LICENSE](LICENSE)，上游的版权声明在 [NOTICE](NOTICE)。这份文件说另外两件事：安装包里带了哪些别人的组件、它们各用什么许可证，以及项目名称和商标的使用范围。

## 随安装包分发的组件

下面这些组件和主程序一起装到 NAS 上。它们沿用各自的许可证，不会因为和本项目放在一起就变成 AGPL。

### 从源码编译的原生组件

| 组件 | 上游 | 固定版本 | 许可证 | 本项目的改动 |
| --- | --- | --- | --- | --- |
| libplist | https://github.com/libimobiledevice/libplist | `32428aba` | LGPL-2.1-or-later | 无 |
| libimobiledevice-glue | https://github.com/libimobiledevice/libimobiledevice-glue | `da770a76` | LGPL-2.1 | 1 个补丁 |
| libusbmuxd | https://github.com/libimobiledevice/libusbmuxd | `93eb168b` | LGPL-2.1 | 无 |
| libtatsu | https://github.com/libimobiledevice/libtatsu | `60a39f36` | LGPL-2.1 | 无 |
| libimobiledevice（含 `idevicebackup2`） | https://github.com/libimobiledevice/libimobiledevice | `9d5151f2` | LGPL-2.1 | 9 个补丁 |
| libgeneral | https://github.com/tihmstar/libgeneral | `81e46367` | LGPL-2.1 | 无 |
| libusb | https://github.com/libusb/libusb | v1.0.26 | LGPL-2.1-or-later | 无 |
| usbmuxd | https://github.com/libimobiledevice/usbmuxd | `79c8b38d` | GPL-2.0 或 GPL-3.0 | 改了 5 个文件，新写 4 个 |
| usbmuxd2 | https://github.com/tihmstar/usbmuxd2 | `744c46fc` | LGPL-3.0 | 1 个补丁 |
| netmuxd | https://github.com/jkcoxson/netmuxd | `ac8da974` | LGPL-2.1-only | 3 个补丁 |
| SQLite | https://sqlite.org | 3.50.4 | 公有领域 | 无 |

表里的版本号是提交号的前 8 位。完整的提交号、下载地址和 SHA-256 记在 `source/native/sources.lock.json`，怎么编译见 [docs/BUILD.md](docs/BUILD.md)。

### 补丁

补丁放在 `source/iphonebackup/third_party/patches/` 下以组件命名的文件夹里。

libimobiledevice-glue：

- `linux-tcp-autotuning.patch`：Linux 上不再给 TCP 连接设固定的 128 KiB 收发缓冲区，交给内核自动调节，Wi-Fi 备份的速度不再被它卡住。

libimobiledevice：

- `mobilebackup2-hello-cleanup.patch`：修正备份服务发送 Hello 失败时同一块内存被释放两次的问题。
- `backup-activity-records.patch`：备份时可以记录协议活动次数和阶段，用来判断是不是长时间没有动静。
- `backup-client-initialization.patch`：备份服务、通知服务和文件服务初始化失败时如实报错并释放资源。备份和恢复遇到通知服务或文件服务连不上会直接结束。
- `backup-handshake-diagnostics.patch`：备份时可以按阶段输出握手诊断信息，不含用户数据，设了 `IOSBK_BACKUP_DIAG=1` 才输出。
- `backup-operation-records.patch`：备份时可以记录操作步骤，默认不开。
- `backup-prepare-gate.patch`：备份时设备开始传文件之前先停下，等主程序把这次备份的目录准备好再继续，默认不开。
- `backup-transfer-records.patch`：备份时可以记录传输量，界面上的进度和速度靠它。
- `restore-preserve-files.patch`：恢复时把要覆盖或删除的备份文件挪到隔离目录留着，不直接删。
- `snapshot-copy-replace.patch`：备份时复制文件改成先移走旧文件名再新建，不在原文件上改写，免得动到和历史版本共用的文件。

usbmuxd2：

- `client-disconnect-exception.patch`：修正客户端断开时的异常处理。

netmuxd：

- `observability.patch`：多输出一些运行日志。
- `heartbeat-reconnect-after-sleep.patch`：手机睡眠后心跳能重新连上。
- `restore-helper-binaries.patch`：把 `passthrough` 和 `add_device` 两个辅助程序重新加进编译。

usbmuxd 的改动不是补丁，是 `source/iphonebackup/tools/native-usbmuxd/` 里的源文件，编译时盖在上游源码上。

### 静态链接进去的库

原生工具在 Alpine 里用 musl 静态链接，下面这些库来自 Alpine 的软件包，编进了可执行文件：OpenSSL（Apache-2.0）、curl、zlib、musl（MIT），以及 nghttp2、c-ares、brotli、zstd、libidn2、libpsl 和 libunistring。Go 标准库、Rust 标准库和 GCC 运行库也编进了各自的程序。

它们的许可证原文在 `shared/licenses/` 里，每个项目一个 txt，文件名就是项目名。

### netmuxd 的 Rust 依赖

netmuxd 一共依赖 245 个 Rust 包。包名、版本和各自声明的许可证列在 `source/iphonebackup/third_party/netmuxd-cargo-licenses.tsv`，许可证原文同样在 `shared/licenses/` 里，按包名命名。

### 替换 LGPL 的库

LGPL 的库是静态链接的。想换成自己编译的版本，先按 [docs/BUILD.md](docs/BUILD.md) 的第二步编译，`source/native/relink/` 下会生成静态库和目标文件，用它们重新链接。

### 网页界面里的组件

- libheif-js 1.23.5，用来在浏览器里解码 HEIC 照片。包装层是 MIT，里面的 libheif 和 libde265 是 LGPL-3.0。`libheif-bundle.js` 是 npm 包里的原文件，没有改过，构建前取回到 `shared/webui/js/vendor/libheif-1.23.5/`；对应的源码地址记在 `source/native/heic-decoder/sources.json`。
- 设备型号名称和机身颜色数据取自 AppleDB（MIT）。
- 搜索 App 用的拼音表由 ICU 72.1 的汉字转写规则生成，只有数据，适用 Unicode 的数据文件许可。

网页界面用到的其他第三方内容和许可证原文，都写在 `shared/webui/third-party-notices.txt`。

### 只在打包时用到

QNAP 的 [QDK](https://github.com/qnap-dev/QDK) 2.5.3（GPL）用来生成 QPKG，它本身不进安装包。

## 商标和项目名称

“iOS Backup”是上游项目 [razeencheng/iosbackup](https://github.com/razeencheng/iosbackup) 的名字。本项目是它的修改版，由我们独立维护，不是上游的官方发布，也没有得到上游的认证或背书。AGPL 许可证授予的是代码的使用权，不包括上游的项目名称和 Logo。上游的商标说明原文随安装包放在 `shared/licenses/TRADEMARKS.txt`。

你可以如实说明自己使用、修改了本项目，或者在它的基础上做了开发。再分发修改版的时候，请标明这是修改过的版本，保留原有的版权和许可证声明，并提供对应的源码。

Apple、iOS、iPadOS、iPhone 和 iPad 是 Apple Inc. 的商标，QNAP 和 QTS 是 QNAP Systems, Inc. 的商标。本项目和这两家公司没有隶属、赞助或背书关系，提到这些名字只是为了说明它能配合哪些设备和系统使用。其他商标归各自的所有者。
