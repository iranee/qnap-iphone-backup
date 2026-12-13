// SPDX-License-Identifier: GPL-2.0-or-GPL-3.0
#define main usbmuxd_program_main
#include "main.c"
#undef main
#include <sys/wait.h>

#define CHECK(value) do { if (!(value)) { fprintf(stderr, "失败：%s，行 %d，errno=%d\n", #value, __LINE__, errno); exit(1); } } while (0)

static char fixture[512];
static char run_dir[512];
static char pair_dir[512];

static void path_to(char *out, size_t capacity, const char *parent, const char *name)
{
	int size = snprintf(out, capacity, "%s/%s", parent, name);
	CHECK(size > 0 && (size_t)size < capacity);
}

static void write_marker(const char *path)
{
	int fd = open(path, O_CREAT | O_EXCL | O_WRONLY, 0600);
	CHECK(fd >= 0);
	CHECK(write(fd, "keep", 4) == 4);
	CHECK(close(fd) == 0);
}

static void check_marker(const char *path)
{
	int fd = open(path, O_RDONLY);
	char text[8] = {0};
	CHECK(fd >= 0);
	CHECK(read(fd, text, sizeof(text)) == 4);
	CHECK(memcmp(text, "keep", 4) == 0);
	CHECK(close(fd) == 0);
}

static void test_missing_environment(void)
{
	CHECK(unsetenv("IOSBK_USBMUXD_RUN_DIR") == 0);
	CHECK(init_runtime() < 0);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", run_dir, 1) == 0);
	CHECK(unsetenv("IOSBK_PAIRING_DIR") == 0);
	CHECK(init_runtime() < 0);
	CHECK(config_get_config_dir() == NULL);
}

static void test_relative_paths(void)
{
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", "relative", 1) == 0);
	CHECK(init_runtime() < 0);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", run_dir, 1) == 0);
	CHECK(setenv("IOSBK_PAIRING_DIR", "relative", 1) == 0);
	CHECK(init_runtime() < 0);
	CHECK(config_get_config_dir() == NULL);
}

static void test_missing_directory(void)
{
	char path[512];
	path_to(path, sizeof(path), fixture, "absent");
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", path, 1) == 0);
	CHECK(init_runtime() < 0);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", run_dir, 1) == 0);
	CHECK(setenv("IOSBK_PAIRING_DIR", path, 1) == 0);
	CHECK(init_runtime() < 0);
	CHECK(access(path, F_OK) < 0 && errno == ENOENT);
}

static void test_regular_directory_path(void)
{
	char path[512];
	path_to(path, sizeof(path), fixture, "file");
	write_marker(path);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", path, 1) == 0);
	CHECK(init_runtime() < 0);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", run_dir, 1) == 0);
	CHECK(setenv("IOSBK_PAIRING_DIR", path, 1) == 0);
	CHECK(init_runtime() < 0);
	check_marker(path);
}

static void test_long_path(void)
{
	char name[120];
	memset(name, 'a', sizeof(name) - 1);
	name[sizeof(name) - 1] = 0;
	char path[512];
	path_to(path, sizeof(path), fixture, name);
	CHECK(mkdir(path, 0700) == 0);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", path, 1) == 0);
	CHECK(init_runtime() < 0);
}

static void test_directory_alias(void)
{
	char alias[512];
	path_to(alias, sizeof(alias), fixture, "alias");
	CHECK(symlink(run_dir, alias) == 0);
	CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", alias, 1) == 0);
	CHECK(init_runtime() == 0);
	CHECK(strcmp(config_get_config_dir(), pair_dir) == 0);
}

static void test_directory_modes(void)
{
	struct stat before_run, after_run, before_pair, after_pair;
	CHECK(stat(run_dir, &before_run) == 0 && stat(pair_dir, &before_pair) == 0);
	CHECK(init_runtime() == 0);
	int lock = acquire_runtime_lock();
	CHECK(lock >= 0);
	int sock = create_socket();
	CHECK(sock >= 0);
	CHECK(strcmp(config_get_config_dir(), pair_dir) == 0);
	CHECK(stat(run_dir, &after_run) == 0 && stat(pair_dir, &after_pair) == 0);
	CHECK(before_run.st_mode == after_run.st_mode && before_run.st_uid == after_run.st_uid && before_run.st_gid == after_run.st_gid);
	CHECK(before_pair.st_mode == after_pair.st_mode && before_pair.st_uid == after_pair.st_uid && before_pair.st_gid == after_pair.st_gid);
	CHECK(close(sock) == 0 && close(lock) == 0);
}

static void test_adopt_records(void)
{
	uid_t owner = 1000;
	char own[512], other[512], link_target[512], linked[512], skipped[512];
	path_to(own, sizeof(own), pair_dir, "A-1.plist");
	path_to(other, sizeof(other), pair_dir, "SystemConfiguration.plist");
	path_to(skipped, sizeof(skipped), pair_dir, "note.txt");
	path_to(link_target, sizeof(link_target), fixture, "outside");
	path_to(linked, sizeof(linked), pair_dir, "B-2.plist");
	write_marker(own);
	write_marker(other);
	write_marker(skipped);
	write_marker(link_target);
	CHECK(symlink(link_target, linked) == 0);
	CHECK(init_runtime() == 0);
	struct stat st, dir_before, dir_after;
	if (getuid() != 0) {
		CHECK(config_adopt_records("A-1.plist") == 0);
		CHECK(config_adopt_records(NULL) == 1);
		check_marker(own);
		return;
	}
	CHECK(chown(pair_dir, owner, (gid_t)-1) == 0);
	CHECK(stat(pair_dir, &dir_before) == 0);
	CHECK(config_adopt_records("A-1.plist") == 0);
	CHECK(stat(own, &st) == 0 && st.st_uid == owner && st.st_gid == getgid() && (st.st_mode & 0777) == 0600);
	CHECK(stat(other, &st) == 0 && st.st_uid == 0);
	CHECK(config_adopt_records(NULL) == 1);
	CHECK(stat(other, &st) == 0 && st.st_uid == owner);
	CHECK(stat(skipped, &st) == 0 && st.st_uid == 0);
	CHECK(stat(link_target, &st) == 0 && st.st_uid == 0);
	CHECK(lstat(linked, &st) == 0 && S_ISLNK(st.st_mode));
	CHECK(stat(pair_dir, &dir_after) == 0);
	CHECK(dir_before.st_mode == dir_after.st_mode && dir_before.st_uid == dir_after.st_uid && dir_before.st_gid == dir_after.st_gid);
	check_marker(own);
	check_marker(link_target);
	CHECK(config_adopt_records("missing.plist") == 1);
}

