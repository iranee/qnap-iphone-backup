import concurrent.futures
import hashlib
import json
from pathlib import Path
import re
import urllib.request


ROOT = Path(__file__).resolve().parent.parent
NAMES = {"musl", "openssl-libs-static", "curl-static", "c-ares-dev", "zlib-static", "brotli-static", "nghttp2-static", "libidn2-static", "libpsl-static", "libunistring-static", "zstd-static"}


def fetch(url, path, expected=None):
    if path.exists():
        data = path.read_bytes()
    else:
        with urllib.request.urlopen(url, timeout=600) as response:
            data = response.read()
        if expected and hashlib.sha512(data).hexdigest() != expected:
            raise ValueError("来源校验失败：" + path.name)
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open("xb") as output:
            output.write(data)
    if expected and hashlib.sha512(data).hexdigest() != expected:
        raise ValueError("已有源码校验失败：" + path.name)
    return {"path": path.relative_to(ROOT).as_posix(), "url": url, "bytes": len(data), "sha256": hashlib.sha256(data).hexdigest(), "sha512_verified": bool(expected)}


def package(entry):
    name, commit = entry["o"], entry["c"]
    dest = ROOT / "source/native/alpine" / name
    base = f"https://raw.githubusercontent.com/alpinelinux/aports/{commit}/main/{name}/"
    build = fetch(base + "APKBUILD", dest / "APKBUILD")
    text = (dest / "APKBUILD").read_text()
    checks = re.findall(r"^([0-9a-f]{128})\s+([^\s]+)$", text, re.M)
    materials = [build]
    for expected, filename in checks:
        if filename.endswith((".tar.gz", ".tar.xz", ".tar.bz2", ".tgz", ".zip")):
            url = "https://distfiles.alpinelinux.org/distfiles/v3.23/" + filename
        else:
            url = base + filename
        materials.append(fetch(url, dest / filename, expected))
    return {"package": entry["P"], "version": entry["V"], "license": entry["L"], "aports_commit": commit, "files": materials}


def main():
    entries = []
    for block in (ROOT / "verification/build-packages.txt").read_text().split("\n\n"):
        entry = dict(line.split(":", 1) for line in block.splitlines() if ":" in line)
        if entry.get("P") in NAMES:
            entries.append(entry)
    missing = NAMES - {e["P"] for e in entries}
    if missing:
        raise ValueError("缺少实际构建版本：" + str(sorted(missing)))
    results, failures = [], []
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        pending = {pool.submit(package, entry): entry for entry in entries}
        for future in concurrent.futures.as_completed(pending):
            entry = pending[future]
            try:
                results.append(future.result())
                print("源码及补丁已校验：" + entry["o"], flush=True)
            except Exception as error:
                failures.append({"package": entry["P"], "error": str(error)})
                print("材料未完成：" + entry["o"] + " " + str(error), flush=True)
    runtime = []
    for name, url in {
        "GCC-GPL-3.0.txt": "https://raw.githubusercontent.com/gcc-mirror/gcc/releases/gcc-15.2.0/COPYING3",
        "GCC-Runtime-Library-Exception.txt": "https://raw.githubusercontent.com/gcc-mirror/gcc/releases/gcc-15.2.0/COPYING.RUNTIME",
        "Rust-MIT.txt": "https://raw.githubusercontent.com/rust-lang/rust/1.91.1/LICENSE-MIT",
        "Rust-Apache-2.0.txt": "https://raw.githubusercontent.com/rust-lang/rust/1.91.1/LICENSE-APACHE",
    }.items():
        runtime.append(fetch(url, ROOT / "verification/license-materials/runtime" / name))
    result = {"packages": results, "compiler_runtime_licenses": runtime, "failures": failures, "complete": not failures}
    (ROOT / "verification/native-source-materials.json").write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    raise SystemExit(bool(failures))


if __name__ == "__main__":
    main()
