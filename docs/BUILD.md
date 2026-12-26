# 构建说明

这份文档讲怎样从本仓库的源码做出 QPKG 安装包。仓库里放的是本项目自己写的和改过的代码、补丁、版本锁定文件、构建脚本和许可证原文；与上游逐字节相同的源码、测试、补丁和网页组件也一并存放，上游删库也不影响构建。体积大的依赖源码包只记录地址、固定版本和 SHA-256，清单见文末的“上游来源”。编译工具链和 QDK 也按下面的说明自己获取。

下文的路径都相对仓库根目录。

## 产物

| 产物 | 位置 | 说明 |
| --- | --- | --- |
| Go 主程序 | `x86_64/bin/iphonebackup` | 静态链接，只依赖 Go 标准库 |
| 原生工具 | `x86_64/tools/*`、`x86_64/bin/idevicemedia` | musl 静态链接的 C 和 Rust 程序 |
| 安装包 | `build/iPhoneBackup_<版本>_x86_64.qpkg` | QDK 打出的 QPKG |
| 源码包 | `build/iPhoneBackup_<版本>_source.tar.gz` | 默认不生成，设 `IPHONEBACKUP_SOURCE_ARCHIVE=1` 时才有 |
| 校验文件 | `build/SHA256SUMS` | 以上产物的 SHA-256 |

所有可执行文件的目标都是 x86_64 Linux，要求是小端 ELF64、没有动态解释器（`PT_INTERP`）、没有动态库依赖（`DT_NEEDED`）。`tools/audit-static.py` 会逐个检查，打包前必须通过。

## 环境要求

| 用途 | 要求 |
| --- | --- |
| 编译 Go 主程序 | Go 1.27.4，任意能交叉编译到 linux/amd64 的系统 |
| 编译原生工具 | x86_64 Linux，Python 3.12 或更高，`tar`，`unshare`（需要允许非特权用户命名空间），能访问外网 |
| 打包 | x86_64 Linux，`bash`，`python3`，`rsync`（须位于 `/usr/bin/rsync`），`sha256sum`，QDK 2.5.3 |

打包用的临时目录必须在能保存 Unix 权限位的文件系统上。脚本会自检，不满足时用 `TMPDIR` 指到别的目录。

## 需要自己准备的东西

1. **Go 工具链**。版本 1.27.4，从 Go 官方网站获取。
2. **QDK 2.5.3**。下载地址和 SHA-256 记录在 `source/qdk-2.5.3/source.json`，仓库里只有这一个记录文件。校验后解开这个 deb 包：
   - 把其中的 QDK 目录内容（`bin/qbuild`、`scripts/`、`template/`、`qdk.conf`）放到 `source/qdk-2.5.3/`，或者放在别处，用环境变量 `IPHONEBACKUP_QDK_DIR` 把那个目录告诉 `build.sh`；
   - `qpkg_encrypt` 是只在打包机上使用的工具，不进安装包。把它所在目录的绝对路径通过环境变量 `QDK_HOST_BIN` 告诉 `build.sh`。它的 SHA-256 也记录在 `source.json` 里。
3. **原生组件的源码**。不用手动下载。`tools/build-native.py` 会按 `source/native/sources.lock.json` 里的地址把各个源码包取到 `source/native/archives/`，并逐个核对 SHA-256，对不上就停止。
4. **musl 构建环境**。同样由 `tools/build-native.py` 准备：它下载固定版本的 Alpine minirootfs（地址和 SHA-256 写在脚本开头），在其中用 `apk` 安装编译器、Rust、OpenSSL 和 curl 等静态库。整个过程在指定的工作目录里进行，不改动宿主系统。
5. **Rust 依赖**。netmuxd 按源码里的 `Cargo.lock` 用 `--locked` 构建。需要离线构建时可以先做 `cargo vendor`，源替换的写法见 `source/native/cargo-config.toml`，`Cargo.lock` 的校验值见 `source/native/materials.lock.json`。
6. **CA 证书包**。一份 PEM 格式的根证书包，放到 `x86_64/etc/ca-certificates.crt`。服务脚本通过 `SSL_CERT_FILE` 让程序使用它。
7. **HEIC 解码库**。`libheif-bundle.js` 是 npm 上 libheif-js 1.23.5 的原包文件，没有改动，不需要重新编译，已随仓库存放。它及其上游源码的地址、提交号和 SHA-256 记录在 `source/native/heic-decoder/sources.json`。

## 准备：内嵌网页镜像

```sh
cp -R shared/webui source/iphonebackup/internal/app/webui
```

