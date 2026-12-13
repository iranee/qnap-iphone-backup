/*
 * main.c
 *
 * Copyright (C) 2009-2019 Nikias Bassen <nikias@gmx.li>
 * Copyright (C) 2013-2014 Martin Szulecki <m.szulecki@libimobiledevice.org>
 * Copyright (C) 2009 Hector Martin <hector@marcansoft.com>
 * Copyright (C) 2009 Paul Sladen <libiphone@paul.sladen.org>
 *
 * This program is free software; you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 2 or version 3.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program; if not, write to the Free Software
 * Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA  02110-1301  USA
 */

// 2026-11-28 iPhoneBackup 修改：私有路径、前台监管、持有进程锁，不切换账户或修改已有目录权限。
// 2026-12-02 iPhoneBackup 修改：启动时把已有配对记录的属主对齐到配对目录。
// 2026-12-12 iPhoneBackup 修改：USB 整体出错停掉后，有已登记设备时每 30 秒自动重新初始化一次。
// 2026-12-13 iPhoneBackup 修改：通信目录里有 usb-restore.hold 时进入还原保持，不接管新设备、不重新扫描，
// 偶发的 USB 错误不再断开正在还原的手机。
#define _DEFAULT_SOURCE
#define _BSD_SOURCE
#define _GNU_SOURCE

#ifdef HAVE_CONFIG_H
#include <config.h>
#endif

#include <stdio.h>
#include <errno.h>
#include <string.h>
#include <stdlib.h>
#include <signal.h>
#include <unistd.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <fcntl.h>
#include <getopt.h>
#include <time.h>
#include <inttypes.h>
#include "discovery.h"

#include "log.h"
#include "usb.h"
#include "device.h"
#include "client.h"
#include "conf.h"

int config_adopt_records(const char *only);

static char socket_path[sizeof(((struct sockaddr_un *)0)->sun_path)];
static char lockfile[4096];
static volatile sig_atomic_t should_exit;
static int verbose;
int no_preflight = 1;

static int init_runtime(void)
{
	const char *run = getenv("IOSBK_USBMUXD_RUN_DIR");
	const char *pair = getenv("IOSBK_PAIRING_DIR");
	struct stat st;
	if (!run || run[0] != '/' || !pair || pair[0] != '/') {
		fprintf(stderr, "必须指定绝对路径 IOSBK_USBMUXD_RUN_DIR 和 IOSBK_PAIRING_DIR。\n");
		return -1;
	}
	if (stat(run, &st) || !S_ISDIR(st.st_mode) || stat(pair, &st) || !S_ISDIR(st.st_mode)) {
		fprintf(stderr, "通信目录或配对目录不存在，请由应用先创建。\n");
		return -1;
	}
	int n = snprintf(socket_path, sizeof(socket_path), "%s/usbmuxd.sock", run);
	if (n < 0 || (size_t)n >= sizeof(socket_path)) {
		fprintf(stderr, "私有通信端点路径过长。\n");
		return -1;
	}
	n = snprintf(lockfile, sizeof(lockfile), "%s/usbmuxd.pid", run);
	if (n < 0 || (size_t)n >= sizeof(lockfile)) {
		fprintf(stderr, "私有进程锁路径过长。\n");
		return -1;
	}
	return 0;
}

static int acquire_runtime_lock(void)
{
	int fd = open(lockfile, O_RDWR | O_CREAT | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK, 0600);
	if (fd < 0)
		return -1;
	struct stat st;
	struct flock lock = { .l_type = F_WRLCK, .l_whence = SEEK_SET };
	if (fstat(fd, &st) || !S_ISREG(st.st_mode) || st.st_nlink != 1) {
		close(fd);
		errno = EINVAL;
		return -1;
	}
	if (fcntl(fd, F_SETLK, &lock) || ftruncate(fd, 0)) {
		int saved = errno;
		close(fd);
		errno = saved;
		return -1;
	}
	char pid[32];
	int size = snprintf(pid, sizeof(pid), "%ld\n", (long)getpid());
	for (int offset = 0; offset < size;) {
		ssize_t written = write(fd, pid + offset, (size_t)(size - offset));
		if (written < 0 && errno == EINTR)
			continue;
		if (written <= 0) {
			int saved = written < 0 ? errno : EIO;
			close(fd);
			errno = saved;
			return -1;
		}
		offset += (int)written;
	}
	return fd;
}

