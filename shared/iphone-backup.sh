#!/bin/sh
CONF=/etc/config/qpkg.conf
QPKG_NAME="iPhoneBackup"
QPKG_ROOT=`/sbin/getcfg $QPKG_NAME Install_Path -f ${CONF}`
export QNAP_QPKG=$QPKG_NAME

# 清除外部加载器设置，避免影响服务脚本调用的 QTS 系统命令。
unset LD_PRELOAD LD_AUDIT LD_DEBUG LD_DEBUG_OUTPUT LD_LIBRARY_PATH
# 主程序只接受 IANA 时区名，QTS 环境里的 TZ 写法不同；不传时使用程序默认的 Asia/Shanghai。
unset TZ
PATH=/bin:/sbin:/usr/bin:/usr/sbin
export PATH
trap '' HUP
[ -n "$QPKG_ROOT" ] && [ -d "$QPKG_ROOT" ] || { printf '%s\n' "未找到 QTS 登记的安装目录。" >&2; exit 1; }
# 避免主进程继承安装程序随后清理的临时工作目录。
cd "$QPKG_ROOT" || exit 1
QPKG_ROOT=$(pwd -P) || exit 1

RUN_USER=""
if [ -f "$QPKG_ROOT/etc/service-user" ]; then
    IFS= read -r RUN_USER < "$QPKG_ROOT/etc/service-user"
    case "$RUN_USER" in ''|*[!a-zA-Z0-9_.-]*|-*) printf '%s\n' '应用运行账户配置无效。' >&2; exit 1;; esac
    RUN_UID=$(id -u "$RUN_USER" 2>/dev/null) || { printf '%s\n' '应用运行账户不存在。' >&2; exit 1; }
    [ "$RUN_UID" != 0 ] || { printf '%s\n' '应用运行账户不能使用 root。' >&2; exit 1; }
fi

RUN_DIR="$QPKG_ROOT/run"
if [ -f "$QPKG_ROOT/etc/runtime-dir" ]; then
    IFS= read -r RUN_DIR < "$QPKG_ROOT/etc/runtime-dir"
    case "$RUN_DIR" in /) exit 1;; /*) ;; *) printf '%s\n' '应用通信目录必须是绝对路径。' >&2; exit 1;; esac
fi

CORE="$QPKG_ROOT/bin/iphonebackup"
PIDFILE="$RUN_DIR/iphonebackup.pid"
LOGFILE="$QPKG_ROOT/logs/startup.log"
STORAGE_CONFIG="$QPKG_ROOT/var/storage.json"
# 网页登录用的用户名和加密后的密码，在“系统设置 → 用户”里创建；没有这个文件时打开页面不用登录。
ACCOUNT_FILE="$QPKG_ROOT/var/account.json"
USBMUXD_BIN="$QPKG_ROOT/tools/usbmuxd-private"
USB_PIDFILE="$RUN_DIR/usbmuxd.pid"
USB_SOCKET="$RUN_DIR/usbmuxd.sock"
USB_LOG="$QPKG_ROOT/logs/usbmuxd-root.log"
USB_MARKER="$RUN_DIR/usbmuxd.external"
USB_BINARY_ID="$RUN_DIR/usbmuxd.binary-id"

mkdir -p "$RUN_DIR" "$QPKG_ROOT/logs" || exit 1

log() {
    printf '[%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$1" >> "$LOGFILE"
    printf '%s\n' "$1"
}

# 满 2MB 的日志改名封存到 logs/archive 后另起新文件，旧记录全部保留；只在写它的进程尚未启动时调用，封存失败就继续写原文件。
rotate_log() {
    local base size stamp target n=0
    [ -f "$1" ] && [ ! -L "$1" ] || return 0
    size=$(stat -c '%s' "$1" 2>/dev/null) || return 0
    [ "$size" -ge 2097152 ] || return 0
    mkdir -p "$QPKG_ROOT/logs/archive" || return 0
    base=${1##*/}
    base=${base%.log}
    stamp=$(date '+%Y%m%d-%H%M%S')
    target="$QPKG_ROOT/logs/archive/$base-$stamp.log"
    while [ -e "$target" ] || [ -L "$target" ]; do
        n=$((n + 1))
        target="$QPKG_ROOT/logs/archive/$base-$stamp-$n.log"
    done
    mv "$1" "$target" 2>/dev/null || return 0
}

write_pid() {
    if [ -e "$1" ] || [ -L "$1" ]; then
        [ -f "$1" ] && [ ! -L "$1" ] && [ "$(stat -c '%h' "$1")" = 1 ] || return 1
    fi
    printf '%s\n' "$2" > "$1"
}

