#!/bin/sh
# 最小静态重编 usbmuxd-private：上游 usbmuxd 归档 + 本仓库适配源码 + relink 静态库。
# 在 Linux root 下运行；不依赖 /opt/static 全量构建环境，只重编 USB 服务本体与两个专项测试程序。
set -eu
P=$(cd "$(dirname "$0")/.." && pwd -P)
B=/build/usbmuxd-relink
mkdir -p "$B/src" "$P/experimental/x86_64" "$P/verification/native-tests"
python3 - "$P" "$B" <<'PY'
import hashlib, json, pathlib, shutil, sys, tarfile
p, b = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
out = b/'src'
lock = json.loads((p/'source/native/sources.lock.json').read_text(encoding='utf-8'))
entry = lock['usbmuxd']
archive = p/'source/native/archives'/entry['archive']
if hashlib.sha256(archive.read_bytes()).hexdigest() != entry['sha256']:
    raise SystemExit('usbmuxd 归档哈希与 sources.lock 不符')
if not (out/'.prepared').exists():
    if out.exists() and any(out.iterdir()):
        raise SystemExit('源码准备未完成，请保留失败目录后重试：'+str(out))
    with tarfile.open(archive) as t:
        t.extractall(out, filter='data')
    entries = list(out.iterdir())
    if len(entries) != 1 or not entries[0].is_dir():
        raise SystemExit('invalid usbmuxd source root')
    nested = entries[0]
    for f in nested.iterdir():
        f.rename(out/f.name)
    nested.rmdir()
    (out/'.prepared').touch()
for f in (p/'source/iphonebackup/tools/native-usbmuxd').iterdir():
    if f.suffix in ('.c', '.h'):
        shutil.copyfile(f, out/'src'/f.name)
# 头文件直接取自上游归档，不依赖工程里另存的副本
for name, inner, target, only in (('libplist', ('include', 'plist'), 'plist', None), ('libusb', ('libusb',), 'libusb-1.0', ('libusb.h',))):
    entry = lock[name]
    archive = p/'source/native/archives'/entry['archive']
    if hashlib.sha256(archive.read_bytes()).hexdigest() != entry['sha256']:
        raise SystemExit(name+' 归档哈希与 sources.lock 不符')
    dest = b/'include'/target
    dest.mkdir(parents=True, exist_ok=True)
    with tarfile.open(archive) as t:
        for m in t.getmembers():
            parts = pathlib.PurePosixPath(m.name).parts
            if m.isfile() and parts[1:-1] == inner and parts[-1].endswith('.h') and (only is None or parts[-1] in only):
                (dest/parts[-1]).write_bytes(t.extractfile(m).read())
    if not any(dest.iterdir()):
        raise SystemExit(name+' 归档里没有找到头文件')
PY
cat > "$B/src/config.h" <<'EOF'
#define PACKAGE_NAME "usbmuxd"
#define PACKAGE_VERSION "1.1.1-iosbackup.1"
#define PACKAGE_STRING "usbmuxd 1.1.1-iosbackup.1"
#define PACKAGE_URL "https://libimobiledevice.org"
#define PACKAGE_BUGREPORT "https://github.com/libimobiledevice/usbmuxd/issues"
#define HAVE_PPOLL 1
#define HAVE_CLOCK_GETTIME 1
#define HAVE_LOCALTIME_R 1
#define HAVE_SYS_TYPES_H 1
#define HAVE_STPCPY 1
#define HAVE_STRNDUP 1
EOF
I="-I$B/src -I$B/src/src -I$B/include -I$B/include/libusb-1.0"
LIBS="$P/source/native/relink/lib/libplist-2.0.a $P/source/native/relink/lib/libusb-1.0.a -lpthread -lm"
C="gcc -static -std=gnu11 -O2 -march=x86-64 -mtune=generic -DHAVE_CONFIG_H $I"
S=$B/src/src
$C "$S/client.c" "$S/device.c" "$S/preflight.c" "$S/log.c" "$S/usb.c" "$S/utils.c" "$S/conf.c" "$S/discovery.c" "$S/main.c" $LIBS -o "$P/experimental/x86_64/usbmuxd-private"
$C -ffunction-sections -fdata-sections -Wl,--gc-sections "$S/runtime_test.c" "$S/conf.c" "$S/discovery.c" "$S/usb_test_backend.c" "$S/utils.c" "$S/log.c" -o "$P/verification/native-tests/runtime-test"
$C "$S/client.c" "$S/device.c" "$S/preflight.c" "$S/log.c" "$S/usb_test_backend.c" "$S/utils.c" "$S/conf.c" "$S/discovery.c" "$S/main.c" $LIBS -o "$P/verification/native-tests/protocol-test-daemon"
strip "$P/experimental/x86_64/usbmuxd-private" "$P/verification/native-tests/runtime-test" "$P/verification/native-tests/protocol-test-daemon"
cp "$P/experimental/x86_64/usbmuxd-private" "$P/x86_64/tools/usbmuxd-private"
printf 'usbmuxd-private 静态重编完成。\n'