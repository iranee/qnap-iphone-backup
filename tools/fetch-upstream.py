#!/usr/bin/env python3
"""核对或补齐与上游逐字节相同的文件，清单在同目录的 fetch-upstream.json；只用标准库。
这些文件已随仓库存放，本脚本用于检查本地副本，或日后同步上游新版本时补齐缺失文件。"""
import hashlib
import io
import json
import shutil
import sys
import tarfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
LOCK = Path(__file__).resolve().with_suffix(".json")


def download(url):
    error = None
    for attempt in range(3):
        try:
            with urllib.request.urlopen(url, timeout=120) as response:
                return response.read()
        except OSError as caught:
            error = caught
            time.sleep(3 * (attempt + 1))
    sys.exit(f"下载失败：{url}（{error}）")


def fetch(source):
    wanted = {}
    for target, (member, digest) in source["files"].items():
        path = ROOT / target
        # 仓库里已有的文件是本项目改过的版本，不覆盖
        if not path.exists():
            wanted[target] = (member, digest)
    if not wanted:
        print(f"{source['name']}：{len(source['files'])} 个文件都已在位")
        return
    data = download(source["url"])
    if "sha256" in source and hashlib.sha256(data).hexdigest() != source["sha256"]:
        sys.exit(f"{source['name']} 压缩包的 SHA-256 与清单不符")
    with tarfile.open(fileobj=io.BytesIO(data)) as archive:
        members = {m.name.split("/", 1)[1]: m for m in archive.getmembers() if m.isfile() and "/" in m.name}
        for target, (member, digest) in sorted(wanted.items()):
            if member not in members:
                sys.exit(f"{source['name']} 压缩包里没有 {member}")
            content = archive.extractfile(members[member]).read()
            if hashlib.sha256(content).hexdigest() != digest:
                sys.exit(f"{target} 的 SHA-256 与清单不符")
            path = ROOT / target
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(content)
    print(f"{source['name']}：取回 {len(wanted)} 个文件，其余 {len(source['files']) - len(wanted)} 个已在位")


def main():
    lock = json.loads(LOCK.read_text(encoding="utf-8"))
    for source in lock["sources"]:
        fetch(source)
    for copy in lock["copies"]:
        target = ROOT / copy["to"]
        if target.exists():
            print(f"{copy['to']} 已在位")
        else:
            shutil.copytree(ROOT / copy["from"], target)
            print(f"{copy['to']}：从 {copy['from']} 复制")


if __name__ == "__main__":
    main()