alive() {
    local state
    kill -0 "$1" 2>/dev/null || return 1
    read -r state < "/proc/$1/stat" || return 1
    state=${state##*) }
    case "$state" in Z\ *|X\ *) return 1;; esac
}

running() {
    PID=""
    [ -f "$PIDFILE" ] && [ ! -L "$PIDFILE" ] || return 1
    read -r PID < "$PIDFILE" || return 1
    case "$PID" in ''|*[!0-9]*|0|1) PID=""; return 1;; esac
    alive "$PID" && [ "$(readlink "/proc/$PID/exe")" = "$CORE" ] || { PID=""; return 1; }
}

process_uid() {
    sed -n 's/^Uid:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "/proc/$1/status" 2>/dev/null | head -n 1
}

root_usbmuxd_running() {
    local pid uid exe
    [ -f "$USB_PIDFILE" ] && [ ! -L "$USB_PIDFILE" ] || return 1
    read -r pid < "$USB_PIDFILE" || return 1
    case "$pid" in ''|*[!0-9]*|0|1) return 1;; esac
    alive "$pid" || return 1
    # 升级替换二进制后，旧进程的 exe 链接会带 " (deleted)" 后缀；去掉后再比较，
    # 否则误判 root USB 未运行，跳过停旧启新，新进程抢不到旧进程占的私有锁。
    exe=$(readlink "/proc/$pid/exe")
    exe=${exe% (deleted)}
    [ "$exe" = "$USBMUXD_BIN" ] || return 1
    uid=$(process_uid "$pid") || return 1
    [ "$uid" = 0 ]
}