static int create_socket(void)
{
	struct sockaddr_un addr = { .sun_family = AF_UNIX };
	struct stat before, after;
	strcpy(addr.sun_path, socket_path);
	if (lstat(socket_path, &before) == 0) {
		if (!S_ISSOCK(before.st_mode)) {
			errno = EEXIST;
			return -1;
		}
		int probe = socket(AF_UNIX, SOCK_STREAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0);
		if (probe < 0)
			return -1;
		int result = connect(probe, (struct sockaddr *)&addr, sizeof(addr));
		int saved = errno;
		close(probe);
		if (result == 0 || saved != ECONNREFUSED) {
			errno = EADDRINUSE;
			return -1;
		}
		if (lstat(socket_path, &after) || before.st_dev != after.st_dev || before.st_ino != after.st_ino) {
			errno = EAGAIN;
			return -1;
		}
		if (unlink(socket_path))
			return -1;
	} else if (errno != ENOENT) {
		return -1;
	}
	int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0);
	if (fd < 0)
		return -1;
	mode_t previous = umask(0077);
	int result = bind(fd, (struct sockaddr *)&addr, sizeof(addr));
	int saved = errno;
	umask(previous);
	if (result || listen(fd, 16)) {
		if (!result)
			saved = errno;
		close(fd);
		errno = saved;
		return -1;
	}
	return fd;
}

static void handle_signal(int sig)
{
	(void)sig;
	should_exit = 1;
}

static int set_signal_handlers(void)
{
	struct sigaction action = { .sa_handler = handle_signal };
	sigset_t blocked;
	sigemptyset(&blocked);
	sigaddset(&blocked, SIGINT);
	sigaddset(&blocked, SIGQUIT);
	sigaddset(&blocked, SIGTERM);
	sigemptyset(&action.sa_mask);
	if (sigprocmask(SIG_BLOCK, &blocked, NULL) ||
		sigaction(SIGINT, &action, NULL) ||
		sigaction(SIGQUIT, &action, NULL) ||
		sigaction(SIGTERM, &action, NULL))
		return -1;
	action.sa_handler = SIG_IGN;
	return sigaction(SIGPIPE, &action, NULL);
}

static struct discovery_state discovery;
static struct discovery_registered registered_devices;
static int discovery_dirfd = -1;
#define USB_RETRY_MS 30000
static int64_t usb_retry_at_ms;
/* Restore hold: the app keeps usb-restore.hold in the run directory while it writes a phone. */
#define HOLD_FAULT_LIMIT 64
static int restore_hold, hold_faults;

static int64_t monotonic_ms(void)
{
	struct timespec now;
	if (clock_gettime(CLOCK_MONOTONIC, &now))
		return -1;
	return (int64_t)now.tv_sec * 1000 + now.tv_nsec / 1000000;
}