主程序把网页内嵌进二进制，编译和测试用的是 `source/iphonebackup/internal/app/webui/` 这份镜像，从 `shared/webui/` 复制即可，不需要联网。

iosbackup 里没有改动的 Go 源码、测试、补丁和 `libheif-bundle.js` 已随仓库存放，与上游逐字节相同，清单和 SHA-256 在 `tools/fetch-upstream.json`。仓库只存放实际用到的上游文件，`tools/fetch-upstream.py` 的三种用法也都只处理清单里列出的文件。

```sh
# 核对清单里的文件，缺的按清单补齐，与清单不符的只报告不覆盖
python3 tools/fetch-upstream.py
# 同步到上游新版本：先预览，确认后加 --apply
python3 tools/fetch-upstream.py update iosbackup <完整提交号> <版本号>
python3 tools/fetch-upstream.py update iosbackup <完整提交号> <版本号> --apply
# 把新放进仓库、与上游当前版本相同的文件登记进清单
python3 tools/fetch-upstream.py add iosbackup source/iphonebackup/<上游路径>
```

同步时，上游改过而本地没动的文件换成新版。本地改过的文件不覆盖，移出清单并列出来等手工合并。上游已经删除的文件保留在本地，也移出清单。上游新增的文件不会自动取回，要用哪个就放进仓库后用 `add` 登记。已经下载好压缩包或解开了目录时，加 `--from <路径>` 就不用联网。同步之后要重新测试。

后面三步都要先做完这一步。

## 第一步：编译 Go 主程序

在 `source/iphonebackup/` 目录下执行，环境变量和参数如下：

```sh
cd source/iphonebackup

GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 GOTOOLCHAIN=local \
go build -trimpath \
  -ldflags "-s -w \
    -X iphonebackup/internal/buildinfo.Version=<版本号> \
    -X iphonebackup/internal/buildinfo.BuildDate=<YYYY-MM-DD> \
    -X iphonebackup/internal/buildinfo.Commit=3faf5b9b95384a151ea818b5849ec7e1275e9019 \
    -X iphonebackup/internal/buildinfo.Description=QNAP-x86_64-static-build" \
  -o ../../x86_64/bin/iphonebackup ./cmd/iphonebackup

GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
```

说明：

- `<版本号>` 取 `qpkg.cfg` 里的 `QPKG_VER`，形如 `1.229`。
- `Commit` 是本项目所基于的上游提交，不是本仓库的提交。
- 模块没有第三方 Go 依赖，`go.sum` 为空，构建时不需要联网。
- 网页资源不嵌入主程序，运行时从安装目录的 `webui/` 读取。`shared/webui/` 就是随包发布的那一份。
- `tools/build-go.ps1` 是同一套参数的 PowerShell 写法，用 `-Go <go 可执行文件路径>` 指定编译器，并会先核对 `shared/webui/` 与 `source/native-webui-manifest.json` 是否一致。

如果你分发的是自己修改过的版本，请再加一个参数，把应用里显示的源码地址指到你自己的仓库：

```
-X iphonebackup/internal/buildinfo.SourceURL=<你的源码仓库地址>
```

这个地址会出现在 `/api/version` 的 `source_url` 字段和页面的源码链接里。AGPL 第 13 条要求通过网络使用程序的人能拿到对应源码，这里就是入口。

## 第二步：编译原生工具

构建日志、测试程序和审计结果会写到仓库根目录的 `verification/` 下，目录不存在时脚本会自己建。执行：

```sh
python3 tools/build-native.py --work <构建工作目录>
```

- `--work` 指向一个空目录，用来放 minirootfs 和中间文件，请放在仓库之外。
- 加 `--prepare-only` 时只下载并校验源码、准备构建环境，不开始编译。
- 脚本进入构建环境后调用 `tools/build-native.sh`，主要参数是：
  - C/C++：`CC='gcc -static'`、`CFLAGS='-O2 -march=x86-64 -mtune=generic -fPIC'`、`LDFLAGS='-static'`，各库用 `--disable-shared --enable-static` 配置；
  - Rust：`RUSTFLAGS='-C target-feature=+crt-static -C target-cpu=x86-64'`，`cargo build --release --locked --target x86_64-alpine-linux-musl --bins`；
  - SQLite 命令行：`-DSQLITE_OMIT_LOAD_EXTENSION -DSQLITE_ENABLE_COLUMN_METADATA -DSQLITE_ENABLE_FTS5 -DSQLITE_ENABLE_JSON1`。
- 编译前会按固定顺序打上 `source/iphonebackup/third_party/patches/` 下的补丁。
- `source/iphonebackup/tools/` 里的 C 源码是本项目自己的辅助程序和对 usbmuxd 的修改文件，在同一步里编译。

