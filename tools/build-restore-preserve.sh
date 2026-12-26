#!/bin/sh
# Run ONLY through build-native.py's supported enter(rootfs, project, ...) API.
# Reuses installed musl dependencies; never trusts .prepared or overwrites peers.
set -eu
# Offline verification only: reuse the existing testbed; no install/relink/copy
# into formal outputs, no downloads, permissions or host configuration changes.
if [ "${1:-}" = --backup-transfer-test-only ] || [ "${1:-}" = --backup-steps-test-only ] || [ "${1:-}" = --backup-prepare-test-only ]; then
    python3 - "$1" <<'PY'
from pathlib import Path
import hashlib,json,shutil,subprocess,sys,tarfile,tempfile
root=Path('/project')
steps_test=sys.argv[1]=='--backup-steps-test-only'
prepare_test=sys.argv[1]=='--backup-prepare-test-only'
kind='prepare' if prepare_test else 'steps' if steps_test else 'transfer'
parent=root/('verification/backup-prepare' if prepare_test else 'verification/backup-steps-1221' if steps_test else 'verification/backup-transfer-1200'); parent.mkdir(exist_ok=True)
work=Path(tempfile.mkdtemp(prefix='offline-',dir=parent))
print('Offline '+kind+' verification: '+str(work),flush=True)
def sha(p): return hashlib.sha256(p.read_bytes()).hexdigest()
protected=[p for base in ('x86_64/tools','x86_64/bin','source/native/relink') for p in (root/base).rglob('*') if p.is_file()]
protected += [parent/n for n in ('baseline.c','transfer.c') if (parent/n).exists()]
if steps_test or prepare_test:
    protected += [p for p in (root/'verification/backup-transfer-1200').rglob('*') if p.is_file()]
if prepare_test:
    protected += [p for p in (root/'verification/backup-steps-1221').rglob('*') if p.is_file()]
protected += [root/'source/native/sources.lock.json', *[p for p in (root/'source/native/archives').iterdir() if p.is_file()]]
before={str(p.relative_to(root)):sha(p) for p in protected}
entry=json.loads((root/'source/native/sources.lock.json').read_text())['libimobiledevice']
assert entry['ref']=='9d5151f2200f7cc52a2c243df30106b71dfca429'
archive=root/'source/native/archives'/entry['archive']
assert sha(archive)==entry['sha256']=='b91f69a06b83d34fd45b5b0fc050c3121510944fbd80e0f98403113b651a3c4f'
src=work/'source'; src.mkdir()
with tarfile.open(archive) as bundle: bundle.extractall(src,filter='data')
nested=next(src.iterdir())
for p in nested.iterdir(): p.rename(src/p.name)
nested.rmdir()
patches=sorted((root/'source/iphonebackup/third_party/patches/libimobiledevice').glob('*.patch'),key=lambda p:(p.name!='mobilebackup2-hello-cleanup.patch',p.name))
assert [p.name for p in patches]==['mobilebackup2-hello-cleanup.patch','backup-activity-records.patch','backup-client-initialization.patch','backup-handshake-diagnostics.patch','backup-operation-records.patch','backup-prepare-gate.patch','backup-transfer-records.patch','restore-preserve-files.patch','snapshot-copy-replace.patch']
with (work/'patch-chain.log').open('w') as log:
    log.write('archive '+entry['ref']+' sha256 '+sha(archive)+'\n')
    for p in patches:
        log.write('Applying '+p.name+' sha256 '+sha(p)+'\n'); log.flush()
        with p.open('rb') as stream:
            subprocess.run(['patch','--batch','--fuzz=0','-p1'],cwd=src,stdin=stream,stdout=log,stderr=subprocess.STDOUT,check=True)
old=Path('/build/src/libimobiledevice')
for sub in ('src','include','common'):
    for p in (src/sub).rglob('*'):
        if p.is_file() and p.suffix in ('.c','.h'):
            assert sha(p)==sha(old/p.relative_to(src)), 'reused library source mismatch: '+str(p)
