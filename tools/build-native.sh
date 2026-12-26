#!/bin/sh
set -eu
if [ "${1:-}" = --backup-transfer-test-only ] || [ "${1:-}" = --backup-steps-test-only ] || [ "${1:-}" = --backup-prepare-test-only ]; then
    exec sh /project/tools/build-restore-preserve.sh "$1"
fi
if [ "${1:-}" = --restore-preserve-only ]; then
    exec sh /project/tools/build-restore-preserve.sh
fi
export CC='gcc -static' CXX='g++ -static' CONFIG_SHELL=/bin/bash
export CFLAGS='-O2 -march=x86-64 -mtune=generic -fPIC'
export CXXFLAGS="$CFLAGS"
export LDFLAGS='-static'
export PKG_CONFIG_PATH=/opt/static/lib/pkgconfig
export CARGO_HOME=/build/cargo
export CARGO_NET_GIT_FETCH_WITH_CLI=true CARGO_HTTP_TIMEOUT=600 CARGO_HTTP_LOW_SPEED_LIMIT=1
mkdir -p /build/src /build/logs /opt/static /project/verification/native-tests /project/x86_64/tools /project/x86_64/bin
python3 - <<'PY'
from pathlib import Path
import hashlib,json,re,tarfile,zipfile,subprocess
root=Path('/project')
lock=json.loads((root/'source/native/sources.lock.json').read_text())
patches=root/'source/iphonebackup/third_party/patches'
for name,entry in lock.items():
    out=Path('/build/src')/name
    baseline = None
    if name == 'libimobiledevice':
        archive = root/'source/native/archives'/entry['archive']
        if hashlib.sha256(archive.read_bytes()).hexdigest() != entry['sha256']:
            raise ValueError('libimobiledevice archive hash mismatch')
        baseline = {'archive': entry['sha256'], 'patches': {p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in sorted((patches/name).glob('*.patch'))}}
    if (out/'.prepared').exists():
        if baseline is not None and (not (out/'.patch-baseline.json').exists() or json.loads((out/'.patch-baseline.json').read_text()) != baseline):
            raise ValueError('libimobiledevice prepared baseline is stale; use a fresh build root or --restore-preserve-only')
        continue
    if out.exists():
        raise ValueError('源码准备未完成，请保留失败目录后重试：'+str(out))
    out.mkdir()
    archive=root/'source/native/archives'/entry['archive']
    if archive.suffix=='.zip':
        with zipfile.ZipFile(archive) as z:
            for n in z.namelist():
                p=Path(n)
                if p.is_absolute() or '..' in p.parts: raise ValueError('invalid zip path')
            z.extractall(out)
    else:
        with tarfile.open(archive) as t: t.extractall(out,filter='data')
    entries=list(out.iterdir())
    if len(entries)!=1 or not entries[0].is_dir(): raise ValueError('invalid source root')
    nested=entries[0]
    for p in nested.iterdir(): p.rename(out/p.name)
    nested.rmdir()
    if (out/'git-version-gen').exists():
        news=(out/'NEWS').read_text()
        version=re.search(r'^Version\s+(\S+)',news,re.M).group(1)
        (out/'.tarball-version').write_text(version+'-git-'+entry['ref'][:7]+'\n')
    if name in ('libgeneral','usbmuxd2'):
        configure=out/'configure.ac'
        text=configure.read_text()
        text=text.replace("m4_esyscmd([git rev-list --count HEAD | tr -d '\\n'])",str({'libgeneral':90,'usbmuxd2':65}[name]))
        text=text.replace("m4_esyscmd([git rev-parse HEAD | tr -d '\\n'])",entry['ref'])
        configure.write_text(text)
    if (patches/name).is_dir():
        ordered = (['observability.patch', 'heartbeat-reconnect-after-sleep.patch', 'restore-helper-binaries.patch']
                   if name == 'netmuxd' else sorted(p.name for p in (patches/name).glob('*.patch')))
        # hello-cleanup 须先于 handshake-diagnostics，其余仍按文件名
        ordered.sort(key=lambda n: n != 'mobilebackup2-hello-cleanup.patch')
        for filename in ordered:
            print('应用补丁：'+name+'/'+filename, flush=True)
            with (patches/name/filename).open('rb') as source:
                subprocess.run(['patch','-p1',*(['--fuzz=0'] if name == 'libimobiledevice' else [])],cwd=out,stdin=source,check=True)
    if baseline is not None:
        (out/'.patch-baseline.json').write_text(json.dumps(baseline, sort_keys=True)+'\n')
    (out/'.prepared').touch()
