"""把收集来的许可证材料整理成每个项目一个 txt，输出目录里不建子文件夹。

用法：python3 tools/flatten-licenses.py <材料目录> [输出目录，默认 shared/licenses]
"""
import re
import sys
from pathlib import Path

RULE = b"=" * 78 + b"\n"
OWN = ["LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md", "TRADEMARKS.md", "QNAP-MODIFICATIONS.txt"]
# 前缀长的排前面，libheif-js- 要先于 libheif- 匹配。
HEIC = [("libheif-js-", "libheif-js"), ("libheif-", "libheif"), ("libde265-", "libde265"),
        ("Emscripten-", "Emscripten"), ("musl-", "musl"), ("libcxxabi-", "libcxxabi"),
        ("libcxx-", "libcxx"), ("compiler-rt-", "compiler-rt"), ("dlmalloc", "dlmalloc"),
        ("LGPL-3.0", "libheif"), ("GPL-3.0", "libheif")]
RUNTIME = [("GCC-", "GCC"), ("Rust-", "Rust")]


def files(base):
    return sorted(p for p in base.rglob("*") if p.is_file()) if base.is_dir() else []


def by_prefix(name, table):
    for prefix, project in table:
        if name.startswith(prefix):
            return project
    raise SystemExit("不知道该归到哪个项目：" + name)


def main():
    if len(sys.argv) not in (2, 3):
        raise SystemExit(__doc__)
    src = Path(sys.argv[1])
    out = Path(sys.argv[2]) if len(sys.argv) == 3 else Path(__file__).resolve().parent.parent / "shared/licenses"
    copies, projects = {}, {}

    def add(project, label, path):
        projects.setdefault(project, []).append((label, path.read_bytes()))

    for name in OWN:
        if (src / name).is_file():
            copies[Path(name).stem + ".txt"] = (src / name).read_bytes()
    for path in files(src / "third_party"):
        if path.parent != src / "third_party":
            continue
        if path.suffix == ".txt":
            copies[path.name] = path.read_bytes()
        elif path.name == "sqlite3-debian-copyright":
            add("SQLite", "SQLite: " + path.name, path)
    for path in files(src / "static-native"):
        relative = path.relative_to(src / "static-native")
        add(relative.parts[0], relative.parts[0] + ": " + Path(*relative.parts[1:]).as_posix(), path)
    for folder, project in (("go", "Go"), ("qdk", "QDK")):
        for path in files(src / folder):
            add(project, project + ": " + path.relative_to(src / folder).as_posix(), path)
    for path in files(src / "runtime"):
        project = by_prefix(path.name, RUNTIME)
        add(project, project + ": " + path.name, path)
    for path in files(src / "heic-decoder"):
        if path.suffix == ".txt":
            project = by_prefix(path.name, HEIC)
            add(project, project + ": " + path.name, path)
    cargo = src / "static-netmuxd-cargo"
    if (cargo / "packages.tsv").is_file():
        for line in (cargo / "packages.tsv").read_text(encoding="utf-8").splitlines():
            if not line or line.startswith("#"):
                continue
            sequence, name, version, declared = line.split("\t")[:4]
            for path in files(cargo / "packages" / sequence):
                add(name, f"{name} {version} ({declared}): {path.relative_to(cargo / 'packages' / sequence).as_posix()}", path)

    for project, sections in projects.items():
        merged = {}
        for label, content in sections:
            merged.setdefault(content, []).append(label)
        body = b""
        for content, labels in merged.items():
            body += RULE + "".join(label + "\n" for label in labels).encode() + RULE
            body += content + (b"" if content.endswith(b"\n") else b"\n") + b"\n"
        copies.setdefault(project + ".txt", b"")
        if copies[project + ".txt"]:
            raise SystemExit("项目名和已有文件重名：" + project)
        copies[project + ".txt"] = body

    names = {}
    for name in copies:
        if not re.fullmatch(r"[A-Za-z0-9._+-]+\.txt", name):
            raise SystemExit("文件名里有不能用的字符：" + name)
        if names.setdefault(name.lower(), name) != name:
            raise SystemExit("只差大小写的两个文件名：" + names[name.lower()] + "、" + name)
    out.mkdir(parents=True, exist_ok=True)
    for name, content in copies.items():
        (out / name).write_bytes(content)
    print(f"许可证已整理成 {len(copies)} 个 txt：{out}")


if __name__ == "__main__":
    main()