static void test_lock_lifetime(void)
{
	CHECK(init_runtime() == 0);
	int fd = acquire_runtime_lock();
	CHECK(fd >= 0);
	CHECK(fcntl(fd, F_GETFD) & FD_CLOEXEC);
	struct stat before, after;
	CHECK(fstat(fd, &before) == 0);
	char original[32], later[32];
	ssize_t size = pread(fd, original, sizeof(original), 0);
	CHECK(size > 0);
	for (int i = 0; i < 8; i++) {
		pid_t child = fork();
		CHECK(child >= 0);
		if (!child) {
			close(fd);
			int other = acquire_runtime_lock();
			_exit(other < 0 && (errno == EACCES || errno == EAGAIN) ? 0 : 1);
		}
		int status;
		CHECK(waitpid(child, &status, 0) == child);
		CHECK(WIFEXITED(status) && WEXITSTATUS(status) == 0);
	}
	CHECK(pread(fd, later, sizeof(later), 0) == size && memcmp(original, later, (size_t)size) == 0);
	CHECK(close(fd) == 0);
	fd = acquire_runtime_lock();
	CHECK(fd >= 0 && fstat(fd, &after) == 0);
	CHECK(before.st_dev == after.st_dev && before.st_ino == after.st_ino);
	CHECK(close(fd) == 0);
}

static void test_lock_symlink(void)
{
	CHECK(init_runtime() == 0);
	char marker[512];
	path_to(marker, sizeof(marker), fixture, "marker");
	write_marker(marker);
	CHECK(symlink(marker, lockfile) == 0);
	CHECK(acquire_runtime_lock() < 0);
	struct stat st;
	CHECK(lstat(lockfile, &st) == 0 && S_ISLNK(st.st_mode));
	check_marker(marker);
}

static void test_lock_hardlink(void)
{
	CHECK(init_runtime() == 0);
	char marker[512];
	path_to(marker, sizeof(marker), fixture, "marker");
	write_marker(marker);
	CHECK(link(marker, lockfile) == 0);
	CHECK(acquire_runtime_lock() < 0);
	check_marker(marker);
	check_marker(lockfile);
}

static void test_lock_fifo(void)
{
	CHECK(init_runtime() == 0);
	CHECK(mkfifo(lockfile, 0600) == 0);
	CHECK(acquire_runtime_lock() < 0);
	struct stat st;
	CHECK(lstat(lockfile, &st) == 0 && S_ISFIFO(st.st_mode));
}

static void test_live_socket(void)
{
	CHECK(init_runtime() == 0);
	mode_t previous = umask(0022);
	int fd = create_socket();
	CHECK(fd >= 0);
	CHECK(umask(previous) == 0022);
	CHECK(fcntl(fd, F_GETFL) & O_NONBLOCK);
	CHECK(fcntl(fd, F_GETFD) & FD_CLOEXEC);
	struct stat before, after;
	CHECK(lstat(socket_path, &before) == 0);
	CHECK((before.st_mode & 0777) == 0700);
	CHECK(create_socket() < 0 && errno == EADDRINUSE);
	CHECK(lstat(socket_path, &after) == 0);
	CHECK(before.st_ino == after.st_ino && before.st_dev == after.st_dev);
	CHECK(close(fd) == 0);
}

static void test_stale_socket(void)
{
	CHECK(init_runtime() == 0);
	int fd = create_socket();
	CHECK(fd >= 0 && close(fd) == 0);
	fd = create_socket();
	CHECK(fd >= 0);
	struct sockaddr_un address = { .sun_family = AF_UNIX };
	strcpy(address.sun_path, socket_path);
	int client = socket(AF_UNIX, SOCK_STREAM, 0);
	CHECK(client >= 0);
	CHECK(connect(client, (struct sockaddr *)&address, sizeof(address)) == 0);
	CHECK(close(client) == 0 && close(fd) == 0);
}

static void test_socket_file(void)
{
	CHECK(init_runtime() == 0);
	write_marker(socket_path);
	CHECK(create_socket() < 0 && errno == EEXIST);
	check_marker(socket_path);
}

static void test_socket_symlink(void)
{
	CHECK(init_runtime() == 0);
	char marker[512];
	path_to(marker, sizeof(marker), fixture, "marker");
	write_marker(marker);
	CHECK(symlink(marker, socket_path) == 0);
	CHECK(create_socket() < 0 && errno == EEXIST);
	struct stat st;
	CHECK(lstat(socket_path, &st) == 0 && S_ISLNK(st.st_mode));
	check_marker(marker);
}

static void test_socket_directory(void)
{
	CHECK(init_runtime() == 0);
	CHECK(mkdir(socket_path, 0700) == 0);
	CHECK(create_socket() < 0 && errno == EEXIST);
	struct stat st;
	CHECK(lstat(socket_path, &st) == 0 && S_ISDIR(st.st_mode));
}

static void test_options(void)
{
	char *allowed[] = {"usbmuxd", "-vvvvvvvvvvvvvv", NULL};
	optind = 0;
	CHECK(parse_opts(2, allowed) == 0 && verbose == LL_FLOOD - LL_NOTICE);
	const char *rejected[] = {"-U", "-x", "-X", "-z", "-l", "--udev", "--systemd", "unexpected"};
	for (size_t i = 0; i < sizeof(rejected) / sizeof(rejected[0]); i++) {
		char *args[] = {"usbmuxd", (char *)rejected[i], NULL};
		optind = 0;
		CHECK(parse_opts(2, args) < 0);
	}
	CHECK(no_preflight == 1);
}