lib=Path('/opt/static/lib/libimobiledevice-1.0.a')
assert sha(lib)==sha(old/'src/.libs/libimobiledevice-1.0.a')
assert sha(lib)==sha(root/'source/native/relink/lib/libimobiledevice-1.0.a')
shutil.copyfile(old/'config.h',src/'config.h')
env={'PKG_CONFIG_PATH':'/opt/static/lib/pkgconfig','PATH':'/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin'}
libs=subprocess.check_output(['/build/pkg-config-static','--cflags','--libs','libimobiledevice-1.0','libimobiledevice-glue-1.0','libplist-2.0'],text=True,env=env).split()
incs=['-DHAVE_CONFIG_H',*['-I'+str(src/d) for d in ('','tools','include','common')]]
commands=[]; test_hashes={}
for name in ('backup_transfer','backup_activity','backup_prepare','restore_preserve','snapshot_copy','idevicebackup2'):
    source=src/'tools/idevicebackup2.c' if name=='idevicebackup2' else root/('source/iphonebackup/tools/'+name+'_test.c')
    binary=work/name
    cmd=['gcc','-O2','-std=gnu11','-march=x86-64','-mtune=generic','-fPIC','-static',*(['-pthread'] if name=='backup_prepare' else []),*incs,str(source),*libs,'-o',str(binary)]
    commands.append(cmd)
    with (work/(name+'-build.log')).open('w') as log: subprocess.run(cmd,stdout=log,stderr=subprocess.STDOUT,check=True)
    run=[str(binary),'--version'] if name=='idevicebackup2' else [str(binary)]
    with (work/(name+'-test.log')).open('w') as log: subprocess.run(run,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=60)
    test_hashes[name]=sha(source)
if steps_test:
    assert 'backup steps:' in (work/'backup_activity-test.log').read_text()
    for option in ('--version','--help'):
        probe=subprocess.run([str(work/'idevicebackup2'),option],env={**env,'IOSBK_BACKUP_STEPS':'1'},stdout=subprocess.PIPE,stderr=subprocess.PIPE,check=True,timeout=10)
        assert b'IOSBK_STEP' not in probe.stdout+probe.stderr
    (work/'steps-probe-test.log').write_text('PASS: opt-in --version and --help emit no steps and do not contact devices.\n')
assert 'backup prepare:' in (work/'backup_prepare-test.log').read_text()
for option in ('--version','--help'):
    probe=subprocess.run([str(work/'idevicebackup2'),option],env={**env,'IOSBK_BACKUP_PREPARE_FD':'3'},stdout=subprocess.PIPE,stderr=subprocess.PIPE,check=True,timeout=10)
    assert b'IOSBACKUP_BACKUP_PREPARE:' not in probe.stdout+probe.stderr
    if option=='--version': assert b'IOSBACKUP_BACKUP_PREPARE_V1' in probe.stdout.splitlines()
(work/'prepare-probe-test.log').write_text('PASS: fd3 opt-in --version and --help do not enter the preparation gate.\n')
version=(work/'idevicebackup2-test.log').read_text().splitlines()
assert 'IOSBACKUP_BACKUP_PREPARE_V1' in version
assert 'IOSBACKUP_BACKUP_TRANSFER_V1' in version and 'IOSBACKUP_RESTORE_PRESERVE_V1' in version and 'IOSBACKUP_COPY_REPLACE_V1' in version
assert 'INTERP' not in subprocess.check_output(['readelf','-l',str(work/'idevicebackup2')],text=True)
assert 'NEEDED' not in subprocess.check_output(['readelf','-d',str(work/'idevicebackup2')],text=True)
for p,digest in before.items(): assert sha(root/p)==digest, 'protected output changed: '+p
evidence={'archive_ref':entry['ref'],'archive_sha256':sha(archive),'patches':{p.name:sha(p) for p in patches},'patch_fuzz':0,'reused_library_sha256':sha(lib),'config_sha256':sha(src/'config.h'),'source_sha256':test_hashes,'compile_commands':commands,'protected_unchanged':before,'capabilities':version,'static_elf':True,'tests_passed':['backup_transfer','backup_activity','backup_prepare','restore_preserve','snapshot_copy'],'operation_records_tested':steps_test,'backup_prepare_tested':True}
(work/'evidence.json').write_text(json.dumps(evidence,indent=2)+'\n')
for name in ('backup_transfer','backup_activity','backup_prepare','restore_preserve','snapshot_copy'): print((work/(name+'-test.log')).read_text().splitlines()[-1],flush=True)
print('PASS: full sorted patch chain --fuzz=0; five offline tests; protected files unchanged. Evidence: '+str(work/'evidence.json'),flush=True)
PY
    exit 0
