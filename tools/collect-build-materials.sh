#!/bin/sh
set -eu
export CARGO_HOME=/build/cargo
export CARGO_NET_GIT_FETCH_WITH_CLI=true CARGO_HTTP_TIMEOUT=600 CARGO_HTTP_LOW_SPEED_LIMIT=1
cd /build/src/netmuxd
cargo metadata --locked --format-version 1 > /project/verification/netmuxd-metadata.json
cargo vendor --locked /build/vendor > /project/source/native/cargo-config.toml
src=/project/source/iphonebackup
bash "$src/scripts/collect_cargo_licenses.sh" \
    --metadata /project/verification/netmuxd-metadata.json \
    --lockfile /build/src/netmuxd/Cargo.lock \
    --inventory "$src/third_party/netmuxd-cargo-licenses.tsv" \
    --fallback-registry "$src/third_party/cargo-license-fallbacks.tsv" \
    --fallback-root "$src" \
    --canonical-license-map "$src/third_party/licenses/spdx-license-map.tsv" \
    --source-root /build/src/netmuxd \
    --cargo-root /build/cargo \
    --expected-count 245 \
    --expected-metadata-only-fallback-count 1 \
    --output /project/verification/license-materials/static-netmuxd-cargo
(cd /project/verification/license-materials/static-netmuxd-cargo && sha256sum -c SHA256SUMS)
tar -czf /project/source/native/cargo-vendor.tar.gz -C /build vendor
python3 - <<'PY'
from pathlib import Path
import hashlib,json,shutil,tarfile,zipfile
root=Path('/project')
licenses=root/'verification/license-materials/static-native'
files=[]
def save(name, relative, content):
    p=licenses/name/relative
    p.parent.mkdir(parents=True,exist_ok=True)
    p.write_bytes(content)
    files.append({'path':str(p.relative_to(root)),'sha256':hashlib.sha256(content).hexdigest()})
def is_license(name):
    upper=Path(name).name.upper()
    return upper.startswith(('COPYING','LICENSE','LICENCE','NOTICE','AUTHORS','COPYRIGHT','PATENTS'))
for base in [root/'source/native/archives',root/'source/native/alpine']:
    for archive in sorted(base.rglob('*')):
        if not archive.is_file(): continue
        name=archive.stem if base.name=='archives' else archive.parent.name
        if archive.name.endswith('.tar.gz'): name=name.removesuffix('.tar')
        if archive.name.endswith(('.tar.gz','.tar.xz','.tar.bz2','.tgz')):
            with tarfile.open(archive) as bundle:
                for member in bundle.getmembers():
                    if member.isfile() and is_license(member.name):
                        parts=Path(member.name).parts
                        if '..' in parts or Path(member.name).is_absolute(): raise ValueError('unsafe license path')
                        save(name,Path(*parts[1:]) if len(parts)>1 else Path(parts[0]),bundle.extractfile(member).read())
        elif archive.suffix=='.zip':
            with zipfile.ZipFile(archive) as bundle:
                for member in bundle.namelist():
                    if not member.endswith('/') and is_license(member):
                        parts=Path(member).parts
                        if '..' in parts or Path(member).is_absolute(): raise ValueError('unsafe license path')
                        save(name,Path(*parts[1:]) if len(parts)>1 else Path(parts[0]),bundle.read(member))
archive=root/'source/native/cargo-vendor.tar.gz'
report={'license_files':files,'cargo_vendor_sha256':hashlib.sha256(archive.read_bytes()).hexdigest(),
        'cargo_lock_sha256':hashlib.sha256(Path('/build/src/netmuxd/Cargo.lock').read_bytes()).hexdigest()}
(root/'verification/build-materials.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n')
(root/'source/native/materials.lock.json').write_text(json.dumps({k:v for k,v in report.items() if k!='license_files'},indent=2)+'\n')
PY
python3 /project/tools/flatten-licenses.py /project/verification/license-materials /project/shared/licenses
printf '源码依赖及许可证材料收集完成。\n'