pairing_dir() {
    local data_root
    if [ -f "$STORAGE_CONFIG" ]; then
        data_root=$(sed -n 's/.*"data_root"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$STORAGE_CONFIG" | head -n 1)
        case "$data_root" in /*) printf '%s/lockdown\n' "$data_root"; return 0;; esac
    fi
    printf '%s/var/setup/lockdown\n' "$QPKG_ROOT"
}

stop_nonroot_usbmuxd() {
    local p executable pid uid count=0
    for p in /proc/[0-9]*; do
        executable=$(readlink "$p/exe" 2>/dev/null) || continue
        [ "$executable" = "$USBMUXD_BIN" ] || continue
        pid=${p#/proc/}
        uid=$(process_uid "$pid") || continue
        [ "$uid" != 0 ] || continue
        kill "$pid" 2>/dev/null
    done
    while [ "$count" -lt 5 ]; do
        local found=0
        for p in /proc/[0-9]*; do
            executable=$(readlink "$p/exe" 2>/dev/null) || continue
            [ "$executable" = "$USBMUXD_BIN" ] || continue
            pid=${p#/proc/}
            uid=$(process_uid "$pid") || continue
            [ "$uid" != 0 ] || continue
            found=1
        done
        [ "$found" = 0 ] && return 0
        sleep 1
        count=$((count + 1))
    done
    return 1
}

mark_external_usbmuxd() {
    printf '%s\n' 1 > "$USB_MARKER" || return 1
    chmod 0644 "$USB_MARKER" || return 1
    [ -f "$USB_PIDFILE" ] && chmod 0644 "$USB_PIDFILE"
    return 0
}

usbmuxd_binary_id() {
    sha256sum "$USBMUXD_BIN" 2>/dev/null | sed -n 's/^\([0-9a-f][0-9a-f]*\).*/\1/p' | head -n 1
}

# 升级会替换 tools/usbmuxd-private；运行中的旧进程不会自动加载新二进制，
# 用启动时记录的二进制摘要识别版本变化并重启 root USB 服务。
root_usbmuxd_outdated() {
    local current recorded
    current=$(usbmuxd_binary_id)
    [ -n "$current" ] || return 1
    recorded=""
    if [ -f "$USB_BINARY_ID" ] && [ ! -L "$USB_BINARY_ID" ]; then
        read -r recorded < "$USB_BINARY_ID"
    fi
    [ "$current" != "$recorded" ]
}

stop_root_usbmuxd() {
    local pid count=0
    root_usbmuxd_running || return 0
    read -r pid < "$USB_PIDFILE" || return 1
    kill "$pid" 2>/dev/null
    while [ "$count" -lt 10 ]; do
        alive "$pid" || return 0
        sleep 1
        count=$((count + 1))
    done
    # usbmuxd 只在主循环 ppoll 时放开 SIGTERM；主线程卡在 USB 调用时信号一直挂起，只能强制结束。
    if running; then
        log "root USB 服务未响应退出信号，但网页服务仍在运行（PID: $PID），可能有备份进行中，不强制结束。"
        return 1
    fi
    log "root USB 服务 10 秒未响应退出信号，强制结束（PID: $pid）。"
    kill -9 "$pid" 2>/dev/null
    count=0
    while [ "$count" -lt 5 ]; do
        alive "$pid" || return 0
        sleep 1
        count=$((count + 1))
    done
    return 1
}

# 卸载或换运行方式后，上次留下的 root USB 服务仍占着手机的 USB 接口，新启动的服务连不上手机。
# 只在网页服务没有运行时处理；本次安装仍在用的那个（有标记且登记在 PID 文件里）保留。
stop_stale_root_usbmuxd() {
    local p exe pid keep="" stale="" left="" count=0
    [ "$(id -u)" = 0 ] || return 0
    running && return 0
    if [ -f "$USB_MARKER" ] && root_usbmuxd_running; then
        read -r keep < "$USB_PIDFILE" || keep=""
    fi
    for p in /proc/[0-9]*; do
        exe=$(readlink "$p/exe" 2>/dev/null) || continue
        [ "${exe% (deleted)}" = "$USBMUXD_BIN" ] || continue
        pid=${p#/proc/}
        [ "$pid" != "$keep" ] || continue
        [ "$(process_uid "$pid")" = 0 ] || continue
        stale="$stale $pid"
    done
    [ -n "$stale" ] || return 0
    log "结束上次遗留的 root USB 服务进程：$stale"
    kill $stale 2>/dev/null
    while [ "$count" -lt 15 ]; do
        left=""
        for pid in $stale; do
            alive "$pid" && left="$left $pid"
        done
        [ -n "$left" ] || return 0
        if [ "$count" = 10 ]; then
            log "遗留的 root USB 服务进程 10 秒未响应退出信号，强制结束：$left"
            kill -9 $left 2>/dev/null
        fi
        sleep 1
        count=$((count + 1))
    done
    log "遗留的 root USB 服务进程仍未退出：$left；USB 连接可能不可用。"
    return 1
}

usb_socket_listening() {
    # 路径可能含空格，按行尾整段比较，不能只取最后一个字段。
    awk -v path=" $USB_SOCKET" '$4 == "00010000" && length($0) >= length(path) && substr($0, length($0) - length(path) + 1) == path { found = 1 } END { exit !found }' /proc/net/unix
}

# 空闲时不初始化 USB；这里确认通信服务已进入可接收发现请求的阶段。
usb_started_since() {
    [ -f "$USB_LOG" ] && tail -n +$(($1 + 1)) "$USB_LOG" | grep -q 'event=usbmuxd.control_ready'
}

ensure_root_usbmuxd() {
    local pairing count=0 current_id new_pid recorded usb_before=0
    [ "$(id -u)" = 0 ] || return 0
    [ -x "$USBMUXD_BIN" ] || { log "缺少 root USB 服务程序 $USBMUXD_BIN。"; return 1; }
    [ "$("$USBMUXD_BIN" --iosbk-discovery-profile 2>/dev/null)" = iosbackup-usb-discovery-v1 ] || { log "包内 USB 服务未包含按需发现功能，请更新应用程序文件。"; return 1; }
    if root_usbmuxd_running; then
        if root_usbmuxd_outdated; then
            log "root USB 服务程序已更新，重启以加载新版本。"
            stop_root_usbmuxd || { log "旧 root USB 服务未退出，暂不重启。"; return 1; }
        else
            mark_external_usbmuxd || { log "无法写入 root USB 服务标记：$USB_MARKER"; return 1; }
            return 0
        fi
    fi
    pairing=$(pairing_dir)
    [ -d "$pairing" ] || { log "配对目录尚未建立，暂不启动 root USB 服务：$pairing"; return 0; }
    stop_nonroot_usbmuxd || { log "旧的非 root USB 服务未退出，暂不启动 root USB 服务。"; return 1; }
    rotate_log "$USB_LOG"
    if [ -f "$USB_LOG" ]; then usb_before=$(wc -l < "$USB_LOG") || return 1; fi
    IOSBK_USBMUXD_RUN_DIR="$RUN_DIR" IOSBK_PAIRING_DIR="$pairing" \
        "$USBMUXD_BIN" < /dev/null >> "$USB_LOG" 2>&1 &
    new_pid=$!
    log "root USB 服务进程已启动（PID: $new_pid），等待通信端点就绪。"
    while [ "$count" -lt 20 ]; do
        alive "$new_pid" || { log "root USB 服务进程已退出（PID: $new_pid），请查看 $USB_LOG。"; return 1; }
        recorded=""
        [ -f "$USB_PIDFILE" ] && [ ! -L "$USB_PIDFILE" ] && read -r recorded < "$USB_PIDFILE"
        # 旧进程退出后不删除 socket 文件；只认新进程实际在监听的端点，避免对旧文件 chmod 后误判。
        if [ "$recorded" = "$new_pid" ] && [ -S "$USB_SOCKET" ] && usb_socket_listening && usb_started_since "$usb_before"; then
            chmod 0660 "$USB_SOCKET" || { log "无法设置 root USB 通信端点权限：$USB_SOCKET"; return 1; }
            if root_usbmuxd_running; then
                mark_external_usbmuxd || { log "无法写入 root USB 服务标记：$USB_MARKER"; return 1; }
                current_id=$(usbmuxd_binary_id)
                if [ -n "$current_id" ]; then
                    printf '%s\n' "$current_id" > "$USB_BINARY_ID"
                    chmod 0644 "$USB_BINARY_ID"
                else
                    log "未能记录 root USB 服务程序摘要，下次启动会再次重启该服务。"
                fi
                log "root USB 服务已启动，socket：$USB_SOCKET"
                return 0
            fi
        fi
        sleep 1
        count=$((count + 1))
    done
    log "root USB 服务未能在 20 秒内就绪，请查看 $USB_LOG。"
    return 1
}

leftovers() {
    local p executable pid uid
    LEFT=""
    for p in /proc/[0-9]*; do
        executable=$(readlink "$p/exe" 2>/dev/null)
        case "$executable" in
            "$USBMUXD_BIN")
                pid=${p#/proc/}
                uid=$(process_uid "$pid") || continue
                [ "$uid" != 0 ] || continue
                [ -f "$executable" ] && LEFT="$LEFT $pid"
                ;;
            "$QPKG_ROOT/tools/"*|"$QPKG_ROOT/bin/idevicemedia")
                [ -f "$executable" ] && LEFT="$LEFT ${p#/proc/}"
                ;;
        esac
    done
    [ -n "$LEFT" ]
}

stop_leftovers() {
    local count=0
    leftovers || return 0
    log "结束上次遗留的包内工具进程：$LEFT"
    kill $LEFT 2>/dev/null
    while leftovers && [ "$count" -lt 10 ]; do
        sleep 1
        count=$((count + 1))
    done
    if leftovers; then
        log "仍有包内工具进程未退出：$LEFT；不强杀，请确认没有备份在进行后再处理。"
        return 1
    fi
}

if [ -n "$RUN_USER" ] && [ "$(id -u)" != "$RUN_UID" ]; then
    [ "$(id -u)" = 0 ] || { printf '%s\n' '当前账户没有权限。请在命令前加 sudo 再执行一次。' >&2; exit 1; }
    case "$1" in
        # USB 服务没起来不拦网页：否则 QTS 会把整个应用判为启动失败并停用，连原因都看不到。
        start|restart) stop_stale_root_usbmuxd 2>> "$LOGFILE"; ensure_root_usbmuxd 2>> "$LOGFILE" || log "root USB 服务未就绪，USB 连接暂不可用；网页服务继续启动，原因见上方记录。";;
    esac
    exec /usr/bin/sudo -n -H -u "$RUN_USER" -- /bin/sh "$QPKG_ROOT/iphone-backup.sh" "$@"