这一步结束后会得到：

- `x86_64/tools/` 下的 `idevice_id`、`idevicepair`、`ideviceinfo`、`idevicebackup2`、`ideviceassertion`、`idevicewifi`、`iproxy`、`plistutil`、`sqlite3`、`usbmuxd`、`usbmuxd-private`、`netmuxd`、`add_device`、`passthrough`；
- `x86_64/bin/idevicemedia`；
- `source/native/relink/`，供别人替换 LGPL 库后重新链接。其中 `lib/` 是静态库，`idevicebackup2/` 是 `idevicebackup2` 的目标文件和 `config.h`，`include/` 是这些库的头文件，取自上游源码包，没有改动。整个目录由这一步生成，仓库里不带。这些库（libplist、libusb、libusbmuxd、libimobiledevice、libimobiledevice-glue、libtatsu、libgeneral）各自的许可证原文在 `shared/licenses/` 里同名的 txt 中；
- `verification/static-audit.json`，静态检查的结果。

## 第三步：打包

```sh
QDK_HOST_BIN=<qpkg_encrypt 所在目录的绝对路径> sh build.sh
```

`build.sh` 做的事情依次是：

1. 确认 QDK、`qpkg_encrypt`、`rsync` 和工程文件齐全；
2. 运行 `tools/audit-static.py`，检查 `x86_64/` 下的程序都是静态 x86_64 可执行文件；
3. 读取 `qpkg.cfg` 的 `QPKG_VER`。`build/` 下已有同版本产物时拒绝覆盖，需要先改版本号并重新编译主程序；
4. 把 `qpkg.cfg`、`package_routines`、`icons/`、`shared/`、`x86_64/` 复制到临时目录，权限统一设为 0755；
5. 复制一份 QDK 到临时目录，用 `tools/qdk_patch.py` 给这份副本打补丁（让安装失败能被正确报告），仓库里的 QDK 不受影响；
6. 在干净的环境变量下运行 `qbuild --gzip`；
7. 把 `.qpkg` 复制到 `build/`，生成 `SHA256SUMS`。

可用的环境变量：

| 变量 | 作用 |
| --- | --- |
| `QDK_HOST_BIN` | `qpkg_encrypt` 所在目录，须为绝对路径 |
| `IPHONEBACKUP_QDK_DIR` | 解开后的 QDK 2.5.3 目录，不设时用 `source/qdk-2.5.3/` |
| `IPHONEBACKUP_FULL_PACKAGE=0` | 安装包里不带 `shared/licenses/`，只适合在自己的设备上测试 |
| `IPHONEBACKUP_SOURCE_ARCHIVE=1` | 另外生成一份源码包 |
| `TMPDIR` | 临时构建目录的位置 |

什么都不设时，`build/` 下只有安装包和 `SHA256SUMS`，安装包里带许可证文件。发布时上传这个安装包，源码以本仓库为准。

## 发布前的检查

- `build/SHA256SUMS` 里的值与实际文件一致。
- 安装包里有 `shared/licenses/`。
- 主程序的 `SourceURL` 指向能拿到这一版源码的地址。
- 仓库里已经是这一版的源码、补丁和锁定文件。
- 仓库里没有个人信息、内部记录和测试日志。
- `version.json` 已按 [UPDATE.md](UPDATE.md) 更新。

## 上游来源

本仓库直接取用源码或原包的开源项目列在下面。iosbackup 里没有改动的源码、测试、补丁和 `libheif-bundle.js` 已随仓库存放，清单和 SHA-256 在 `tools/fetch-upstream.json`；其余体积大的源码包只记录地址和固定版本，构建时下载。

通过 Alpine 软件包静态链接进来的库（OpenSSL、curl、zlib、musl 等）不在这张表里，它们的许可证原文在 `shared/licenses/` 里以各自项目命名的 txt 中（如 `openssl.txt`、`curl.txt`）。

原生组件的源码包由 `tools/build-native.py` 下载并逐个核对 SHA-256。准确的下载地址和校验值在表后“记录文件”指出的文件里。