Path('/build/pkg-config-static').write_text('#!/bin/sh\nexec /usr/bin/pkg-config --static "$@"\n')
Path('/build/pkg-config-static').chmod(0o755)
PY
export PKG_CONFIG=/build/pkg-config-static
build_autotools() {
    name=$1
    shift
    if [ -f "/build/$name.static.done" ]; then return; fi
    printf '\n=== 编译 %s ===\n' "$name"
    (
        cd "/build/src/$name"
        autoreconf -fi
        /bin/bash ./configure --prefix=/opt/static --disable-shared --enable-static "$@"
        make clean
        make -j4 LDFLAGS='-all-static'
        make install LDFLAGS='-all-static'
    ) > "/build/logs/$name.log" 2>&1 || {
        cp "/build/logs/$name.log" /project/verification/
        printf '构建失败，请查看 verification/%s.log\n' "$name" >&2
        exit 1
    }
    cp "/build/logs/$name.log" /project/verification/
    touch "/build/$name.static.done"
}
build_autotools libplist --without-cython --without-tests
build_autotools libimobiledevice-glue
build_autotools libusbmuxd
build_autotools libtatsu
build_autotools libimobiledevice --without-cython --without-readline --with-openssl
build_autotools libusb --disable-udev
build_autotools libgeneral
build_autotools usbmuxd2 --without-wifi --without-systemd
src=/project/source/iphonebackup/tools
gcc $CFLAGS -DHAVE_CONFIG_H -I/build/src/libimobiledevice -I/build/src/libimobiledevice/tools -I/build/src/libimobiledevice/include -I/build/src/libimobiledevice/common -static "$src/backup_transfer_test.c" -o /project/verification/native-tests/backup_transfer_test $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0)
/project/verification/native-tests/backup_transfer_test > /project/verification/backup-transfer-test.log 2>&1
/opt/static/bin/idevicebackup2 --version | python3 -c 'import sys; assert "IOSBACKUP_BACKUP_TRANSFER_V1" in sys.stdin.read().splitlines()'
gcc $CFLAGS -DHAVE_CONFIG_H -I/build/src/libimobiledevice -I/build/src/libimobiledevice/tools -I/build/src/libimobiledevice/include -I/build/src/libimobiledevice/common -static "$src/backup_activity_test.c" -o /project/verification/native-tests/backup_activity_test $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0)
/project/verification/native-tests/backup_activity_test > /project/verification/backup-activity-test.log 2>&1
gcc $CFLAGS -DHAVE_CONFIG_H -I/build/src/libimobiledevice -I/build/src/libimobiledevice/tools -I/build/src/libimobiledevice/include -I/build/src/libimobiledevice/common -static "$src/backup_handshake_test.c" -o /project/verification/native-tests/backup_handshake_test $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0)
/project/verification/native-tests/backup_handshake_test > /project/verification/backup-handshake-test.log 2>&1
gcc $CFLAGS -DHAVE_CONFIG_H -I/build/src/libimobiledevice -I/build/src/libimobiledevice/src -I/build/src/libimobiledevice/include -I/build/src/libimobiledevice/common -static "$src/backup_handshake_library_test.c" -o /project/verification/native-tests/backup_handshake_library_test $($PKG_CONFIG --cflags openssl) $($PKG_CONFIG --cflags --libs libplist-2.0)
/project/verification/native-tests/backup_handshake_library_test > /project/verification/backup-handshake-library-test.log 2>&1
gcc $CFLAGS -DHAVE_CONFIG_H -I/build/src/libimobiledevice -I/build/src/libimobiledevice/tools -I/build/src/libimobiledevice/include -I/build/src/libimobiledevice/common -static "$src/restore_preserve_test.c" -o /project/verification/native-tests/restore_preserve_test $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0)
/project/verification/native-tests/restore_preserve_test > /project/verification/restore-preserve-test.log 2>&1
out=/project/x86_64/tools
for name in idevice_id idevicepair ideviceinfo idevicebackup2 iproxy plistutil; do
    cp "/opt/static/bin/$name" "$out/$name"