fi

EXTERNAL_USB=0
[ -f "$USB_MARKER" ] && [ -S "$USB_SOCKET" ] && EXTERNAL_USB=1

start() {
    local pid port before count=0
    [ "$(/sbin/getcfg "$QPKG_NAME" Enable -u -d FALSE -f "$CONF")" = TRUE ] || { log "应用已停用。"; return 1; }
    running && { log "服务已在运行（PID: $PID）。"; return 0; }
    port=$(/sbin/getcfg "$QPKG_NAME" Web_Port -d '' -f "$CONF")
    case "$port" in ''|*[!0-9]*) log "QTS 未登记网页端口。"; return 1;; esac
    [ -x "$CORE" ] || { log "缺少可执行的主程序 $CORE。"; return 1; }
    stop_leftovers || return 1
    stop_stale_root_usbmuxd
    write_pid "$PIDFILE" "" || return 1
    before=0
    rotate_log "$LOGFILE"
    if [ -f "$LOGFILE" ]; then before=$(wc -l < "$LOGFILE") || return 1; fi
    IPHONEBACKUP_LISTEN_ADDR=0.0.0.0 PORT="$port" IPHONEBACKUP_AUTH_ENABLED=true IPHONEBACKUP_INSECURE_ALLOW_REMOTE=false IPHONEBACKUP_DEFAULT_LOCALE=zh-CN \
    IPHONEBACKUP_CONFIGS_DIR="$QPKG_ROOT/var/setup" IPHONEBACKUP_STORAGE_CONFIG="$STORAGE_CONFIG" IPHONEBACKUP_ACCOUNT_FILE="$ACCOUNT_FILE" IPHONEBACKUP_SHARE_CONFIG=/etc/config/smb.conf IPHONEBACKUP_VOLUME_CONFIG=/etc/volume.conf \
    IPHONEBACKUP_WIFI_BACKEND=native IPHONEBACKUP_BACKUPS_DIR= IPHONEBACKUP_PAIRING_DIR= IPHONEBACKUP_RUNTIME_DIR="$RUN_DIR" IPHONEBACKUP_USBMUXD_EXTERNAL="$EXTERNAL_USB" \
    IPHONEBACKUP_WEBUI_DIR="$QPKG_ROOT/webui" IPHONEBACKUP_TOOLS_DIR="$QPKG_ROOT/tools" IPHONEBACKUP_OPENSSL_CONF="$QPKG_ROOT/etc/iphonebackup-openssl.cnf" \
    IPHONEBACKUP_LIVE_MEDIA_TOOL="$QPKG_ROOT/bin/idevicemedia" IPHONEBACKUP_ENABLE_EXPERIMENTAL_OPERATIONS=true \
    SSL_CERT_FILE="$QPKG_ROOT/etc/ca-certificates.crt" \
        "$CORE" < /dev/null >> "$LOGFILE" 2>&1 &
    pid=$!
    if ! write_pid "$PIDFILE" "$pid"; then
        kill "$pid" 2>/dev/null
        return 1
    fi
    while [ "$count" -lt 40 ]; do
        running && [ "$PID" = "$pid" ] || break
        if tail -n +$((before + 1)) "$LOGFILE" | grep -q 'event=server.started'; then
            sleep 1
            running && [ "$PID" = "$pid" ] || break
            log "网页已启动（PID: $pid，端口: $port），存储位置请在网页中选择或查看。"
            return 0
        fi
        sleep 1
        count=$((count + 1))
    done
    if running && [ "$PID" = "$pid" ]; then
        log "服务进程在运行（PID: $pid），但 40 秒内未确认网页端口就绪，请查看 $LOGFILE；启动返回失败，保留进程和 PID 供检查。"
        return 1
    fi
    write_pid "$PIDFILE" ""
    log "服务启动失败，请查看 $LOGFILE。"
    return 1
}

