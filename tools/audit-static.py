import argparse
import hashlib
import json
from pathlib import Path
import struct


REQUIRED = {"bin/iphonebackup", "bin/idevicemedia", *("tools/" + n for n in ("idevice_id", "idevicepair", "ideviceinfo", "idevicewifi", "idevicebackup2", "ideviceassertion", "usbmuxd", "usbmuxd-private", "netmuxd", "add_device", "passthrough", "iproxy", "plistutil", "sqlite3"))}


def inspect(path):
    data = path.read_bytes()
    if data[:6] != b"\x7fELF\x02\x01" or len(data) < 64:
        raise ValueError("不是小端 ELF64：" + str(path))
    kind, machine = struct.unpack_from("<HH", data, 16)
    offset = struct.unpack_from("<Q", data, 32)[0]
    size, count = struct.unpack_from("<HH", data, 54)
    if size != 56 or offset + count * size > len(data):
        raise ValueError("无效 ELF 段表：" + str(path))
    interpreter, needed = [], []
    for i in range(count):
        ptype, _, pos, _, _, length, _, _ = struct.unpack_from("<IIQQQQQQ", data, offset + i * size)
        if pos + length > len(data):
            raise ValueError("ELF 段越界：" + str(path))
        if ptype == 3:
            interpreter.append(data[pos:pos + length].rstrip(b"\0").decode())
        if ptype == 2:
            if length % 16:
                raise ValueError("无效 ELF 动态段：" + str(path))
            for p in range(pos, pos + length, 16):
                tag, value = struct.unpack_from("<qQ", data, p)
                if tag == 1:
                    needed.append(value)
    return {"bytes": len(data), "sha256": hashlib.sha256(data).hexdigest(), "elf_type": kind, "machine": machine, "interpreter": interpreter, "needed_offsets": needed, "static_x86_64": machine == 62 and kind in (2, 3) and not interpreter and not needed}


def main():
    parser = argparse.ArgumentParser(description="检查实际载荷中的 ELF64 架构、PT_INTERP 和 DT_NEEDED")
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parent.parent)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    root = args.root.resolve()
    results, failures = {}, []
    for path in sorted((root / "x86_64").rglob("*")):
        if path.is_symlink():
            failures.append("载荷中存在软链接：" + str(path))
        elif path.is_file():
            name = path.relative_to(root / "x86_64").as_posix()
            with path.open("rb") as stream:
                magic = stream.read(4)
            if magic == b"\x7fELF":
                results[name] = inspect(path)
                if not results[name]["static_x86_64"]:
                    failures.append("不是静态 x86_64：" + name)
            elif name in REQUIRED:
                failures.append("必需工具不是 ELF：" + name)
    for name in sorted(REQUIRED - results.keys()):
        failures.append("缺少静态程序：" + name)
    experimental = {}
    for path in sorted((root / "experimental/x86_64").glob("*")):
        if path.is_symlink() or not path.is_file():
            failures.append("实验组件不是普通文件：" + str(path))
            continue
        experimental[path.name] = inspect(path)
        if not experimental[path.name]["static_x86_64"]:
            failures.append("实验组件不是静态 x86_64：" + path.name)
    report = {"architecture": "x86_64", "criterion": "ELF64 little-endian, e_machine=62, no PT_INTERP, no DT_NEEDED", "files": results, "experimental_files": experimental, "failures": failures, "passed": not failures}
    if args.output:
        args.output.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, ensure_ascii=False, indent=2))
    raise SystemExit(1 if failures else 0)


if __name__ == "__main__":
    main()