fi
export CC='gcc -static' CFLAGS='-O2 -march=x86-64 -mtune=generic -fPIC'
export LDFLAGS='-static' PKG_CONFIG_PATH=/opt/static/lib/pkgconfig
export PKG_CONFIG=/build/pkg-config-static
work=$(mktemp -d /build/restore-preserve-XXXXXX)
export RESTORE_BUILD="$work"
mkdir -p /project/verification/restore-preserve /project/verification/native-tests
python3 - <<'PY'
from pathlib import Path
import hashlib,json,os,re,subprocess,tarfile
root=Path('/project'); work=Path(os.environ['RESTORE_BUILD'])
entry=json.loads((root/'source/native/sources.lock.json').read_text())['libimobiledevice']
assert entry['ref']=='9d5151f2200f7cc52a2c243df30106b71dfca429'
archive=root/'source/native/archives'/entry['archive']
def sha(p): return hashlib.sha256(p.read_bytes()).hexdigest()
assert sha(archive)==entry['sha256']=='b91f69a06b83d34fd45b5b0fc050c3121510944fbd80e0f98403113b651a3c4f'
with tarfile.open(archive) as bundle: bundle.extractall(work,filter='data')
src=next(work.iterdir()); src.rename(work/'source'); src=work/'source'
patches={}
for patch in sorted((root/'source/iphonebackup/third_party/patches/libimobiledevice').glob('*.patch'),key=lambda p:(p.name!='mobilebackup2-hello-cleanup.patch',p.name)):
    print('Applying '+patch.name,flush=True)
    with patch.open('rb') as stream: subprocess.run(['patch','--batch','--fuzz=0','-p1'],cwd=src,stdin=stream,check=True)
    patches[patch.name]=sha(patch)
version=re.search(r'^Version\s+(\S+)',(src/'NEWS').read_text(),re.M).group(1)
(src/'.tarball-version').write_text(version+'-git-'+entry['ref'][:7]+'\n')
# The changed code is CLI-only. Confirm reused library source and static archive
# match the freshly patched baseline and the shipped relink dependency.
old=Path('/build/src/libimobiledevice')
for sub in ('src','include','common'):
    for p in (src/sub).rglob('*'):
        if p.is_file() and p.suffix in ('.c','.h'):
            assert sha(p)==sha(old/p.relative_to(src)), 'reused source mismatch: '+str(p)
lib=Path('/opt/static/lib/libimobiledevice-1.0.a')
assert sha(lib)==sha(old/'src/.libs/libimobiledevice-1.0.a')
assert sha(lib)==sha(root/'source/native/relink/lib/libimobiledevice-1.0.a')
peers={str(p.relative_to(root)):sha(p) for base in ('x86_64/tools','x86_64/bin') for p in (root/base).iterdir() if p.is_file() and p.name!='idevicebackup2'}
(work/'evidence.json').write_text(json.dumps({'archive_sha256':sha(archive),'patches':patches,'reused_libimobiledevice_sha256':sha(lib),'peers_before':peers},indent=2)+'\n')
print('Fresh locked source: '+str(src),flush=True)
PY
cd "$work/source"
autoreconf -fi > "$work/configure.log" 2>&1
/bin/bash ./configure --prefix=/opt/static --disable-shared --enable-static --without-cython --without-readline --with-openssl >> "$work/configure.log" 2>&1
incs="-DHAVE_CONFIG_H -I$work/source -I$work/source/tools -I$work/source/include -I$work/source/common"
libs=$($PKG_CONFIG --cflags --libs libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0)
gcc $CFLAGS $incs $($PKG_CONFIG --cflags libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0) -c tools/idevicebackup2.c -o "$work/idevicebackup2.o"
gcc -static "$work/idevicebackup2.o" $libs -o "$work/idevicebackup2"
for name in restore_preserve backup_activity backup_transfer backup_prepare snapshot_copy; do
    gcc $CFLAGS $incs -static -pthread "/project/source/iphonebackup/tools/${name}_test.c" $libs -o "$work/${name}_test"
    "$work/${name}_test" > "/project/verification/restore-preserve/${name}-test.log" 2>&1
    cp "$work/${name}_test" "/project/verification/native-tests/${name}_test"