extern int usb_test_init_calls, usb_test_shutdown_calls, usb_test_scan_calls;
extern int usb_test_init_error, usb_test_process_error, usb_test_scan_error;
void usb_test_reset(void);
void usb_test_devices(int count);
int usb_test_new_device_allowed(const char *serial);
int usb_test_window_enabled(void);

static const char token_a[] = "0123456789abcdef0123456789abcdef";
static const char token_b[] = "fedcba9876543210fedcba9876543210";

static struct discovery_request parsed_request(int64_t deadline, const char *token)
{
	char text[80];
	struct discovery_request request;
	int size = snprintf(text, sizeof(text), "%" PRId64 "\n%s\n", deadline, token);
	CHECK(size > 0 && discovery_parse(text, (size_t)size, &request) == 0);
	return request;
}

static void test_discovery_parser(void)
{
	struct discovery_request request = parsed_request(0, token_a);
	CHECK(request.deadline == 0 && !strcmp(request.token, token_a));
	request = parsed_request(INT64_MAX, token_b);
	CHECK(request.deadline == INT64_MAX);
	const char *invalid[] = {
		"", "0\n", "-1\n0123456789abcdef0123456789abcdef\n",
		"+1\n0123456789abcdef0123456789abcdef\n",
		"18446744073709551616\n0123456789abcdef0123456789abcdef\n",
		"1\n0123456789abcdef0123456789abcdeg\n",
		"1\n0123456789abcdef0123456789abcdef", "1\r\n0123456789abcdef0123456789abcdef\n",
		"1\n0123456789abcdef0123456789abcdef\nextra",
		"1\n0123456789abcdef0123456789abcde\n"
	};
	for (size_t i = 0; i < sizeof(invalid) / sizeof(invalid[0]); i++)
		CHECK(discovery_parse(invalid[i], strlen(invalid[i]), &request) < 0);
	char large[65];
	memset(large, '0', sizeof(large));
	CHECK(discovery_parse(large, sizeof(large), &request) < 0);
	char embedded[] = "1\n0123456789abcdef0123456789abcdef\n";
	embedded[5] = 0;
	CHECK(discovery_parse(embedded, sizeof(embedded) - 1, &request) < 0);
}

static void test_discovery_window(void)
{
	struct discovery_state state;
	discovery_seed(&state, NULL);
	struct discovery_request request = parsed_request(INT64_MAX, token_a);
	CHECK(discovery_accept(&state, &request, 1000, 50000));
	CHECK(state.requested && state.expires_at == 1600 && state.until_ms == 650000);
	request.deadline = 1000000;
	CHECK(!discovery_accept(&state, &request, 1100, 60000));
	CHECK(state.until_ms == 650000 && state.expires_at == 1600);
	discovery_expire(&state, 649999);
	CHECK(state.requested);
	discovery_expire(&state, 650000);
	CHECK(!state.requested && !state.expires_at && !state.until_ms);
	CHECK(!discovery_accept(&state, &request, 1200, 660000) && !state.requested);
	request = parsed_request(1202, token_b);
	CHECK(discovery_accept(&state, &request, 1200, 660000));
	CHECK(state.until_ms == 662000);
	discovery_expire(&state, 662000);
	CHECK(!state.requested);
	request = parsed_request(1199, token_a);
	CHECK(discovery_accept(&state, &request, 1200, 662001) && !state.requested);
}

static void test_discovery_old_token(void)
{
	struct discovery_state state;
	struct discovery_request old = parsed_request(5000, token_a);
	discovery_seed(&state, &old);
	CHECK(!discovery_accept(&state, &old, 1000, 100) && !state.requested);
	old.deadline = 6000;
	CHECK(!discovery_accept(&state, &old, 1001, 1100) && !state.requested);
	struct discovery_request fresh = parsed_request(1200, token_b);
	CHECK(discovery_accept(&state, &fresh, 1001, 1100) && state.requested);
	discovery_seed(&state, &fresh);
	CHECK(!discovery_accept(&state, &fresh, 1002, 2100) && !state.requested);
}

static void test_discovery_lifecycle(void)
{
	usb_test_reset();
	discovery_seed(&discovery, NULL);
	int64_t now = monotonic_ms();
	CHECK(now > 0);
	discovery_reconcile(0, now);
	CHECK(!usb_is_initialized() && usb_test_init_calls == 0);
	struct fdlist fds;
	fdlist_create(&fds);
	usb_get_fds(&fds);
	CHECK(fds.count == 0 && usb_get_timeout() == 1000 && usb_process() == 0 && usb_process_timeout(0) == 0);
	fdlist_free(&fds);
	usb_shutdown();
	struct discovery_request request = parsed_request((int64_t)time(NULL) + 500, token_a);
	CHECK(discovery_accept(&discovery, &request, (int64_t)time(NULL), now));
	discovery_reconcile(1, now);
	CHECK(usb_is_initialized() && usb_test_init_calls == 1 && usb_test_scan_calls == 1);
	CHECK(discovery_active(&discovery, usb_is_initialized()));
	usb_test_devices(2); /* Includes pending/claimed interfaces, not just published mux devices. */
	request = parsed_request(0, token_b);
	CHECK(discovery_accept(&discovery, &request, (int64_t)time(NULL), now));
	discovery_reconcile(1, now);
	CHECK(usb_is_initialized() && usb_retained_devices() == 2 && !discovery_active(&discovery, 1));
	CHECK(usb_test_shutdown_calls == 0 && usb_test_scan_calls == 1);
	usb_test_devices(0); /* Fake unplug/cleanup, no physical USB. */
	discovery_reconcile(0, now);
	CHECK(!usb_is_initialized() && usb_test_shutdown_calls == 1);
	request = parsed_request((int64_t)time(NULL) + 100, token_a);
	CHECK(discovery_accept(&discovery, &request, (int64_t)time(NULL), now));
	discovery_reconcile(1, now);
	CHECK(usb_is_initialized() && usb_test_init_calls == 2 && usb_test_scan_calls == 2);
	request = parsed_request((int64_t)time(NULL) + 50, token_b);
	CHECK(discovery_accept(&discovery, &request, (int64_t)time(NULL), now));
	discovery_reconcile(1, now);
	CHECK(usb_test_init_calls == 2 && usb_test_scan_calls == 3); /* Reopen scans the existing context. */
	discovery_reconcile(0, discovery.until_ms);
	CHECK(!discovery.requested && !usb_is_initialized() && usb_test_shutdown_calls == 2);
}

