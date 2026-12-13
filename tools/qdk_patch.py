import hashlib
from pathlib import Path
import sys

QINSTALL_SHA256 = "be4f8ea4fcfbf84f589fcaf6c7c86a564768c8d2c9d127c4a4da11c878144fa2"
QBUILD_SHA256 = "1befc04f8226656be498d347f68a7f98b2dc32e269d8a4d23eb2874901bc975d"

START_FAILED = '[$PREFIX] Failed to install $QPKG_DISPLAY_NAME $QPKG_VER. Service readiness or application enable state could not be confirmed.'

QINSTALL_REPLACEMENTS = [
    ("\t\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM start\n\t\t$CMD_SLEEP 5\n\t\t$CMD_SYNC\n\tfi\n}",
     "\t\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM start\n\t\tqdk_service_status=$?\n\t\t$CMD_SLEEP 5\n\t\t$CMD_SYNC\n\t\treturn $qdk_service_status\n\tfi\n}"),
    ("\t\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM stop\n\t\t$CMD_SLEEP 5\n\t\t$CMD_SYNC\n\tfi\n}",
     "\t\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM stop\n\t\tqdk_service_status=$?\n\t\t$CMD_SLEEP 5\n\t\t$CMD_SYNC\n\t\treturn $qdk_service_status\n\tfi\n}"),
    ("\t\tenable_qpkg\n\t\tstart_service || disable_qpkg\n",
     "\t\tenable_qpkg || return 1\n\t\tstart_service || { disable_qpkg; return 1; }\n"),
    ("\telse\n\t\tdisable_qpkg\n\tfi\n}\nset_qpkg_config(){",
     "\telse\n\t\tdisable_qpkg || return 1\n\tfi\n}\nset_qpkg_config(){"),
    ("\t[ -n \"$(command -v $1)\" ] && $1\n\tcd $SYS_EXTRACT_DIR\n",
     "\tif [ -n \"$(command -v $1)\" ]; then\n\t\t$1 || err_log \"[$PREFIX] Failed to install $QPKG_DISPLAY_NAME $QPKG_VER. Package routine $1 failed.\"\n\tfi\n\tcd $SYS_EXTRACT_DIR\n"),
    ("\tget_qpkg_status\n\tstop_service\n",
     "\tget_qpkg_status\n\tstop_service || err_log \"[$PREFIX] Failed to install $QPKG_DISPLAY_NAME $QPKG_VER. The running service could not be stopped; payload replacement was not started.\"\n"),
    ("\t$CMD_SYNC\n\n\t##system pop up log when QPKG has installed\n",
     "\t$CMD_SYNC\n\tset_qpkg_status || { $CMD_ECHO \"" + START_FAILED + "\" 1>&2; set_progress_fail; exit 1; }\n\n\t##system pop up log when QPKG has installed\n"),
    ("\t# This also starts the service program if the QPKG is enabled.\n\tset_qpkg_status\n\n", ""),
    ("if [ -x $SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM ]; then\n\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM stop\n\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM remove\n",
     "if [ -x $SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM ]; then\n\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM stop || exit 1\n\t$SYS_INIT_DIR/$QPKG_SERVICE_PROGRAM remove || exit 1\n"),
]

QBUILD_REPLACEMENTS = [
    ("\t( cd \\$_EXTRACT_DIR && /bin/sh ${QDK_INSTALL_SCRIPT##*/} || echo \"Installation Abort.\" )\n",
     "\t( cd \\$_EXTRACT_DIR && /bin/sh ${QDK_INSTALL_SCRIPT##*/} ) || { echo \"Installation Abort.\"; /bin/rm -fr \\$_EXTRACT_DIR; exit 1; }\n"),
]

def _apply(data, expected_sha256, replacements, name):
    if hashlib.sha256(data).hexdigest() != expected_sha256:
        raise ValueError(name + " 不是固定的 QDK 2.5.3 原文")
    text = data.decode("utf-8")
    for old, new in replacements:
        if text.count(old) != 1:
            raise ValueError(name + " 补丁锚点不是唯一匹配：" + old.splitlines()[0].strip())
        text = text.replace(old, new)
    return text.encode("utf-8")


def patch_qinstall(data):
    text = _apply(data, QINSTALL_SHA256, QINSTALL_REPLACEMENTS, "qinstall.sh").decode("utf-8")
    start = text.index("codesigning_extract_data(){")
    end = text.index("extract_config(){", start)
    extract = text[start:end]
    for old, new in (("$CMD_TAR xvf ", "$CMD_TAR xovf "),
                     ("$CMD_TAR xv ", "$CMD_TAR xov "),
                     ("$CMD_TAR xf ", "$CMD_TAR xof "),
                     ("$CMD_TAR x ", "$CMD_TAR xo ")):
        extract = extract.replace(old, new)
    return (text[:start] + extract + text[end:]).encode("utf-8")


def patch_qbuild(data):
    return _apply(data, QBUILD_SHA256, QBUILD_REPLACEMENTS, "qbuild")


def main():
    if len(sys.argv) != 2:
        raise SystemExit("用法：qdk_patch.py <临时 QDK 副本目录>")
    root = Path(sys.argv[1])
    files = [(root / relative, patch((root / relative).read_bytes()))
             for relative, patch in (("scripts/qinstall.sh", patch_qinstall), ("bin/qbuild", patch_qbuild))]
    for path, data in files:
        path.write_bytes(data)


if __name__ == "__main__":
    main()
