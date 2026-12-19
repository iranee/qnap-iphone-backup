#!/bin/sh
#
# build.sh - iPhoneBackup QPKG 构建脚本
# 在 x86_64 Linux 环境下运行：sh build.sh
#
set -e

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

info()  { printf "${GREEN}[INFO]${NC}  %s\n" "$1"; }
warn()  { printf "${YELLOW}[WARN]${NC}  %s\n" "$1"; }
error() { printf "${RED}[ERROR]${NC} %s\n" "$1" >&2; exit 1; }

dir=$(cd "$(dirname "$0")" && pwd)
cd "$dir"

QDK_PATH="${IPHONEBACKUP_QDK_DIR:-$dir/source/qdk-2.5.3}"
export QDK_PATH
[ -f "$QDK_PATH/bin/qbuild" ] || error "缺少 QDK 2.5.3；请按 source/qdk-2.5.3/source.json 获取官方包，解到 source/qdk-2.5.3，或用 IPHONEBACKUP_QDK_DIR 指定解开后的目录；不会安装系统工具"
info "qbuild 路径: $QDK_PATH/bin/qbuild"
QDK_HOST_BIN="${QDK_HOST_BIN:-$dir/verification/qdk-host/usr/bin}"
[ -x "$QDK_HOST_BIN/qpkg_encrypt" ] || error "缺少 QDK 校验工具；请按 source/qdk-2.5.3/source.json 获取固定官方包，解压到 verification/qdk-host，或用 QDK_HOST_BIN 指定工具目录"
PATH="$QDK_HOST_BIN:$PATH"
export PATH

[ -x /usr/bin/rsync ] || error "未找到 /usr/bin/rsync（qbuild 用它复制文件），请先安装 rsync"

for item in qpkg.cfg package_routines icons shared shared/webui/next.html shared/webui/ui-messages.json x86_64 source/iphonebackup source/native tools/audit-static.py tools/qdk_patch.py; do
    [ -e "$item" ] || error "当前目录缺少 $item，请在完整的工程目录里运行"
done

python3 tools/audit-static.py >/dev/null || error "静态 x86_64 载荷检查失败"

ver=$(sed -n 's/^QPKG_VER="\(.*\)"$/\1/p' qpkg.cfg)
info "版本号: ${ver}"
# 默认只出带许可证资料的安装包。IPHONEBACKUP_FULL_PACKAGE=0 去掉许可证资料，只用于自己设备上测试；
# IPHONEBACKUP_SOURCE_ARCHIVE=1 另外打一份源码包。
full="${IPHONEBACKUP_FULL_PACKAGE:-1}"
archive="${IPHONEBACKUP_SOURCE_ARCHIVE:-0}"
[ "$full" = 1 ] && info "安装包带许可证资料" || warn "测试包：不带许可证资料，只用于自己设备上测试"
[ ! -e "build/iPhoneBackup_${ver}_x86_64.qpkg" ] && [ ! -e "build/iPhoneBackup_${ver}_x86_64_hot.tar.gz" ] && [ ! -e "build/iPhoneBackup_${ver}_source.tar.gz" ] || error "版本 ${ver} 已有产物，请递增 qpkg.cfg 的版本号并重编主程序；不会覆盖旧安装包"

# 挂载进来的 Windows 盘存不住属主和权限，直接在上面打包，装到 NAS 后程序没有执行权限
work=$(mktemp -d "${TMPDIR:-/tmp}/iPhoneBackup-build.XXXXXX")
trap 'info "本机构建工作目录已保留: $work"' EXIT
trap 'exit 130' HUP INT TERM

info "复制工程到临时目录 ${work}..."
cp -R qpkg.cfg package_routines icons shared x86_64 "$work"/
[ "$full" = 1 ] || rm -rf "$work/shared/licenses"
# 仅修补临时 QDK 副本：传播安装失败，解包不继承构建账户的属主与组。
cp -R "$QDK_PATH" "$work/.qdk"
python3 -B tools/qdk_patch.py "$work/.qdk" || error "QDK 安装补丁未能施加"
QDK_PATH="$work/.qdk"
QDK_INSTALL_SCRIPT="$QDK_PATH/scripts/qinstall.sh"
export QDK_PATH QDK_INSTALL_SCRIPT

info "设置包内文件和目录为 0755，不更改属主或组..."
find "$work" -type d -exec chmod 755 {} +
find "$work" -type f -exec chmod 755 {} +

probe=$(stat -c '%a' "$work/qpkg.cfg")
[ "$probe" = "755" ] || error "临时目录所在的磁盘存不住权限，请换到 Linux 本地目录：TMPDIR=/var/tmp sh build.sh"

info "开始 qbuild..."
[ ! -f /etc/config/qdk.conf ] || error "检测到系统 QDK 配置，可能覆盖固定构建设置；本构建不会读取或更改它"
( cd "$work" && env -i PATH="$QDK_HOST_BIN:/usr/sbin:/usr/bin:/sbin:/bin" HOME="$work" LANG=C LC_ALL=C TMPDIR="$work" QDK_PATH="$QDK_PATH" QDK_INSTALL_SCRIPT="$QDK_INSTALL_SCRIPT" QDK_USER_CONFIG_FILE=/dev/null /bin/bash "$QDK_PATH/bin/qbuild" --gzip ) || error "qbuild 执行失败，请检查上方日志"

if [ -z "$(ls "$work"/build/*.qpkg 2>/dev/null)" ]; then
    error "构建完成但未发现 .qpkg 文件"
fi

mkdir -p build
cp "$work"/build/*.qpkg build/

info "打包同版本热更新包..."
mkdir -p "$work/hot/bin"
cp -R "$work/shared/webui" "$work/hot/webui"
cp "$work/x86_64/bin/iphonebackup" "$work/hot/bin/iphonebackup"
tar -C "$work/hot" -czf "build/iPhoneBackup_${ver}_x86_64_hot.tar.gz" webui bin/iphonebackup

# 源码以仓库为准；需要随安装包另附一份源码时才打这个包
if [ "$archive" = 1 ]; then
    info "打包源码..."
    tar --exclude='__pycache__' --exclude='*.pyc' --exclude='source/iphonebackup/verification' --exclude='.live-media-tests' --exclude='*.test' --exclude='*.log' --exclude='*.bak' -czf "build/iPhoneBackup_${ver}_source.tar.gz" source tools shared icons qpkg.cfg package_routines build.sh
fi
( cd build && sha256sum -- *.qpkg *_hot.tar.gz $(ls *_source.tar.gz 2>/dev/null) > SHA256SUMS )

info "构建完成! 产物目录: ${dir}/build/"
ls -lh build/