static void test_discovery_errors(void)
{
	usb_test_reset();
	discovery_seed(&discovery, NULL);
	int64_t now = monotonic_ms(), wall = time(NULL);
	struct discovery_request request = parsed_request(wall + 100, token_a);
	CHECK(discovery_accept(&discovery, &request, wall, now));
	usb_test_init_error = -77;
	discovery_reconcile(1, now);
	CHECK(discovery.requested && !usb_is_initialized() && !discovery_active(&discovery, 1));
	CHECK(discovery.error[0] && usb_test_init_calls == 1);
	for (int i = 0; i < 20; i++) discovery_reconcile(0, now);
	CHECK(usb_test_init_calls == 1); /* No busy retry for the same token. */
	usb_test_init_error = 0;
	request = parsed_request(wall + 100, token_b);
	CHECK(discovery_accept(&discovery, &request, wall, now));
	discovery_reconcile(1, now);
	CHECK(usb_is_initialized() && discovery_active(&discovery, 1));
	usb_test_process_error = -78;
	CHECK(usb_process() == -78);
	discovery_usb_error("usb-process", -78);
	CHECK(!usb_is_initialized() && !discovery_active(&discovery, 1));
	request = parsed_request(wall + 100, token_a);
	CHECK(discovery_accept(&discovery, &request, wall, now));
	usb_test_process_error = 0;
	usb_test_scan_error = -79;
	discovery_reconcile(1, now);
	CHECK(!usb_is_initialized() && discovery.error[0] && !discovery_active(&discovery, 1));
}

static void discovery_fixture(void)
{
	CHECK(init_runtime() == 0);
	CHECK(discovery_start() == 0);
	usb_test_reset();
}

static void replace_request(const char *data, size_t size)
{
	char path[512];
	path_to(path, sizeof(path), run_dir, "usb-discovery.request");
	int fd = open(path, O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW | O_NONBLOCK, 0600);
	CHECK(fd >= 0 && write(fd, data, size) == (ssize_t)size && close(fd) == 0);
}

static void test_discovery_request_file(void)
{
	CHECK(init_runtime() == 0);
	char text[80];
	int size = snprintf(text, sizeof(text), "%ld\n%s\n", (long)time(NULL) + 300, token_a);
	replace_request(text, (size_t)size);
	CHECK(discovery_start() == 0);
	usb_test_reset();
	discovery_update();
	CHECK(!discovery.requested && !usb_test_init_calls && !strcmp(discovery.token, token_a));
	size = snprintf(text, sizeof(text), "%ld\n%s\n", (long)time(NULL) + 300, token_b);
	replace_request(text, (size_t)size);
	discovery_update();
	CHECK(discovery.requested && usb_is_initialized() && usb_test_init_calls == 1);
	replace_request("broken", 6);
	discovery_update();
	CHECK(!discovery.requested && !usb_is_initialized() && discovery.error[0]);
	/* Restoring the last token does not restart USB after invalid input. */
	replace_request(text, (size_t)size);
	discovery_update();
	CHECK(!discovery.requested && usb_test_init_calls == 1);
}

static void test_discovery_link_files(void)
{
	discovery_fixture();
	char path[512], outside[512];
	path_to(path, sizeof(path), run_dir, "usb-discovery.request");
	path_to(outside, sizeof(outside), fixture, "outside-request");
	write_marker(outside);
	CHECK(symlink(outside, path) == 0);
	struct discovery_request request;
	CHECK(read_discovery_request(&request) < 0);
	check_marker(outside);
	CHECK(unlink(path) == 0); /* Fixture only; daemon never unlinks a request. */
	CHECK(link(outside, path) == 0);
	CHECK(read_discovery_request(&request) < 0);
	check_marker(outside);
}

static void test_discovery_special_files(void)
{
	discovery_fixture();
	char path[512];
	path_to(path, sizeof(path), run_dir, "usb-discovery.request");
	CHECK(mkfifo(path, 0600) == 0);
	struct discovery_request request;
	CHECK(read_discovery_request(&request) < 0);
	CHECK(unlink(path) == 0);
	CHECK(mkdir(path, 0700) == 0);
	CHECK(read_discovery_request(&request) < 0);
}

static void test_discovery_file_bounds(void)
{
	discovery_fixture();
	struct discovery_request request;
	CHECK(read_discovery_request(&request) == 0);
	char large[DISCOVERY_REQUEST_LIMIT + 1];
	memset(large, '0', sizeof(large));
	replace_request(large, sizeof(large));
	CHECK(read_discovery_request(&request) < 0);
	replace_request("", 0);
	CHECK(read_discovery_request(&request) < 0);
	replace_request("1\n0123456789abcdef0123456789abcdef\n", 35);
	CHECK(read_discovery_request(&request) == 1);
	/* The accepted file and pinned run directory share the fixture owner's uid. */
	struct stat st;
	CHECK(fstat(discovery_dirfd, &st) == 0 && st.st_uid == getuid());
}

