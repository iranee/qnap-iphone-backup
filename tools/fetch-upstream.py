#!/usr/bin/env python3
"""管理随仓库存放、与上游逐字节相同的文件，清单在同目录的 fetch-upstream.json；只用标准库。"""
import argparse
import hashlib
import io
import json
import sys
import shutil
import tarfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
LOCK = Path(__file__).resolve().with_suffix(".json")


def sha256(data):
    return hashlib.sha256(data).hexdigest()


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


class Upstream:
    """上游某个版本的文件，取自清单里的地址，或 --from 给出的压缩包、已解开的目录。"""

    def __init__(self, source, origin):
        self.directory = self.archive = None
        if origin and Path(origin).is_dir():
            self.directory = Path(origin)
            return
        data = Path(origin).read_bytes() if origin else download(source["url"])
        if "sha256" in source and sha256(data) != source["sha256"]:
            sys.exit(f"{source['name']} 压缩包的 SHA-256 与清单不符")
        self.archive = tarfile.open(fileobj=io.BytesIO(data))
        self.members = {m.name.split("/", 1)[1]: m for m in self.archive.getmembers() if m.isfile() and "/" in m.name}

    def read(self, member):
        if self.directory is not None:
            path = self.directory / member
            return path.read_bytes() if path.is_file() else None
        info = self.members.get(member)
        return self.archive.extractfile(info).read() if info else None


def write(target, content):
    path = ROOT / target
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(content)


def save(lock):
    LOCK.write_text(json.dumps(lock, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")


def find(lock, name):
    for source in lock["sources"]:
        if source["name"] == name:
            return source
    sys.exit(f"清单里没有名为 {name} 的来源，现有：{'、'.join(s['name'] for s in lock['sources'])}")


def check(lock, origin):
    clean = True
    for source in lock["sources"]:
        missing, differs = [], []
        for target, (member, digest) in sorted(source["files"].items()):
            path = ROOT / target
            if not path.is_file():
                missing.append(target)
            elif sha256(path.read_bytes()) != digest:
                differs.append(target)
        if missing:
            upstream = Upstream(source, origin)
            for target in missing:
                member, digest = source["files"][target]
                content = upstream.read(member)
                if content is None:
                    sys.exit(f"{source['name']} {source['version']} 里没有 {member}")
                if sha256(content) != digest:
                    sys.exit(f"{target} 的 SHA-256 与清单不符")
                write(target, content)
        print(f"{source['name']} {source['version']}：清单里 {len(source['files'])} 个文件，补齐 {len(missing)} 个，{len(differs)} 个与清单不符")
        for target in differs:
            print(f"  与清单不符，没有覆盖：{target}")
        clean = clean and not differs
    for copy in lock["copies"]:
        target = ROOT / copy["to"]
        if target.exists():
            print(f"{copy['to']} 已在位")
        else:
            shutil.copytree(ROOT / copy["from"], target)
            print(f"{copy['to']}：从 {copy['from']} 复制")
    if not clean:
        sys.exit("有文件与清单不符。本地改过的文件请从清单里移出，没改过的请删掉后重新运行本脚本取回。")


def update(lock, source, commit, version, origin, apply):
    if "commit" not in source:
        sys.exit(f"{source['name']} 不是按提交固定的来源，不能这样同步")
    url = source["url"].replace(source["commit"], commit)
    upstream = Upstream({"name": source["name"], "url": url}, origin)
    files, same, replaced, deleted, modified = {}, 0, [], [], []
    for target, (member, digest) in sorted(source["files"].items()):
        content = upstream.read(member)
        path = ROOT / target
        local = sha256(path.read_bytes()) if path.is_file() else None
        if content is None:
            deleted.append(target)
            continue
        latest = sha256(content)
        if local not in (None, digest, latest):
            modified.append(target)
            continue
        files[target] = [member, latest]
        if local == latest:
            same += 1
            continue
        replaced.append(target)
        if apply:
            write(target, content)
    print(f"{source['name']}：{source['version']} → {version}，清单里 {len(source['files'])} 个文件")
    print(f"  内容没变：{same} 个")
    for title, targets in (("换成新版" if apply else "将换成新版", replaced),
                           ("上游已删除，本地文件原样保留，移出清单", deleted),
                           ("本地改过，没有覆盖，移出清单，需要手工合并", modified)):
        print(f"  {title}：{len(targets)} 个")
        for target in targets:
            print(f"    {target}")
    if not apply:
        print("以上只是预览，没有写入任何文件。确认后加 --apply 再运行。")
        return
    source.update(version=version, commit=commit, url=url, files=files)
    save(lock)
    print("清单已更新。上游新增的文件不会自动取回，要用哪个就放进仓库后用 add 登记。")


def add(lock, source, targets, origin):
    prefixes = {target[:-len(member)] for target, (member, _) in source["files"].items() if target.endswith(member)}
    upstream = Upstream(source, origin)
    for item in targets:
        target, _, member = item.partition("=")
        resolved = (ROOT / target).resolve()
        if not resolved.is_relative_to(ROOT):
            sys.exit(f"{target} 不在仓库里")
        target = resolved.relative_to(ROOT).as_posix()
        if not member:
            known = [prefix for prefix in prefixes if target.startswith(prefix)]
            if len(known) != 1:
                sys.exit(f"推不出 {target} 在上游的路径，请写成 本地路径=上游路径")
            member = target[len(known[0]):]
        path = ROOT / target
        if not path.is_file():
            sys.exit(f"仓库里没有 {target}")
        content = upstream.read(member)
        if content is None:
            sys.exit(f"{source['name']} {source['version']} 里没有 {member}")
        if content != path.read_bytes():
            sys.exit(f"{target} 与上游 {source['version']} 的 {member} 不同，不能登记")
        source["files"][target] = [member, sha256(content)]
        print(f"已登记：{target}")
    source["files"] = dict(sorted(source["files"].items()))
    save(lock)


def main():
    parser = argparse.ArgumentParser(description="不带子命令时核对清单里的文件，缺的按清单补齐。所有用法都只处理清单里列出的文件。")
    parser.add_argument("--from", dest="origin", metavar="路径", help="已经下载好的上游压缩包或解开的目录，不给就按清单里的地址下载")
    commands = parser.add_subparsers(dest="command")
    sync = commands.add_parser("update", help="把清单里的文件同步到上游新版本，默认只预览")
    sync.add_argument("name", help="来源名称，例如 iosbackup")
    sync.add_argument("commit", help="上游新版本的完整提交号")
    sync.add_argument("version", help="上游新版本的版本号，例如 v1.6.1")
    sync.add_argument("--apply", action="store_true", help="实际替换文件并更新清单")
    register = commands.add_parser("add", help="把已放进仓库、与上游当前版本相同的文件登记进清单")
    register.add_argument("name", help="来源名称")
    register.add_argument("targets", nargs="+", metavar="文件", help="从仓库根目录算起的路径，上游路径推不出来时写成 本地路径=上游路径")
    args = parser.parse_args()
    lock = json.loads(LOCK.read_text(encoding="utf-8"))
    if args.command == "update":
        if len(args.commit) != 40 or set(args.commit) - set("0123456789abcdef"):
            sys.exit("提交号要写完整的 40 位小写十六进制")
        update(lock, find(lock, args.name), args.commit, args.version, args.origin, args.apply)
    elif args.command == "add":
        add(lock, find(lock, args.name), args.targets, args.origin)
    else:
        check(lock, args.origin)


if __name__ == "__main__":
    main()
