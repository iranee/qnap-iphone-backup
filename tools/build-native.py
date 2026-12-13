import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import urllib.request


ROOTFS_URL = "https://dl-cdn.alpinelinux.org/alpine/v3.23/releases/x86_64/alpine-minirootfs-3.23.8-x86_64.tar.gz"
ROOTFS_SHA256 = "56e2810205c17a5dff78cdd7b2c2af4ccdef16f18d765d5bb0f527438b136676"
PACKAGES = ["build-base", "cmake", "autoconf", "automake", "libtool", "pkgconf", "linux-headers", "openssl-dev", "openssl-libs-static", "curl-dev", "curl-static", "c-ares-dev", "zlib-static", "brotli-static", "nghttp2-static", "nghttp3-static", "libidn2-static", "libpsl-static", "libunistring-static", "zstd-static", "rust", "cargo", "perl", "python3", "git", "bash", "jq"]


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def download(url, path, expected=None):
    if not path.exists():
        temporary = path.with_suffix(path.suffix + ".part")
        with urllib.request.urlopen(url, timeout=120) as source, temporary.open("wb") as target:
            shutil.copyfileobj(source, target)
        if expected and digest(temporary) != expected:
            raise ValueError("下载校验失败：" + path.name)
        temporary.rename(path)
    if expected and digest(path) != expected:
        raise ValueError("已有文件校验失败：" + path.name)
    return digest(path)


def prepare_sources(project):
    archives = project / "source/native/archives"
    archives.mkdir(parents=True, exist_ok=True)
    lock_path = project / "source/native/sources.lock.json"
    locked = json.loads(lock_path.read_text()) if lock_path.exists() else {}
    upstream = json.loads((project / "source/iphonebackup/third_party/components.lock.json").read_text())
    native = json.loads((project / "source/iphonebackup/third_party/native-sources/sources.json").read_text())
    entries = {e["name"]: {"name": e["name"], "url": e["source"], "archive": e["archive"], "sha256": e["sha256"], "ref": e["ref"]} for e in native["components"]}
    for e in upstream["components"]:
        if e.get("ref") and e["name"] not in entries:
            repo = e["source"].removeprefix("https://github.com/")
            entries[e["name"]] = {"name": e["name"], "url": f"https://codeload.github.com/{repo}/tar.gz/{e['ref']}", "archive": e["name"] + ".tar.gz", "ref": e["ref"]}
    entries["sqlite"] = {"name": "sqlite", "url": "https://sqlite.org/2025/sqlite-amalgamation-3500400.zip", "archive": "sqlite.zip", "ref": "3.50.4"}
    for name, e in entries.items():
        expected = locked.get(name, {}).get("sha256", e.get("sha256"))
        e["sha256"] = download(e["url"], archives / e["archive"], expected)
        print("源码已校验：" + name, flush=True)
    lock_path.write_text(json.dumps(entries, ensure_ascii=False, indent=2) + "\n")


def enter(rootfs, project, command):
    script = r'''
import os, pathlib, subprocess, sys
root, project = map(pathlib.Path, sys.argv[1:3])
subprocess.run(['mount','--make-rprivate','/'], check=True)
for name in ['null','zero','random','urandom']:
    dst = root / 'dev' / name
    dst.touch(exist_ok=True)
    subprocess.run(['mount','--bind','/dev/'+name,str(dst)],check=True)
(root/'proc').mkdir(exist_ok=True)
subprocess.run(['mount','-t','proc','proc',str(root/'proc')],check=True)
fd = root / 'dev/fd'
if not fd.is_symlink() and not fd.exists():
    fd.symlink_to('/proc/self/fd')
(root/'project').mkdir(exist_ok=True)
subprocess.run(['mount','--bind',str(project),str(root/'project')],check=True)
os.chroot(root)
os.chdir('/project')
env = {'PATH':'/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin','HOME':'/root','LANG':'C.UTF-8','LC_ALL':'C.UTF-8','CARGO_HOME':'/build/cargo'}
for key, value in os.environ.items():
    if key.lower() in ('http_proxy','https_proxy','no_proxy'):
        env[key] = value
os.execvpe(sys.argv[3],sys.argv[3:],env)
'''
    subprocess.run(["unshare", "--user", "--map-root-user", "--mount", "--pid", "--fork", "python3", "-c", script, str(rootfs), str(project), *command], check=True)


def main():
    parser = argparse.ArgumentParser(description="在独立 musl 构建根中编译 x86_64 C/Rust 组件，不修改宿主系统")
    parser.add_argument("--work", type=Path, required=True)
    parser.add_argument("--prepare-only", action="store_true")
    args = parser.parse_args()
    if sys.platform != "linux" or os.uname().machine != "x86_64":
        raise ValueError("C/Rust 构建请在 x86_64 Linux 运行；Go 请使用 Windows 构建脚本")
    project = Path(__file__).resolve().parent.parent
    work = args.work.absolute()
    work.mkdir(parents=True, exist_ok=True)
    prepare_sources(project)
    archive = work / "alpine-minirootfs.tar.gz"
    download(ROOTFS_URL, archive, ROOTFS_SHA256)
    rootfs = work / "rootfs"
    if not rootfs.exists():
        rootfs.mkdir()
        with tarfile.open(archive) as bundle:
            for member in bundle.getmembers():
                p = Path(member.name)
                if p.is_absolute() or ".." in p.parts or member.isdev():
                    raise ValueError("构建根包含非预期路径或设备")
        subprocess.run(["tar", "-xzf", str(archive), "--no-same-owner", "-C", str(rootfs)], check=True)
        shutil.copyfile("/etc/resolv.conf", rootfs / "etc/resolv.conf")
        (rootfs / "etc/apk/repositories").write_text("https://dl-cdn.alpinelinux.org/alpine/v3.23/main\nhttps://dl-cdn.alpinelinux.org/alpine/v3.23/community\n")
    marker = work / "packages-ready.json"
    if not marker.exists() or json.loads(marker.read_text())["packages"] != PACKAGES:
        enter(rootfs, project, ["apk", "add", "--no-cache", *PACKAGES])
        marker.write_text(json.dumps({"rootfs_url": ROOTFS_URL, "rootfs_sha256": ROOTFS_SHA256, "packages": PACKAGES}, indent=2) + "\n")
    (project / "verification").mkdir(exist_ok=True)
    shutil.copyfile(rootfs / "lib/apk/db/installed", project / "verification/build-packages.txt")
    if not args.prepare_only:
        enter(rootfs, project, ["sh", "/project/tools/build-native.sh"])


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print("构建失败：" + str(error), file=sys.stderr)
        sys.exit(1)