static void test_discovery_status_file(void)
{
	discovery_fixture();
	char status[512], outside[512];
	path_to(status, sizeof(status), run_dir, "usb-discovery.status");
	path_to(outside, sizeof(outside), fixture, "status-marker");
	write_marker(outside);
	CHECK(symlink(outside, status) == 0);
	if (geteuid() != 0) {
		CHECK(write_discovery_status() < 0 && errno == EPERM);
		check_marker(outside);
		return;
	}
	CHECK(write_discovery_status() == 0);
	check_marker(outside);
	struct stat st;
	CHECK(lstat(status, &st) == 0 && S_ISREG(st.st_mode) && st.st_uid == 0 && st.st_nlink == 1);
	int fd = open(status, O_RDONLY | O_NOFOLLOW);
	char text[640] = {0};
	CHECK(fd >= 0 && read(fd, text, sizeof(text) - 1) > 0 && close(fd) == 0);
	CHECK(strstr(text, "\"protocol\":1") && strstr(text, "\"active\":false") && strstr(text, "\"usb_running\":false"));
	CHECK(unlink(status) == 0 && mkdir(status, 0700) == 0);
	CHECK(write_discovery_status() < 0); /* Failed rename leaves the existing directory intact. */
	CHECK(lstat(status, &st) == 0 && S_ISDIR(st.st_mode));
	int64_t now = monotonic_ms(), wall = time(NULL);
	struct discovery_request request = parsed_request(wall + 100, token_a);
	CHECK(discovery_accept(&discovery, &request, wall, now));
	discovery_reconcile(1, now);
	usb_test_devices(2);
	discovery_publish();
	CHECK(!discovery_active(&discovery, 1) && !strncmp(discovery.error, "status-write:", 13));
	discovery_reconcile(0, now);
	CHECK(usb_is_initialized() && usb_retained_devices() == 2); /* Keep servicing existing devices. */
	CHECK(rmdir(status) == 0);
	discovery_publish();
	CHECK(!discovery_active(&discovery, 1)); /* A successful heartbeat does not clear the failed token. */
	request = parsed_request(wall + 100, token_b);
	CHECK(discovery_accept(&discovery, &request, wall, now));
	discovery_reconcile(1, now);
	discovery_publish();
	CHECK(discovery_active(&discovery, 1) && !discovery.error[0]);
}

static const char registered_serial24[] = "00008110000123456789ABCD";
static const char registered_udid25[] = "00008110-000123456789ABCD";
static const char registered_udid40[] = "0123456789abcdef0123456789abcdef01234567";

static void replace_registered(const char *data, size_t size)
{
	char path[512], temporary[512];
	path_to(path, sizeof(path), run_dir, DISCOVERY_REGISTERED_FILE);
	path_to(temporary, sizeof(temporary), run_dir, ".registered-test.tmp");
	int fd = open(temporary, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0644);
	CHECK(fd >= 0);
	for (size_t offset = 0; offset < size;) {
		ssize_t count = write(fd, data + offset, size - offset);
		if (count < 0 && errno == EINTR)
			continue;
		CHECK(count > 0);
		offset += (size_t)count;
	}
	CHECK(close(fd) == 0 && rename(temporary, path) == 0);
}

static void register_one(const char *id)
{
	char text[DISCOVERY_ID_LIMIT + 2];
	int size = snprintf(text, sizeof(text), "%s\n", id);
	CHECK(size > 0 && (size_t)size < sizeof(text));
	replace_registered(text, (size_t)size);
}

static void test_registered_parser(void)
{
	struct discovery_registered registered, equivalent;
	char normalized[DISCOVERY_ID_LIMIT + 1];
	CHECK(strlen(registered_serial24) == 24 && strlen(registered_udid25) == 25 && strlen(registered_udid40) == 40);
	CHECK(discovery_normalize_serial(registered_serial24, 24, normalized) == 0 && !strcmp(normalized, registered_udid25));
	CHECK(discovery_normalize_serial(registered_udid25, 25, normalized) == 0 && !strcmp(normalized, registered_udid25));
	CHECK(discovery_normalize_serial(registered_udid40, 40, normalized) == 0 && !strcmp(normalized, registered_udid40));
	char text[256];
	int size = snprintf(text, sizeof(text), "%s\n%s\n%s\n", registered_udid40, registered_serial24, registered_udid25);
	CHECK(discovery_registered_parse(text, (size_t)size, &registered) == 0 && registered.count == 2);
	CHECK(discovery_device_allowed(0, &registered, registered_serial24, 24));
	CHECK(discovery_device_allowed(0, &registered, registered_udid25, 25));
	CHECK(discovery_device_allowed(0, &registered, registered_udid40, 40));
	CHECK(!discovery_device_allowed(0, &registered, "unknown", 7));
	CHECK(!discovery_device_allowed(0, &registered, NULL, 0)); /* No readable sysfs identity. */
	CHECK(discovery_device_allowed(1, &registered, NULL, 0)); /* Explicit window retains the old path. */
	size = snprintf(text, sizeof(text), "%s\n%s\n", registered_udid25, registered_udid40);
	CHECK(discovery_registered_parse(text, (size_t)size, &equivalent) == 0);
	CHECK(!memcmp(&registered, &equivalent, sizeof(registered)));
	CHECK(discovery_registered_parse("", 0, &registered) == 0 && registered.count == 0);
	CHECK(!discovery_device_allowed(0, &registered, registered_udid25, 25)); /* Removed cannot reconnect. */
	const char *invalid[] = {"\n", "abc", "abc\r\n", "a b\n", "a/b\n", "a_b\n", "good\n\n", "good\n\x80\n"};
	for (size_t i = 0; i < sizeof(invalid) / sizeof(invalid[0]); i++) {
		registered = equivalent;
		CHECK(discovery_registered_parse(invalid[i], strlen(invalid[i]), &registered) < 0 && registered.count == 0);
	}
	char embedded[] = "good\nbad\0id\n";
	CHECK(discovery_registered_parse(embedded, sizeof(embedded) - 1, &registered) < 0 && registered.count == 0);
	CHECK(discovery_normalize_serial("", 0, normalized) < 0 && !normalized[0]);
	CHECK(discovery_normalize_serial("a/b", 3, normalized) < 0 && !normalized[0]);
}

