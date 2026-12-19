#!/usr/bin/env python3
"""按 build/ 里打好的热更新包生成更新清单 build/version.json，规则见 docs/UPDATE.md；只用标准库。
生成的清单要等这一版公开、附件能下载之后，才放到仓库根目录。"""
import argparse
import datetime
import hashlib
import json
import re
import sys
import tarfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
RELEASES = "https://github.com/iranee/qnap-iphone-backup/releases/"
ARCH = "x86_64"
MAX_MANIFEST_BYTES = 256 << 10
MAX_NOTES_BYTES = 64 << 10
MAX_PACKAGE_BYTES = 256 << 20


def valid_version(value):
    parts = value.split(".")
    return 0 < len(value) <= 64 and len(parts) <= 8 and all(re.fullmatch(r"[0-9]{1,9}", part) for part in parts)


def compare(a, b):
    left, right = ([int(part) for part in value.split(".")] for value in (a, b))
    count = max(len(left), len(right))
    left += [0] * (count - len(left))
    right += [0] * (count - len(right))
    return (left > right) - (left < right)


def qpkg_version():
    found = re.findall(r'^QPKG_VER="(.*)"\r?$', (ROOT / "qpkg.cfg").read_text(encoding="utf-8"), re.M)
    if len(found) != 1 or not valid_version(found[0]):
        sys.exit("qpkg.cfg 里的 QPKG_VER 应当只有一行，形如 1.0.0")
    return found[0]


def release_notes(version):
    """取 CHANGELOG.md 里这一版的内容，转成应用里按纯文本显示的样子。"""
    changelog = ROOT / "CHANGELOG.md"
    text = changelog.read_text(encoding="utf-8").replace("\r\n", "\n") if changelog.is_file() else ""
    match = re.search(r"^## " + re.escape(version) + r"(?:[ （(][^\n]*)?\n(.*?)(?=^## |\Z)", text, re.M | re.S)
    lines = []
    after_heading = False
    for line in (match.group(1) if match else "").splitlines():
        line = line.rstrip()
        if after_heading and not line:
            continue
        after_heading = line.startswith("#")
        line = re.sub(r"^#+\s*", "", line)
        line = re.sub(r"^[-*]\s+", "· ", line)
        lines.append(line.replace("`", ""))
    return re.sub(r"\n{3,}", "\n\n", "\n".join(lines)).strip()


def check_url(link, prefix):
    if not link.startswith(prefix) or len(link) > 2048 or re.search(r"[^\x21-\x7e]|[\\%?#@]", link):
        sys.exit(f"地址不符合更新清单的要求：{link}")
    if any(segment in ("", ".", "..") for segment in link[len(prefix):].split("/")):
        sys.exit(f"地址里有无效的路径段：{link}")


def packaged_version(package):
    with tarfile.open(package, "r:gz") as archive:
        member = archive.extractfile("webui/app-version.json")
        return json.loads(member.read().decode("utf-8")).get("version")


def main():
    parser = argparse.ArgumentParser(description="生成更新清单 build/version.json")
    parser.add_argument("--from", dest="hot_from", required=True, metavar="版本",
                        help="可以直接热更新到这一版的最低版本，取法见 docs/UPDATE.md 的“from 怎么定”")
    args = parser.parse_args()

    version = qpkg_version()
    if not valid_version(args.hot_from) or compare(args.hot_from, version) > 0:
        sys.exit(f"--from 应当是不高于 {version} 的点分数字版本，现在是 {args.hot_from}")

    build = ROOT / "build"
    qpkg = build / f"iPhoneBackup_{version}_{ARCH}.qpkg"
    hot = build / f"iPhoneBackup_{version}_{ARCH}_hot.tar.gz"
    for path in (qpkg, hot):
        if not path.is_file() or path.stat().st_size == 0:
            sys.exit(f"没有找到 {path.name}，请先运行 build.sh")
    data = hot.read_bytes()
    if len(data) > MAX_PACKAGE_BYTES:
        sys.exit(f"热更新包超过 {MAX_PACKAGE_BYTES} 字节，应用不会接受")
    inside = packaged_version(hot)
    if inside != version:
        sys.exit(f"热更新包里 webui/app-version.json 的版本是 {inside}，与 qpkg.cfg 的 {version} 不一致")

    notes = release_notes(version)
    if not notes:
        print(f"提示：CHANGELOG.md 里没有 {version} 的内容，清单里不带更新说明", file=sys.stderr)
    if len(notes.encode("utf-8")) > MAX_NOTES_BYTES:
        sys.exit(f"更新说明超过 {MAX_NOTES_BYTES} 字节，应用不会接受")

    download = f"{RELEASES}download/v{version}/"
    manifest = {
        "version": version,
        "published_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "release_url": f"{RELEASES}tag/v{version}",
        "release_notes": notes,
        "downloads": {ARCH: download + qpkg.name},
        "hot_update": {ARCH: {
            "url": download + hot.name,
            "sha256": hashlib.sha256(data).hexdigest(),
            "size": len(data),
            "from": args.hot_from,
        }},
    }
    if not notes:
        del manifest["release_notes"]
    check_url(manifest["release_url"], RELEASES)
    check_url(manifest["downloads"][ARCH], RELEASES + "download/")
    check_url(manifest["hot_update"][ARCH]["url"], RELEASES + "download/")

    output = (json.dumps(manifest, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    if len(output) > MAX_MANIFEST_BYTES:
        sys.exit(f"清单超过 {MAX_MANIFEST_BYTES} 字节，应用不会接受")
    (build / "version.json").write_bytes(output)
    print(f"已生成 build/version.json：版本 {version}，热更新包 {len(data)} 字节，from {args.hot_from}")


if __name__ == "__main__":
    main()
