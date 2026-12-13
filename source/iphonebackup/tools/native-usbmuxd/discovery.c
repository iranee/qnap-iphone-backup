// SPDX-License-Identifier: GPL-2.0-or-GPL-3.0
#define _GNU_SOURCE
#include "discovery.h"
#include <string.h>
#include <limits.h>
#include <stdlib.h>
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>
#include <sys/stat.h>

static int id_character(unsigned char c)
{
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '-';
}

int discovery_normalize_serial(const char *serial, size_t size, char out[DISCOVERY_ID_LIMIT + 1])
{
	if (!out)
		return -1;
	out[0] = 0;
	if (!serial || !size || size > DISCOVERY_ID_LIMIT)
		return -1;
	int hyphen = 0;
	for (size_t i = 0; i < size; i++) {
		if (!id_character((unsigned char)serial[i]))
			return -1;
		hyphen |= serial[i] == '-';
	}
	if (size == 24 && !hyphen) {
		memcpy(out, serial, 8);
		out[8] = '-';
		memcpy(out + 9, serial + 8, 16);
		out[25] = 0;
	} else {
		memcpy(out, serial, size);
		out[size] = 0;
	}
	return 0;
}

static void id_fold(char *id)
{
	for (; *id; id++)
		if (*id >= 'a' && *id <= 'z')
			*id -= 'a' - 'A';
}

static int id_compare(const void *a, const void *b)
{
	return strcmp(a, b);
}

int discovery_registered_parse(const char *data, size_t size, struct discovery_registered *out)
{
	if (!out)
		return -1;
	memset(out, 0, sizeof(*out));
	if ((!data && size) || size > DISCOVERY_REGISTERED_LIMIT)
		return -1;
	size_t start = 0;
	for (size_t i = 0; i < size; i++) {
		if (data[i] != '\n')
			continue;
		if (out->count == DISCOVERY_REGISTERED_MAX ||
			discovery_normalize_serial(data + start, i - start, out->ids[out->count]))
			goto invalid;
		id_fold(out->ids[out->count++]);
		start = i + 1;
	}
	if (start != size)
		goto invalid;
	/* Canonical set: reordering, casing and duplicate lines must not trigger USB error retries. */
	qsort(out->ids, out->count, sizeof(out->ids[0]), id_compare);
	size_t unique = 0;
	for (size_t i = 0; i < out->count; i++) {
		if (unique && !strcmp(out->ids[unique - 1], out->ids[i]))
			continue;
		if (unique != i)
			memcpy(out->ids[unique], out->ids[i], sizeof(out->ids[0]));
		unique++;
	}
	memset(out->ids + unique, 0, (DISCOVERY_REGISTERED_MAX - unique) * sizeof(out->ids[0]));
	out->count = unique;
	return 0;
 invalid:
	memset(out, 0, sizeof(*out));
	return -1;
}

int discovery_device_allowed(int window, const struct discovery_registered *registered,
	const char *serial, size_t size)
{
	if (window)
		return 1;
	char id[DISCOVERY_ID_LIMIT + 1];
	if (!registered || !registered->count || registered->count > DISCOVERY_REGISTERED_MAX ||
		discovery_normalize_serial(serial, size, id))
		return 0;
	id_fold(id);
	return bsearch(id, registered->ids, registered->count, sizeof(registered->ids[0]), id_compare) != NULL;
}

static int same_registered_file(const struct stat *a, const struct stat *b)
{
	return S_ISREG(b->st_mode) && b->st_nlink == 1 &&
		a->st_dev == b->st_dev && a->st_ino == b->st_ino && a->st_size == b->st_size &&
		a->st_mtim.tv_sec == b->st_mtim.tv_sec && a->st_mtim.tv_nsec == b->st_mtim.tv_nsec &&
		a->st_ctim.tv_sec == b->st_ctim.tv_sec && a->st_ctim.tv_nsec == b->st_ctim.tv_nsec;
}