static void test_registered_bounds(void)
{
	struct discovery_registered registered;
	char text[DISCOVERY_REGISTERED_LIMIT + 1];
	for (size_t i = 0; i < DISCOVERY_REGISTERED_MAX; i++) {
		char *line = text + i * (DISCOVERY_ID_LIMIT + 1);
		CHECK(snprintf(line, DISCOVERY_ID_LIMIT + 1, "%03zu", i) == 3);
		memset(line + 3, 'a', DISCOVERY_ID_LIMIT - 3);
		line[DISCOVERY_ID_LIMIT] = '\n';
	}
	CHECK(discovery_registered_parse(text, DISCOVERY_REGISTERED_LIMIT, &registered) == 0);
	CHECK(registered.count == DISCOVERY_REGISTERED_MAX);
	CHECK(discovery_device_allowed(0, &registered, text, DISCOVERY_ID_LIMIT));
	text[DISCOVERY_REGISTERED_LIMIT] = '\n';
	CHECK(discovery_registered_parse(text, sizeof(text), &registered) < 0 && registered.count == 0);
	memset(text, 'a', DISCOVERY_ID_LIMIT + 1);
	text[DISCOVERY_ID_LIMIT + 1] = '\n';
	CHECK(discovery_registered_parse(text, DISCOVERY_ID_LIMIT + 2, &registered) < 0 && !registered.count);
	for (int i = 0; i <= DISCOVERY_REGISTERED_MAX; i++) {
		text[2 * i] = 'a';
		text[2 * i + 1] = '\n';
	}
	CHECK(discovery_registered_parse(text, 2 * (DISCOVERY_REGISTERED_MAX + 1), &registered) < 0);
	CHECK(discovery_registered_parse("A\n-\n9\n", 6, &registered) == 0 && registered.count == 3);
}

static void test_registered_files(void)
{
	discovery_fixture();
	struct discovery_registered registered;
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 0 && !registered.count);
	CHECK(discovery_registered_read(-1, &registered) < 0 && !registered.count);
	replace_registered("", 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 1 && !registered.count);
	register_one(registered_udid25);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 1 && registered.count == 1);
	char path[512];
	path_to(path, sizeof(path), run_dir, DISCOVERY_REGISTERED_FILE);
	struct stat before, after;
	CHECK(stat(path, &before) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 1);
	CHECK(stat(path, &after) == 0 && before.st_mode == after.st_mode && before.st_uid == after.st_uid && before.st_gid == after.st_gid);
	replace_registered("good\nbad/entry\n", 15);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) < 0 && !registered.count);
	char large[DISCOVERY_REGISTERED_LIMIT + 1];
	memset(large, 'a', sizeof(large));
	replace_registered(large, sizeof(large));
	CHECK(discovery_registered_read(discovery_dirfd, &registered) < 0 && !registered.count);
	register_one(registered_udid40);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 1 && registered.count == 1);
	CHECK(unlink(path) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 0 && !registered.count);
}

static void test_registered_link_and_special_files(void)
{
	discovery_fixture();
	char path[512], outside[512];
	path_to(path, sizeof(path), run_dir, DISCOVERY_REGISTERED_FILE);
	path_to(outside, sizeof(outside), fixture, "outside-registered");
	register_one(registered_udid25);
	CHECK(rename(path, outside) == 0);
	struct stat before, after;
	CHECK(stat(outside, &before) == 0);
	struct discovery_registered registered;
	CHECK(symlink(outside, path) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) < 0 && !registered.count);
	CHECK(unlink(path) == 0 && link(outside, path) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) < 0 && !registered.count);
	CHECK(unlink(path) == 0 && stat(outside, &after) == 0);
	CHECK(before.st_size == after.st_size && before.st_mode == after.st_mode && before.st_uid == after.st_uid);
	CHECK(rename(outside, path) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) == 1 && registered.count == 1);
	CHECK(unlink(path) == 0 && mkfifo(path, 0600) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) < 0 && !registered.count);
	CHECK(unlink(path) == 0 && mkdir(path, 0700) == 0);
	CHECK(discovery_registered_read(discovery_dirfd, &registered) < 0 && !registered.count);
}

static void test_registered_lifecycle(void)
{
	discovery_fixture();
	char pair_record[512];
	path_to(pair_record, sizeof(pair_record), pair_dir, "00008110-000123456789ABCD.plist");
	write_marker(pair_record);
	discovery_update();
	CHECK(!usb_is_initialized() && !usb_test_init_calls); /* Pair-record presence is not registration. */
	register_one(registered_udid25);
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 1 && usb_test_scan_calls == 1);
	CHECK(!discovery.requested && !discovery_active(&discovery, 1) && !usb_test_window_enabled());
	CHECK(usb_retained_devices() == 0); /* A list never synthesizes a device or pairing success. */
	CHECK(usb_test_new_device_allowed(registered_serial24));
	CHECK(!usb_test_new_device_allowed("unknown") && !usb_test_new_device_allowed(NULL));
	for (int i = 0; i < 20; i++) discovery_update();
	CHECK(usb_test_init_calls == 1 && usb_test_scan_calls == 1);
	usb_test_devices(1);
	usb_test_devices(0); /* Fake unplug: registration keeps the context ready for replug. */
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 1 && usb_test_new_device_allowed(registered_udid25));
	usb_test_devices(1);
	replace_registered("", 0);
	CHECK(!usb_test_new_device_allowed(registered_serial24)); /* Fresh gate, before main's next tick. */
	discovery_update();
	CHECK(usb_is_initialized() && usb_retained_devices() == 1 && !usb_test_window_enabled());
	usb_test_devices(0);
	discovery_update();
	CHECK(!usb_is_initialized() && usb_test_shutdown_calls == 1);
	register_one(registered_udid25);
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 2 && !discovery_active(&discovery, 1));
	replace_registered("broken", 6);
	CHECK(!usb_test_new_device_allowed(registered_udid25));
	discovery_update();
	CHECK(!usb_is_initialized() && usb_test_shutdown_calls == 2);
	check_marker(pair_record);
}