/* Pin the run directory, validate at the read boundary, never alter permissions. */
static int read_discovery_request(struct discovery_request *request)
{
	struct stat dir, before, after;
	if (discovery_dirfd < 0 || fstat(discovery_dirfd, &dir))
		return -1;
	int fd = openat(discovery_dirfd, "usb-discovery.request",
		O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0)
		return errno == ENOENT ? 0 : -1;
	int result = -1;
	char text[DISCOVERY_REQUEST_LIMIT + 1];
	size_t size = 0;
	if (fstat(fd, &before) || !S_ISREG(before.st_mode) || before.st_nlink != 1 ||
		before.st_uid != dir.st_uid || before.st_size <= 0 || before.st_size > DISCOVERY_REQUEST_LIMIT) {
		errno = EINVAL;
		goto done;
	}
	while (size < sizeof(text)) {
		ssize_t count = read(fd, text + size, sizeof(text) - size);
		if (count < 0 && errno == EINTR)
			continue;
		if (count < 0)
			goto done;
		if (!count)
			break;
		size += (size_t)count;
	}
	if (size > DISCOVERY_REQUEST_LIMIT || fstat(fd, &after) ||
		!S_ISREG(after.st_mode) || after.st_nlink != 1 || after.st_uid != dir.st_uid ||
		after.st_size != before.st_size || size != (size_t)after.st_size ||
		after.st_mtim.tv_sec != before.st_mtim.tv_sec || after.st_mtim.tv_nsec != before.st_mtim.tv_nsec ||
		after.st_ctim.tv_sec != before.st_ctim.tv_sec || after.st_ctim.tv_nsec != before.st_ctim.tv_nsec ||
		discovery_parse(text, size, request)) {
		errno = EINVAL;
		goto done;
	}
	result = 1;
 done:
	{
		int saved = errno;
		close(fd);
		errno = saved;
	}
	return result;
}