int discovery_registered_read(int dirfd, struct discovery_registered *out)
{
	if (!out)
		return -1;
	memset(out, 0, sizeof(*out));
	if (dirfd < 0)
		return -1; /* Never fall back to the working directory. */
	int fd = openat(dirfd, DISCOVERY_REGISTERED_FILE, O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0)
		return errno == ENOENT ? 0 : -1;
	struct stat before, after, named;
	int result = -1;
	char text[DISCOVERY_REGISTERED_LIMIT + 1];
	size_t size = 0;
	if (fstat(fd, &before) || !S_ISREG(before.st_mode) || before.st_nlink != 1 ||
		before.st_size < 0 || before.st_size > DISCOVERY_REGISTERED_LIMIT)
		goto done;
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
	if (size > DISCOVERY_REGISTERED_LIMIT || size != (size_t)before.st_size ||
		fstat(fd, &after) || !same_registered_file(&before, &after) ||
		fstatat(dirfd, DISCOVERY_REGISTERED_FILE, &named, AT_SYMLINK_NOFOLLOW) ||
		!same_registered_file(&before, &named) || discovery_registered_parse(text, size, out))
		goto done;
	result = 1;
 done:
	close(fd);
	if (result < 0)
		memset(out, 0, sizeof(*out));
	return result;
}

int discovery_parse(const char *data, size_t size, struct discovery_request *out)
{
	struct discovery_request parsed = {0};
	size_t i = 0;
	if (!data || !out || size > DISCOVERY_REQUEST_LIMIT || size < 35)
		return -1;
	while (i < size && data[i] >= '0' && data[i] <= '9') {
		int digit = data[i++] - '0';
		if (parsed.deadline > (INT64_MAX - digit) / 10)
			return -1;
		parsed.deadline = parsed.deadline * 10 + digit;
	}
	if (!i || i >= size || data[i++] != '\n' || size - i != 33 || data[size - 1] != '\n')
		return -1;
	for (size_t j = 0; j < 32; j++) {
		char c = data[i + j];
		if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')))
			return -1;
		parsed.token[j] = c;
	}
	*out = parsed;
	return 0;
}

void discovery_seed(struct discovery_state *state, const struct discovery_request *old)
{
	memset(state, 0, sizeof(*state));
	if (old)
		memcpy(state->token, old->token, sizeof(state->token));
}

void discovery_close(struct discovery_state *state)
{
	state->requested = 0;
	state->expires_at = state->until_ms = 0;
}

int discovery_accept(struct discovery_state *state, const struct discovery_request *request,
	int64_t unix_now, int64_t mono_ms)
{
	if (!strcmp(state->token, request->token))
		return 0; /* Neither changed deadlines nor wall-clock jumps renew this token. */
	memcpy(state->token, request->token, sizeof(state->token));
	state->error[0] = 0;
	state->usb_failed = 0;
	discovery_close(state);
	if (unix_now >= 0 && mono_ms >= 0 && request->deadline > unix_now) {
		int64_t seconds = request->deadline - unix_now;
		if (seconds > DISCOVERY_WINDOW_SECONDS)
			seconds = DISCOVERY_WINDOW_SECONDS;
		if (mono_ms <= INT64_MAX - seconds * 1000) {
			state->requested = 1;
			state->expires_at = unix_now + seconds;
			state->until_ms = mono_ms + seconds * 1000;
		}
	}
	return 1;
}

void discovery_expire(struct discovery_state *state, int64_t mono_ms)
{
	if (mono_ms < 0 || mono_ms >= state->until_ms)
		discovery_close(state);
}

int discovery_enabled(const struct discovery_state *state)
{
	return state->requested && !state->error[0];
}

int discovery_active(const struct discovery_state *state, int usb_running)
{
	return discovery_enabled(state) && usb_running;
}

enum discovery_action discovery_plan(const struct discovery_state *state, int rescan,
	int usb_running, int retained_devices, int registered_devices)
{
	if (!discovery_enabled(state) && registered_devices == 0)
		return usb_running && retained_devices == 0 ? DISCOVERY_SHUTDOWN : DISCOVERY_IDLE;
	if (state->usb_failed)
		return DISCOVERY_IDLE;
	if (!usb_running)
		return DISCOVERY_INIT;
	return rescan ? DISCOVERY_SCAN : DISCOVERY_IDLE;
}