static void test_registered_startup(void)
{
	register_one(registered_udid40);
	char text[80];
	int size = snprintf(text, sizeof(text), "%ld\n%s\n", (long)time(NULL) + 300, token_a);
	replace_request(text, (size_t)size);
	discovery_fixture();
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 1 && usb_retained_devices() == 0);
	CHECK(!discovery.requested && !discovery_active(&discovery, 1) && !usb_test_window_enabled());
	CHECK(usb_test_new_device_allowed(registered_udid40) && !usb_test_new_device_allowed("unknown"));
	/* A valid explicit window still admits an unidentified device; closing does not turn it into registration. */
	size = snprintf(text, sizeof(text), "%ld\n%s\n", (long)time(NULL) + 300, token_b);
	replace_request(text, (size_t)size);
	discovery_update();
	CHECK(discovery_active(&discovery, 1) && usb_test_new_device_allowed(NULL));
	size = snprintf(text, sizeof(text), "0\n%s\n", token_a);
	replace_request(text, (size_t)size);
	discovery_update();
	CHECK(!discovery_active(&discovery, 1) && !usb_test_new_device_allowed(NULL));
	CHECK(usb_is_initialized() && usb_test_new_device_allowed(registered_udid40));
}

static void test_registered_errors(void)
{
	discovery_fixture();
	register_one(registered_udid25);
	usb_test_init_error = -81;
	discovery_update();
	CHECK(!usb_is_initialized() && discovery.usb_failed && usb_test_init_calls == 1);
	for (int i = 0; i < 20; i++) discovery_update();
	CHECK(usb_test_init_calls == 1 && !discovery_active(&discovery, 1));
	register_one(registered_serial24); /* Same canonical identity cannot cause busy retries. */
	discovery_update();
	CHECK(usb_test_init_calls == 1);
	usb_retry_at_ms = monotonic_ms(); /* Due: exactly one retry; it fails and waits for the next slot. */
	discovery_update();
	CHECK(!usb_is_initialized() && discovery.usb_failed && usb_test_init_calls == 2);
	for (int i = 0; i < 20; i++) discovery_update();
	CHECK(usb_test_init_calls == 2);
	usb_test_init_error = 0;
	char text[256];
	int size = snprintf(text, sizeof(text), "%s\n%s\n", registered_udid25, registered_udid40);
	replace_registered(text, (size_t)size);
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 3 && !discovery.usb_failed);
	CHECK(!discovery_active(&discovery, 1) && !usb_test_window_enabled() && discovery.error[0]);
	usb_test_process_error = -82;
	CHECK(usb_process() == -82);
	discovery_usb_error("usb-process", -82);
	usb_test_process_error = 0;
	for (int i = 0; i < 20; i++) discovery_update();
	CHECK(!usb_is_initialized() && usb_test_init_calls == 3);
	size = snprintf(text, sizeof(text), "%s\n%s\n%s\n", registered_udid40, registered_serial24, registered_udid25);
	replace_registered(text, (size_t)size);
	discovery_update();
	CHECK(usb_test_init_calls == 3); /* Reordering/duplicates do not defeat the fault latch. */
	size = snprintf(text, sizeof(text), "0\n%s\n", token_b);
	replace_request(text, (size_t)size);
	usb_test_scan_error = -83;
	discovery_update();
	CHECK(!usb_is_initialized() && discovery.usb_failed && usb_test_init_calls == 4);
	for (int i = 0; i < 20; i++) discovery_update();
	CHECK(usb_test_init_calls == 4 && !discovery_active(&discovery, 1));
	usb_test_scan_error = 0;
	register_one(registered_udid40);
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 5 && !discovery_active(&discovery, 1));
	usb_test_process_error = -84;
	CHECK(usb_process() == -84);
	discovery_usb_error("usb-process", -84);
	usb_test_process_error = 0;
	CHECK(!usb_is_initialized());
	usb_retry_at_ms = monotonic_ms(); /* Due: registered devices come back without a list change or new token. */
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 6 && !discovery.usb_failed);
	/* The failed unknown window is not reopened by the timed retry. */
	CHECK(!discovery_active(&discovery, 1) && !usb_test_window_enabled() && discovery.error[0]);
}