done
strip "$work/idevicebackup2"
"$work/idevicebackup2" --version > /project/verification/restore-preserve/version.txt
python3 - <<'PY'
from pathlib import Path
import hashlib,json,os,shutil,subprocess
root=Path('/project'); work=Path(os.environ['RESTORE_BUILD'])
def sha(p): return hashlib.sha256(p.read_bytes()).hexdigest()
elf=subprocess.check_output(['readelf','-l',str(work/'idevicebackup2')],text=True)
assert 'INTERP' not in elf
assert 'NEEDED' not in subprocess.check_output(['readelf','-d',str(work/'idevicebackup2')],text=True)
assert 'IOSBACKUP_RESTORE_PRESERVE_V1' in (root/'verification/restore-preserve/version.txt').read_text().splitlines()
assert 'IOSBACKUP_BACKUP_TRANSFER_V1' in (root/'verification/restore-preserve/version.txt').read_text().splitlines()
assert 'IOSBACKUP_COPY_REPLACE_V1' in (root/'verification/restore-preserve/version.txt').read_text().splitlines()
assert 'IOSBACKUP_BACKUP_PREPARE_V1' in (root/'verification/restore-preserve/version.txt').read_text().splitlines()
for option in ('--version','--help'):
    probe=subprocess.run([str(work/'idevicebackup2'),option],env={**os.environ,'IOSBK_BACKUP_PREPARE_FD':'3'},stdout=subprocess.PIPE,stderr=subprocess.PIPE,check=True,timeout=10)
    assert b'IOSBACKUP_BACKUP_PREPARE:' not in probe.stdout+probe.stderr
    if option=='--version': assert b'IOSBACKUP_BACKUP_PREPARE_V1' in probe.stdout.splitlines()
evidence=json.loads((work/'evidence.json').read_text())
for p,digest in evidence['peers_before'].items(): assert sha(root/p)==digest,'unrelated output changed: '+p
relink=root/'source/native/relink/idevicebackup2'; relink.mkdir(exist_ok=True)
shutil.copyfile(work/'idevicebackup2.o',relink/'idevicebackup2.o')
shutil.copyfile(work/'source/config.h',relink/'config.h')
linklibs=subprocess.check_output(['/build/pkg-config-static','--libs','libimobiledevice-1.0','libimobiledevice-glue-1.0','libplist-2.0'],text=True).split()
subprocess.run(['gcc','-static',str(relink/'idevicebackup2.o'),*linklibs,'-o',str(work/'relinked')],check=True)
subprocess.run(['strip',str(work/'relinked')],check=True)
assert sha(work/'relinked')==sha(work/'idevicebackup2'), 'shipped object relink differs'
shutil.copyfile(work/'idevicebackup2',root/'x86_64/tools/idevicebackup2')
evidence.update({'build_directory':str(work),'static_elf':True,'shipped_object_relink_identical':True,'capability':'IOSBACKUP_RESTORE_PRESERVE_V1','idevicebackup2_sha256':sha(root/'x86_64/tools/idevicebackup2'),'object_sha256':sha(relink/'idevicebackup2.o'),'test_sha256':sha(root/'source/iphonebackup/tools/restore_preserve_test.c'),'backup_prepare_test_sha256':sha(root/'source/iphonebackup/tools/backup_prepare_test.c'),'snapshot_copy_test_sha256':sha(root/'source/iphonebackup/tools/snapshot_copy_test.c'),'capabilities':(root/'verification/restore-preserve/version.txt').read_text().splitlines(),'unchanged_peer_outputs':len(evidence['peers_before']),'link_command':'gcc -static idevicebackup2.o $(PKG_CONFIG_PATH=/opt/static/lib/pkgconfig /build/pkg-config-static --libs libimobiledevice-1.0 libimobiledevice-glue-1.0 libplist-2.0) -o idevicebackup2'})
(root/'verification/restore-preserve/build-evidence.json').write_text(json.dumps(evidence,indent=2)+'\n')
shutil.copyfile(work/'configure.log',root/'verification/restore-preserve/configure.log')
print(json.dumps({k:v for k,v in evidence.items() if k!='peers_before'},indent=2))
PY