done
cp /opt/static/sbin/usbmuxd "$out/usbmuxd"
gcc $CFLAGS -std=c11 -Wall -Wextra -Werror -static "$src/ideviceassertion_protocol.c" "$src/ideviceassertion.c" -o "$out/ideviceassertion" $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libplist-2.0)
gcc $CFLAGS -std=c11 -Wall -Wextra -Werror -static "$src/idevicewifi.c" -o "$out/idevicewifi" $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libplist-2.0)
gcc $CFLAGS -std=c11 -Wall -Wextra -Werror -static "$src/idevicemedia.c" -o /project/x86_64/bin/idevicemedia $($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libusbmuxd-2.0 libplist-2.0)
gcc $CFLAGS -std=c11 -Wall -Wextra -Werror -static "$src/idevicemedia_test.c" -o /project/verification/native-tests/idevicemedia-test $($PKG_CONFIG --cflags libimobiledevice-1.0 libusbmuxd-2.0) $($PKG_CONFIG --cflags --libs libplist-2.0)
/project/verification/native-tests/idevicemedia-test > /project/verification/media-helper-test.log
gcc $CFLAGS -std=c11 -Wall -Wextra -Werror -static "$src/idevicewifi_test.c" -o /project/verification/native-tests/idevicewifi-test $($PKG_CONFIG --cflags --libs libplist-2.0)
/project/verification/native-tests/idevicewifi-test > /project/verification/wifi-helper-test.log
gcc $CFLAGS -std=c11 -Wall -Wextra -Werror -static "$src/ideviceassertion_protocol.c" "$src/ideviceassertion_protocol_test.c" -o /project/verification/native-tests/ideviceassertion_protocol_test $($PKG_CONFIG --cflags --libs libplist-2.0) -lm
mkdir -p /project/source/native/relink/idevicebackup2
cp /build/src/libimobiledevice/tools/idevicebackup2-idevicebackup2.o /project/source/native/relink/idevicebackup2/idevicebackup2.o
cp /build/src/libimobiledevice/config.h /project/source/native/relink/idevicebackup2/config.h
gcc $CFLAGS -static -DSQLITE_OMIT_LOAD_EXTENSION -DSQLITE_ENABLE_COLUMN_METADATA -DSQLITE_ENABLE_FTS5 -DSQLITE_ENABLE_JSON1 /build/src/sqlite/shell.c /build/src/sqlite/sqlite3.c -lpthread -lm -o "$out/sqlite3"
python3 - <<'PY'
from pathlib import Path
import shutil,subprocess
src=Path('/build/src/usbmuxd/src')
for p in Path('/project/source/iphonebackup/tools/native-usbmuxd').iterdir():
    if p.suffix in ('.c','.h'): shutil.copyfile(p,src/p.name)
config=src.parent/'config.h'
config.write_text('#define PACKAGE_NAME "usbmuxd"\n#define PACKAGE_VERSION "1.1.1-iosbackup.1"\n#define PACKAGE_STRING "usbmuxd 1.1.1-iosbackup.1"\n#define PACKAGE_URL "https://libimobiledevice.org"\n#define PACKAGE_BUGREPORT "https://github.com/libimobiledevice/usbmuxd/issues"\n#define HAVE_PPOLL 1\n#define HAVE_CLOCK_GETTIME 1\n#define HAVE_LOCALTIME_R 1\n#define HAVE_SYS_TYPES_H 1\n#define HAVE_STPCPY 1\n#define HAVE_STRNDUP 1\n')
common=['gcc','-static','-std=gnu11','-O2','-march=x86-64','-mtune=generic','-DHAVE_CONFIG_H','-I'+str(src.parent),'-I'+str(src),'-I/opt/static/include','-I/opt/static/include/libusb-1.0']
names=['client.c','device.c','preflight.c','log.c','usb.c','utils.c','conf.c','discovery.c','main.c']
libs=subprocess.check_output(['/build/pkg-config-static','--libs','libplist-2.0','libusb-1.0'],text=True).split()
experimental=Path('/project/experimental/x86_64')
experimental.mkdir(parents=True,exist_ok=True)
subprocess.run(common+[str(src/n) for n in names]+libs+['-lpthread','-lm','-o',str(experimental/'usbmuxd-private')],check=True)
tests=Path('/project/verification/native-tests')
subprocess.run(common+['-ffunction-sections','-fdata-sections','-Wl,--gc-sections',*[str(src/n) for n in ('runtime_test.c','conf.c','discovery.c','usb_test_backend.c','utils.c','log.c')],'-o',str(tests/'runtime-test')],check=True)
subprocess.run(common+[str(src/('usb_test_backend.c' if n=='usb.c' else n)) for n in names]+libs+['-lpthread','-lm','-o',str(tests/'protocol-test-daemon')],check=True)
PY
printf '\n=== 编译 netmuxd ===\n'
(
    cd /build/src/netmuxd
    export RUSTFLAGS='-C target-feature=+crt-static -C target-cpu=x86-64'
    cargo build --release --locked --target x86_64-alpine-linux-musl --bins -j4
) > /build/logs/netmuxd.log 2>&1 || {
    cp /build/logs/netmuxd.log /project/verification/
    printf '构建失败，请查看 verification/netmuxd.log\n' >&2
    exit 1
}
cp /build/logs/netmuxd.log /project/verification/
for name in netmuxd add_device passthrough; do
    cp "/build/src/netmuxd/target/x86_64-alpine-linux-musl/release/$name" "$out/$name"
done
cp /project/experimental/x86_64/usbmuxd-private "$out/usbmuxd-private"
for program in "$out"/* /project/x86_64/bin/idevicemedia /project/experimental/x86_64/*; do
    strip "$program"
done
mkdir -p /project/source/native/relink
cp -R /opt/static/lib /opt/static/include /project/source/native/relink/
python3 /project/tools/audit-static.py --output /project/verification/static-audit.json
printf '\n原生静态组件构建完成。\n'