static void test_restore_hold(void)
{
	char hold[512], other[512], text[256];
	discovery_fixture();
	path_to(hold, sizeof(hold), run_dir, "usb-restore.hold");
	path_to(other, sizeof(other), run_dir, "hold-target");
	register_one(registered_udid25);
	discovery_update();
	CHECK(usb_is_initialized() && usb_test_init_calls == 1 && usb_test_new_device_allowed(registered_udid25));
	usb_test_devices(1); /* Stands for the phone being restored. */

	/* Only a regular file is the marker. */
	write_marker(other);
	CHECK(symlink(other, hold) == 0);
	discovery_update();
	CHECK(!restore_hold && unlink(hold) == 0);
	CHECK(mkdir(hold, 0755) == 0);
	discovery_update();
	CHECK(!restore_hold && rmdir(hold) == 0);

	write_marker(hold);
	discovery_update();
	CHECK(restore_hold && usb_retained_devices() == 1 && !usb_test_new_device_allowed(registered_udid25));
	/* Neither a list change nor an open window scans or admits anything. */
	int scans = usb_test_scan_calls;
	int size = snprintf(text, sizeof(text), "%s\n%s\n", registered_udid25, registered_udid40);
	replace_registered(text, (size_t)size);
	discovery_update();
	size = snprintf(text, sizeof(text), "%ld\n%s\n", (long)time(NULL) + 300, token_a);
	replace_request(text, (size_t)size);
	discovery_update();
	CHECK(usb_test_scan_calls == scans && usb_test_init_calls == 1);
	CHECK(!usb_test_new_device_allowed(registered_udid40) && !usb_test_new_device_allowed(NULL));
	/* A stray fault is logged and cleared; the retained connection stays. */
	for (int i = 0; i < 3; i++) {
		usb_test_process_error = -85;
		CHECK(usb_process() == -85);
		discovery_usb_error("usb-process", -85);
		usb_test_process_error = 0;
		CHECK(usb_is_initialized() && !usb_get_error() && !discovery.usb_failed && usb_retained_devices() == 1);
	}
	CHECK(hold_faults == 3 && usb_test_shutdown_calls == 0 && !discovery.error[0]);

	CHECK(unlink(hold) == 0);
	discovery_update();
	CHECK(!restore_hold && !hold_faults && usb_is_initialized() && usb_test_shutdown_calls == 0);
	CHECK(usb_test_new_device_allowed(registered_udid40) && usb_test_new_device_allowed(NULL));

	/* A persistent fault still stops USB, and nothing is reinitialized until the hold ends. */
	write_marker(hold);
	discovery_update();
	CHECK(restore_hold);
	for (int i = 0; i <= HOLD_FAULT_LIMIT; i++) {
		usb_test_process_error = -86;
		CHECK(usb_process() == -86);
		discovery_usb_error("usb-process", -86);
		usb_test_process_error = 0;
		CHECK(usb_is_initialized() == (i < HOLD_FAULT_LIMIT));
	}
	CHECK(usb_test_shutdown_calls == 1 && discovery.usb_failed);
	usb_retry_at_ms = monotonic_ms();
	for (int i = 0; i < 20; i++) discovery_update();
	CHECK(!usb_is_initialized() && usb_test_init_calls == 1);
	CHECK(unlink(hold) == 0);
	discovery_update();
	CHECK(!restore_hold && usb_is_initialized() && usb_test_init_calls == 2 && !discovery.usb_failed);
}

int main(int argc, char **argv)
{
	CHECK((argc == 2 || (argc == 3 && !strcmp(argv[2], "--discovery-only"))) && argv[1][0] == '/');
	int discovery_only = argc == 3;
	struct { const char *name; void (*run)(void); } tests[] = {
		{"缺少环境变量", test_missing_environment},
		{"拒绝相对路径", test_relative_paths},
		{"缺目录不自动创建", test_missing_directory},
		{"目录位置的普通文件保留", test_regular_directory_path},
		{"拒绝过长通信路径", test_long_path},
		{"支持共享目录软链接", test_directory_alias},
		{"已有目录权限和归属不变", test_directory_modes},
		{"配对记录属主跟随配对目录", test_adopt_records},
		{"进程锁竞争及重启复用", test_lock_lifetime},
		{"进程锁软链接不跟随", test_lock_symlink},
		{"进程锁硬链接不截断", test_lock_hardlink},
		{"进程锁管道不阻塞", test_lock_fifo},
		{"活动端点保留及进程掩码恢复", test_live_socket},
		{"私有陈旧端点重新监听", test_stale_socket},
		{"端点位置普通文件保留", test_socket_file},
		{"端点位置软链接保留", test_socket_symlink},
		{"端点位置目录保留", test_socket_directory},
		{"启动参数和禁用自动配对", test_options},
		{"发现协议严格解析", test_discovery_parser},
		{"单调窗口有界过期且同 token 不续期", test_discovery_window},
		{"启动旧 token 及重启拒绝自动开启", test_discovery_old_token},
		{"fake USB 停发现保留、清空 shutdown、重新开启", test_discovery_lifecycle},
		{"fake USB init/scan/process 错误不假 active 且新 token 重试", test_discovery_errors},
		{"请求文件旧 token 和无效内容拒绝", test_discovery_request_file},
		{"请求软硬链接拒绝且目标不变", test_discovery_link_files},
		{"请求管道不阻塞且目录拒绝", test_discovery_special_files},
		{"请求读边界长度及类型验证", test_discovery_file_bounds},
		{"root 状态原子替换、非 root 不确认", test_discovery_status_file},
		{"登记名单严格解析及 24/25/40 字符规范化和准入", test_registered_parser},
		{"登记名单单项 1..128 字节及 256 项总长度边界", test_registered_bounds},
		{"登记名单缺失、空、损坏、过长及原子替换", test_registered_files},
		{"登记名单软硬链接、管道、目录拒绝且目标保留", test_registered_link_and_special_files},
		{"fake 登记名单启动、重插准入、移除拒绝和保留连接生命周期", test_registered_lifecycle},
		{"登记名单启动不重放旧窗口、不合成设备或假 active", test_registered_startup},
		{"fake 登记 init/scan/process 故障无忙重试，名单变化、新 token 或到重试时刻才重试", test_registered_errors},
		{"fake 还原保持不准入不扫描、偶发故障不断开、超限才停、解除后恢复", test_restore_hold},
	};
	size_t total = sizeof(tests) / sizeof(tests[0]);
	size_t first = discovery_only ? 18 : 0;
	for (size_t i = first; i < total; i++) {
		pid_t child = fork();
		CHECK(child >= 0);
		if (!child) {
			path_to(fixture, sizeof(fixture), argv[1], "case-XXXXXX");
			CHECK(mkdtemp(fixture));
			path_to(run_dir, sizeof(run_dir), fixture, "run");
			path_to(pair_dir, sizeof(pair_dir), fixture, "pair");
			umask(0);
			CHECK(mkdir(run_dir, 0755) == 0 && mkdir(pair_dir, 0770) == 0);
			CHECK(setenv("IOSBK_USBMUXD_RUN_DIR", run_dir, 1) == 0);
			CHECK(setenv("IOSBK_PAIRING_DIR", pair_dir, 1) == 0);
			tests[i].run();
			_exit(0);
		}
		int status;
		CHECK(waitpid(child, &status, 0) == child);
		CHECK(WIFEXITED(status) && WEXITSTATUS(status) == 0);
		printf("通过：%s\n", tests[i].name);
	}
	printf("通过 %zu 项；uid=%ld；未链接或调用 USB 库。\n", total - first, (long)getuid());
	return 0;
}