| 项目 | 上游地址 | 固定版本 | 许可 | 本仓库里与它有关的内容 |
| --- | --- | --- | --- | --- |
| iosbackup（本项目的基础） | https://github.com/razeencheng/iosbackup | v1.6.1，提交 `3faf5b9b95384a151ea818b5849ec7e1275e9019` | AGPL-3.0-only | `source/iphonebackup/`：在它之上修改和新增的 Go 程序，没有改动的文件也随仓库存放；修改说明见 `source/iphonebackup/QNAP-MODIFICATIONS.txt` |
| libplist | https://github.com/libimobiledevice/libplist | 提交 `32428abacb909988e8e960a8845a6430b17b6a60` | LGPL-2.1-or-later | 无 |
| libimobiledevice-glue | https://github.com/libimobiledevice/libimobiledevice-glue | 提交 `da770a7687f35fbb981db4d7b47b1b032cd5c2c7` | LGPL-2.1 | 1 个补丁，在 `source/iphonebackup/third_party/patches/libimobiledevice-glue/`，是 iosbackup 原有的 |
| libusbmuxd | https://github.com/libimobiledevice/libusbmuxd | 提交 `93eb168bf6b07472d17781328c21df0c60300524` | LGPL-2.1 | 无 |
| libtatsu | https://github.com/libimobiledevice/libtatsu | 提交 `60a39f36d719344360ec2e87563ed43f61f0530f` | LGPL-2.1 | 无 |
| libimobiledevice | https://github.com/libimobiledevice/libimobiledevice | 提交 `9d5151f2200f7cc52a2c243df30106b71dfca429` | LGPL-2.1 | 9 个补丁，在 `source/iphonebackup/third_party/patches/libimobiledevice/`，其中 4 个是 iosbackup 原有的 |
| libgeneral | https://github.com/tihmstar/libgeneral | 提交 `81e4636784f1bc3fda6a90911fc15bf529975577` | LGPL-2.1 | 无 |
| libusb | https://github.com/libusb/libusb | v1.0.26 | LGPL-2.1-or-later | 无 |
| usbmuxd | https://github.com/libimobiledevice/usbmuxd | 提交 `79c8b38d1488a6b07e1e68f39d8caec3f1a45622` | GPL-2.0 或 GPL-3.0 | `source/iphonebackup/tools/native-usbmuxd/`：5 个改过的文件和 4 个新写的文件，编译时盖在上游源码上 |
| usbmuxd2 | https://github.com/tihmstar/usbmuxd2 | 提交 `744c46fc7faf61ed87b38bc97b1ac793d50e163d` | LGPL-3.0 | 1 个补丁，在 `source/iphonebackup/third_party/patches/usbmuxd2/`，是 iosbackup 原有的 |
| netmuxd | https://github.com/jkcoxson/netmuxd | 提交 `ac8da97420c2ab1f05efcf62b3c7aa0f9c596336` | LGPL-2.1-only | 3 个补丁，在 `source/iphonebackup/third_party/patches/netmuxd/`，都是 iosbackup 原有的；Rust 依赖的许可清单 |
| SQLite | https://sqlite.org/2025/sqlite-amalgamation-3500400.zip | 3.50.4 | 公有领域 | 无 |
| libheif-js | https://registry.npmjs.org/libheif-js/-/libheif-js-1.23.5.tgz | 1.23.5 | LGPL-3.0 | 网页资源里的 `libheif-bundle.js`，是 npm 包里的原文件，随仓库存放 |
| QDK | https://github.com/qnap-dev/QDK | 2.5.3 | GPL | 只在打包时使用，不进安装包；`tools/qdk_patch.py` 在临时副本上打补丁 |

记录文件：

- 原生组件（libplist 到 SQLite 这 11 项）：`source/native/sources.lock.json`；
- libheif-js 以及它所含的 libheif、libde265、Emscripten 的源码地址：`source/native/heic-decoder/sources.json`；
- QDK：`source/qdk-2.5.3/source.json`。包内的 `COPYING` 是 GPL 第 2 版，`copyright` 文件写的是第 3 版，两份都照原样收在 `shared/licenses/QDK.txt`；
- 各项目的许可证原文：`shared/licenses/`（每个项目一个 txt，没有子文件夹）和 `source/iphonebackup/third_party/licenses/`。

`source/native/relink/include/` 下的头文件在各上游源码包里的位置：

| 项目 | 源码包里的位置 | 放到 `include/` 下的位置 |
| --- | --- | --- |
| libplist | `include/plist/` | `plist/` |
| libimobiledevice-glue | `include/libimobiledevice-glue/` | `libimobiledevice-glue/` |
| libimobiledevice | `include/libimobiledevice/` | `libimobiledevice/` |
| libusbmuxd | `include/usbmuxd.h`、`include/usbmuxd-proto.h` | 直接放在 `include/` 下 |
| libtatsu | `include/libtatsu/` | `libtatsu/` |
| libusb | `libusb/libusb.h` | `libusb-1.0/libusb.h` |
| libgeneral | `include/libgeneral/` | `libgeneral/`，其中 `ByteOrder.hpp` 和 `macros.h` 由同目录的 `.in` 模板在配置时生成 |
