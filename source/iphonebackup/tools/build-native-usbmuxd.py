import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def extract(archive, destination, component):
    with tarfile.open(archive, "r:gz") as bundle:
        members = bundle.getmembers()
        roots = set()
        selected = []
        headers = {"libplist": "include", "libusb": "libusb"}
        for member in members:
            path = Path(member.name)
            if not path.parts or path.is_absolute() or ".." in path.parts:
                raise ValueError("源码归档含非预期路径：" + member.name)
            roots.add(path.parts[0])
            if component in headers and (len(path.parts) < 2 or path.parts[1] != headers[component]):
                continue
            if not (member.isfile() or member.isdir()):
                raise ValueError("构建输入含非预期成员：" + member.name)
            selected.append(member)
        if len(roots) != 1:
            raise ValueError("源码归档根目录不唯一")
        bundle.extractall(destination, members=selected, filter="data")
    return destination / roots.pop()


def main():
    parser = argparse.ArgumentParser(description="构建私有 USB 通信组件，不安装或连接设备")
    parser.add_argument("--zig", type=Path, required=True)
    parser.add_argument("--runtime", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--tests-only", action="store_true",
                        help="只编译 fake USB 测试程序及真实后端检查对象，不生成正式 usbmuxd")
    args = parser.parse_args()
    if sys.platform != "linux":
        raise ValueError("此 C 组件在 Linux 中构建；Go 编译仍使用 Windows")
    zig = args.zig.resolve(strict=True)
    runtime = args.runtime.resolve(strict=True)
    output = args.output.absolute()
    if output.exists():
        raise ValueError("输出目录已存在，不覆盖：" + str(output))
    root = Path(__file__).resolve().parent.parent
    sources = root / "third_party/native-sources"
    adapted = root / "tools/native-usbmuxd"
    lock = json.loads((sources / "sources.json").read_text())
    libraries = [runtime / name for name in ("libplist-2.0.so.4", "libusb-1.0.so.0")]
    for library in libraries:
        if not library.is_file():
            raise ValueError("缺少私有运行库：" + str(library))
    output.mkdir(parents=True)
    with tempfile.TemporaryDirectory(prefix="iosbk-usbmuxd-build-") as temporary:
        work = Path(temporary)
        unpacked = {}
        for entry in lock["components"]:
            archive = sources / entry["archive"]
            if sha256(archive) != entry["sha256"]:
                raise ValueError("源码校验失败：" + entry["name"])
            unpacked[entry["name"]] = extract(archive, work, entry["name"])
        upstream = unpacked["usbmuxd"] / "src"
        for patch in adapted.iterdir():
            if patch.suffix in (".c", ".h"):
                shutil.copyfile(patch, upstream / patch.name)
        (work / "config.h").write_text(
            '#define PACKAGE_NAME "usbmuxd"\n'
            '#define PACKAGE_VERSION "1.1.1-iosbackup.1"\n'
            '#define PACKAGE_STRING "usbmuxd 1.1.1-iosbackup.1"\n'
            '#define PACKAGE_URL "https://libimobiledevice.org"\n'
            '#define PACKAGE_BUGREPORT "https://github.com/libimobiledevice/usbmuxd/issues"\n'
            '#define HAVE_PPOLL 1\n#define HAVE_CLOCK_GETTIME 1\n'
            '#define HAVE_LOCALTIME_R 1\n#define HAVE_SYS_TYPES_H 1\n'
            '#define HAVE_STPCPY 1\n#define HAVE_STRNDUP 1\n', encoding="ascii")
        env = dict(os.environ, ZIG_GLOBAL_CACHE_DIR=str(work / "zig-global"),
                   ZIG_LOCAL_CACHE_DIR=str(work / "zig-local"))
        includes = ["-DHAVE_CONFIG_H", "-I" + str(work), "-I" + str(upstream),
                    "-I" + str(unpacked["libplist"] / "include"),
                    "-I" + str(unpacked["libusb"] / "libusb")]
        names = ("client.c", "device.c", "preflight.c", "log.c", "usb.c", "utils.c", "conf.c", "discovery.c", "main.c")
        files = [upstream / name for name in names]
        command = [str(zig), "cc", "-target", "x86_64-linux-gnu.2.36", "-std=gnu11", "-O2",
                   "-Wall", "-Wextra", "-Wno-unused-parameter", "-Wno-unused-function", *includes,
                   *map(str, files), "-L" + str(runtime), "-l:libplist-2.0.so.4", "-l:libusb-1.0.so.0",
                   "-lpthread", "-lm", "-Wl,--no-undefined", "-o", str(output / "usbmuxd")]
        if args.tests_only:
            command = [str(zig), "cc", "-target", "x86_64-linux-gnu.2.36", "-std=gnu11",
                       "-Wall", "-Wextra", "-Werror", "-Wno-unused-parameter", "-c",
                       *includes, str(upstream / "usb.c"), "-o", str(work / "usb-check.o")]
        with (output / "build.stdout.txt").open("x") as stdout, (output / "build.stderr.txt").open("x") as stderr:
            subprocess.run(command, env=env, stdout=stdout, stderr=stderr, check=True, timeout=300)
        test_command = [str(zig), "cc", "-target", "x86_64-linux-musl", "-static", "-std=gnu11", "-O2",
                        "-ffunction-sections", "-fdata-sections", "-Wl,--gc-sections", *includes,
                        "-Wall", "-Wextra", "-Werror", "-Wno-unused-function", "-Wno-unused-parameter",
                        *[str(upstream / name) for name in ("runtime_test.c", "conf.c", "discovery.c",
                                                           "usb_test_backend.c", "utils.c", "log.c")],
                        "-o", str(output / "runtime-test")]
        with (output / "test-build.stdout.txt").open("x") as stdout, (output / "test-build.stderr.txt").open("x") as stderr:
            subprocess.run(test_command, env=env, stdout=stdout, stderr=stderr, check=True, timeout=300)
        protocol_files = [upstream / "usb_test_backend.c" if path.name == "usb.c" else path for path in files]
        protocol_command = [str(zig), "cc", "-target", "x86_64-linux-gnu.2.36", "-std=gnu11", "-O2",
                            *includes, *map(str, protocol_files), "-L" + str(runtime),
                            "-l:libplist-2.0.so.4", "-lpthread", "-lm", "-Wl,--no-undefined",
                            "-o", str(output / "protocol-test-daemon")]
        with (output / "protocol-build.stdout.txt").open("x") as stdout, (output / "protocol-build.stderr.txt").open("x") as stderr:
            subprocess.run(protocol_command, env=env, stdout=stdout, stderr=stderr, check=True, timeout=300)
        manifest = {
            "component": "iosbackup-usbmuxd-private-v1",
            "sources": lock["components"],
            "adapted_sha256": {path.name: sha256(path) for path in adapted.iterdir() if path.is_file()},
            "builder_sha256": sha256(Path(__file__)),
            "compiler": subprocess.check_output([str(zig), "version"], text=True, env=env).strip(),
            "command": command,
            "test_command": test_command,
            "protocol_test_command": protocol_command,
            "config": (work / "config.h").read_text(),
            "source_sha256": {str(path.relative_to(root)) if path.is_relative_to(root) else path.name: sha256(path) for path in files},
            "runtime_sha256": {path.name: sha256(path) for path in libraries},
            "outputs": {name: sha256(output / name) for name in
                        (("runtime-test", "protocol-test-daemon") if args.tests_only else
                         ("usbmuxd", "runtime-test", "protocol-test-daemon"))},
            "tests_only": args.tests_only,
            "discovery_protocol": "iosbackup-usb-discovery-v1",
            "runtime_test_count": 28,
            "preflight": False,
            "system_installation": False,
            "physical_usb_tested": False,
            "qnap_tested": False,
        }
        (output / "build.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(("离线 fake USB 测试已构建（真实后端仅检查对象，未生成正式载荷）：" if args.tests_only else
           "私有 USB 组件已构建，未替换现有载荷：") + str(output))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print("构建失败：" + str(error), file=sys.stderr)
        sys.exit(1)