static int discovery_start(void)
{
	discovery_dirfd = open(getenv("IOSBK_USBMUXD_RUN_DIR"), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
	if (discovery_dirfd < 0)
		return -1;
	usb_registered_set_dir(discovery_dirfd);
	memset(&registered_devices, 0, sizeof(registered_devices));
	struct discovery_request old;
	int read_result = read_discovery_request(&old);
	discovery_seed(&discovery, read_result == 1 ? &old : NULL);
	if (read_result < 0)
		snprintf(discovery.error, sizeof(discovery.error), "request-invalid-or-unreadable");
	return 0;
}

static void discovery_usb_error(const char *operation, int code)
{
	/* The restore tool cannot reconnect, so a stray fault must not drop its phone; a persistent one still stops USB. */
	if (restore_hold && usb_is_initialized() && hold_faults < HOLD_FAULT_LIMIT) {
		hold_faults++;
		usbmuxd_log(LL_WARNING, "event=usbmuxd.restore_hold_fault operation=%s code=%d count=%d USB keeps running for the restore",
			operation, code, hold_faults);
		usb_clear_error();
		return;
	}
	if (!discovery.error[0])
		snprintf(discovery.error, sizeof(discovery.error), "%s:%d", operation, code);
	discovery.usb_failed = 1;
	usb_retry_at_ms = monotonic_ms() + USB_RETRY_MS;
	usbmuxd_log(LL_ERROR, "USB discovery %s failed (%d); USB stopped, socket stays available; registered devices retry in 30s, unknown devices need a new request",
		operation, code);
	usb_discovery_set(0, 0);
	usb_shutdown(); /* Safe when not initialized; removes retained devices and their connections. */
}

static void discovery_reconcile(int new_token, int64_t now)
{
	struct discovery_registered current;
	/* Missing/invalid lists revoke exemptions, never fall back to pair records. */
	discovery_registered_read(discovery_dirfd, &current);
	int registered_changed = memcmp(&current, &registered_devices, sizeof(current)) != 0;
	if (registered_changed) {
		registered_devices = current;
		discovery.usb_failed = 0;
		/* Do not clear discovery.error: a list update must not reopen a failed unknown window. */
	}
	/* Timed retry serves registered devices only; discovery.error stays, so the failed unknown window stays closed. */
	if (discovery.usb_failed && registered_devices.count && now >= usb_retry_at_ms)
		discovery.usb_failed = 0;
	discovery_expire(&discovery, now);
	usb_discovery_set(discovery_enabled(&discovery), discovery.until_ms);
	/* During a restore hold nothing is initialized, scanned or shut down; release rescans in usb.c. */
	enum discovery_action action = restore_hold ? DISCOVERY_IDLE : discovery_plan(&discovery, new_token || registered_changed,
		usb_is_initialized(), usb_retained_devices(), (int)registered_devices.count);
	int result = 0;
	if (action == DISCOVERY_INIT)
		result = usb_init(); /* Hotplug enumeration plus a scan include phones already plugged in. */
	else if (action == DISCOVERY_SCAN)
		result = usb_discover();
	else if (action == DISCOVERY_SHUTDOWN)
		usb_shutdown();
	if (result < 0)
		discovery_usb_error(action == DISCOVERY_INIT ? "usb-init" : "usb-scan", result);
	/* A synchronous takeover may itself have outlasted a short window. */
	discovery_expire(&discovery, monotonic_ms());
	usb_discovery_set(discovery_enabled(&discovery), discovery.until_ms);
	if (!restore_hold && !discovery_enabled(&discovery) && !registered_devices.count && usb_is_initialized() && !usb_retained_devices())
		usb_shutdown();
}

static void restore_hold_update(void)
{
	struct stat st;
	int hold = discovery_dirfd >= 0 && !fstatat(discovery_dirfd, "usb-restore.hold", &st, AT_SYMLINK_NOFOLLOW) && S_ISREG(st.st_mode);
	if (hold == restore_hold)
		return;
	restore_hold = hold;
	hold_faults = 0;
	usb_hold_set(hold);
	usbmuxd_log(LL_NOTICE, "event=usbmuxd.restore_hold state=%s", hold ? "on" : "off");
}

static void discovery_update(void)
{
	restore_hold_update();
	struct discovery_request request;
	int read_result = read_discovery_request(&request);
	int new_token = 0;
	int64_t now = monotonic_ms();
	time_t unix_now = time(NULL);
	if (now < 0 || unix_now < 0) {
		discovery_close(&discovery);
		snprintf(discovery.error, sizeof(discovery.error), "clock-unavailable");
	} else if (read_result == 1) {
		new_token = discovery_accept(&discovery, &request, (int64_t)unix_now, now);
	} else {
		discovery_close(&discovery);
		if (read_result < 0)
			snprintf(discovery.error, sizeof(discovery.error), "request-invalid-or-unreadable");
	}
	discovery_reconcile(new_token, now);
}

static int write_discovery_status(void)
{
	static unsigned long sequence;
	char text[640], temporary[96];
	struct stat owned = {0}, named;
	if (geteuid() != 0 || discovery_dirfd < 0) {
		errno = EPERM;
		return -1;
	}
	int64_t now = monotonic_ms();
	discovery_expire(&discovery, now);
	usb_discovery_set(discovery_enabled(&discovery), discovery.until_ms);
	int size = snprintf(text, sizeof(text),
		"{\"protocol\":1,\"token\":\"%s\",\"requested\":%s,\"active\":%s,"
		"\"expires_at\":%" PRId64 ",\"retained_devices\":%d,\"updated_at\":%" PRId64 ","
		"\"usb_running\":%s,\"error\":\"%s\"}\n",
		discovery.token, discovery.requested ? "true" : "false",
		discovery_active(&discovery, usb_is_initialized()) ? "true" : "false",
		discovery.expires_at, usb_retained_devices(), (int64_t)time(NULL),
		usb_is_initialized() ? "true" : "false", discovery.error);
	if (size <= 0 || (size_t)size >= sizeof(text)) {
		errno = EOVERFLOW;
		return -1;
	}
	int fd = -1;
	for (int attempt = 0; attempt < 8; attempt++) {
		snprintf(temporary, sizeof(temporary), ".usb-discovery.status.%ld.%lu.tmp", (long)getpid(), ++sequence);
		mode_t previous = umask(0);
		fd = openat(discovery_dirfd, temporary, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK, 0644);
		int saved = errno;
		umask(previous);
		errno = saved;
		if (fd >= 0 || errno != EEXIST)
			break;
	}
	if (fd < 0)
		return -1;
	int result = -1;
	if (fstat(fd, &owned) || !S_ISREG(owned.st_mode) || owned.st_nlink != 1 || owned.st_uid != 0) {
		errno = EINVAL;
		goto done;
	}
	for (int offset = 0; offset < size;) {
		ssize_t count = write(fd, text + offset, (size_t)(size - offset));
		if (count < 0 && errno == EINTR)
			continue;
		if (count <= 0) {
			if (!count) errno = EIO;
			goto done;
		}
		offset += (int)count;
	}
	/* This is an ephemeral heartbeat: check the write/close before atomically publishing. */
	int closed = close(fd);
	fd = -1;
	if (closed || fstatat(discovery_dirfd, temporary, &named, AT_SYMLINK_NOFOLLOW))
		goto done;
	if (named.st_dev != owned.st_dev || named.st_ino != owned.st_ino || named.st_uid != owned.st_uid || named.st_nlink != 1) {
		errno = EINVAL;
		goto done;
	}
	if (renameat(discovery_dirfd, temporary, discovery_dirfd, "usb-discovery.status"))
		goto done;
	result = 0;
 done:
	{
		int saved = errno;
		if (fd >= 0)
			close(fd);
		if (result < 0 && !fstatat(discovery_dirfd, temporary, &named, AT_SYMLINK_NOFOLLOW) &&
			named.st_dev == owned.st_dev && named.st_ino == owned.st_ino)
			unlinkat(discovery_dirfd, temporary, 0); /* Only our temporary file, never request/status. */
		errno = saved;
	}
	return result;
}

static void discovery_publish(void)
{
	static int last_write_error;
	/* A failed write/rename confirms nothing; the previous file (if any) stays untouched. */
	if (write_discovery_status()) {
		int saved = errno;
		if (saved != last_write_error)
			usbmuxd_log(LL_ERROR, "USB discovery status write/rename failed: %s", strerror(saved));
		last_write_error = saved;
		if (!discovery.error[0])
			snprintf(discovery.error, sizeof(discovery.error), "status-write:%d", saved);
		usb_discovery_set(0, 0); /* No new takeover without a publishable acknowledgement. */
		return;
	}
	last_write_error = 0;
}

static int discovery_wait_ms(void)
{
	int64_t now = monotonic_ms();
	if (discovery.requested && now >= 0 && discovery.until_ms - now < 1000)
		return discovery.until_ms > now ? (int)(discovery.until_ms - now) : 0;
	return 1000;
}

static int main_loop(int listenfd)
{
	struct fdlist pollfds;
	sigset_t empty;
	sigemptyset(&empty);
	fdlist_create(&pollfds);
	int result = 0;
	discovery_update();
	discovery_publish();
	while (!should_exit) {
		int timeout = discovery_wait_ms(); /* At most 1s: request, expiry and status stay current. */
		fdlist_reset(&pollfds);
		fdlist_add(&pollfds, FD_LISTEN, listenfd, POLLIN);
		if (usb_is_initialized()) {
			int usb_timeout = usb_get_timeout();
			if (usb_timeout >= 0 && usb_timeout < timeout)
				timeout = usb_timeout;
			usb_get_fds(&pollfds);
			if (usb_get_error()) {
				discovery_usb_error("usb-poll", usb_get_error());
				if (!usb_is_initialized()) {
					fdlist_reset(&pollfds);
					fdlist_add(&pollfds, FD_LISTEN, listenfd, POLLIN);
				}
			}
		}
		int device_timeout = device_get_timeout();
		if (device_timeout >= 0 && device_timeout < timeout)
			timeout = device_timeout;
		client_get_fds(&pollfds);
		struct timespec tspec = { .tv_sec = timeout / 1000, .tv_nsec = (timeout % 1000) * 1000000 };
		int count = ppoll(pollfds.fds, pollfds.count, &tspec, &empty);
		if (count < 0) {
			if (errno == EINTR)
				continue;
			usbmuxd_log(LL_FATAL, "通信事件等待失败: %s", strerror(errno));
			result = -1;
			break;
		}
		/* Re-read before handling hotplug: a close request may have arrived while waiting. */
		discovery_update();
		for (int i = 0; i < pollfds.count; i++) {
			if (!pollfds.fds[i].revents)
				continue;
			if (pollfds.owners[i] == FD_LISTEN && client_accept(listenfd) < 0) {
				result = -1;
				break;
			}
			if (pollfds.owners[i] == FD_CLIENT)
				client_process(pollfds.fds[i].fd, pollfds.fds[i].revents);
		}
		if (result < 0)
			break;
		/* Service USB once even under continuous socket traffic, but USB errors never exit this loop. */
		if (usb_is_initialized()) {
			int processed = usb_process();
			if (processed < 0 || usb_get_error())
				discovery_usb_error("usb-process", processed < 0 ? processed : usb_get_error());
		}
		device_check_timeouts();
		discovery_reconcile(0, monotonic_ms());
		discovery_publish();
	}
	fdlist_free(&pollfds);
	return result;
}

static void usage(void)
{
	puts("用法：usbmuxd [-v] [--help] [--version] [--iosbk-profile] [--iosbk-discovery-profile]");
	puts("始终前台运行，日志写入标准错误；不自动配对、不切换账户。");
	puts("IOSBK_USBMUXD_RUN_DIR：应用通信目录的绝对路径。");
	puts("IOSBK_PAIRING_DIR：应用配对目录的绝对路径。");
	puts("-v, --verbose：增加日志详细程度，可重复使用。");
}

static int parse_opts(int argc, char **argv)
{
	static const struct option options[] = {
		{"help", no_argument, NULL, 'h'},
		{"verbose", no_argument, NULL, 'v'},
		{"version", no_argument, NULL, 'V'},
		{NULL, 0, NULL, 0}
	};
	int option;
	opterr = 0;
	while ((option = getopt_long(argc, argv, "hvV", options, NULL)) != -1) {
		switch (option) {
		case 'h': usage(); return 1;
		case 'V': puts(PACKAGE_STRING); return 1;
		case 'v':
			if (verbose < LL_FLOOD - LL_NOTICE)
				verbose++;
			break;
		default:
			fprintf(stderr, "不支持此参数；服务由应用监管，不向其他进程发送信号。\n");
			return -1;
		}
	}
	return optind == argc ? 0 : -1;
}

int main(int argc, char *argv[])
{
	if (argc == 2 && strcmp(argv[1], "--iosbk-profile") == 0) {
		puts("iosbackup-usbmuxd-private-v1");
		return 0;
	}
	if (argc == 2 && strcmp(argv[1], "--iosbk-discovery-profile") == 0) {
		puts(DISCOVERY_PROFILE);
		return 0;
	}
	int options = parse_opts(argc, argv);
	if (options != 0)
		return options < 0 ? 2 : 0;
	if (init_runtime() || !config_get_config_dir())
		return 2;
	log_level = verbose + LL_NOTICE;
	int unowned = config_adopt_records(NULL);
	if (unowned)
		usbmuxd_log(LL_WARNING, "有配对记录未能交给应用账户（%d），无线连接会认不出对应手机", unowned);
	int lockfd = acquire_runtime_lock();
	if (lockfd < 0) {
		usbmuxd_log(LL_FATAL, "无法取得私有通信锁: %s", strerror(errno));
		return 2;
	}
	/* Snapshot the pre-existing token before serving requests, never replay it on restart. */
	if (discovery_start())
		usbmuxd_log(LL_ERROR, "USB discovery run directory unavailable: %s", strerror(errno));
	int listenfd = create_socket();
	if (listenfd < 0) {
		usbmuxd_log(LL_FATAL, "无法创建私有通信端点: %s", strerror(errno));
		close(lockfd);
		return 2;
	}
	if (set_signal_handlers()) {
		usbmuxd_log(LL_FATAL, "无法设置退出信号: %s", strerror(errno));
		close(listenfd);
		close(lockfd);
		return 2;
	}
	client_init();
	device_init();
	usbmuxd_log(LL_NOTICE, "event=usbmuxd.control_ready 私有通信服务已启动；未知 USB 仅按新请求发现，已登记 USB 允许重连");
	int result = main_loop(listenfd);
	device_kill_connections();
	usb_shutdown();
	discovery_close(&discovery);
	discovery_publish();
	usb_registered_set_dir(-1);
	if (discovery_dirfd >= 0)
		close(discovery_dirfd);
	device_shutdown();
	client_shutdown();
	close(listenfd);
	close(lockfd);
	return result < 0 ? 1 : 0;
}