stop() {
    local pid count=0
    if running; then
        pid=$PID
        kill "$pid" 2>/dev/null
        while running && [ "$PID" = "$pid" ] && [ "$count" -lt 45 ]; do
            sleep 1
            count=$((count + 1))
        done
        if running && [ "$PID" = "$pid" ]; then
            log "服务未确认停止，保留 PID；不会强杀可能正在写入备份的服务。"
            return 1
        fi
        log "服务已停止。"
    fi
    write_pid "$PIDFILE" "" || return 1
    stop_leftovers
}

status() {
    if running; then
        printf '服务运行中（PID: %s）。\n' "$PID"
    else
        printf '%s\n' '服务未运行。'
        return 1
    fi
}

# 忘记密码时用：只清除登录用的用户名和密码，之后打开页面不用登录；不停服务，不动备份和设置。
reset_password() {
    if rm -f "$ACCOUNT_FILE" "$QPKG_ROOT/var/auth_sessions.json" 2>/dev/null; then
        printf '%s\n' '已清除用户名和密码。现在打开“iPhone 备份”页面不用登录；想重新开启，到“系统设置 → 用户”里创建。备份数据没有改动。'
    else
        printf '%s\n' '没有清除成功：当前账户没有权限。请在命令前加 sudo 再执行一次。' >&2
        return 1
    fi
}

case "$1" in
    start) start;;
    stop|remove) stop;;
    restart) stop && start;;
    status) status;;
    reset-password) reset_password;;
    *) printf '%s\n' '用法：iphone-backup.sh {start|stop|restart|status|remove|reset-password}' >&2; exit 1;;
esac