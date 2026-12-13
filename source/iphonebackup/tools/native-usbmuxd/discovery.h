// SPDX-License-Identifier: GPL-2.0-or-GPL-3.0
#ifndef IOSBK_DISCOVERY_H
#define IOSBK_DISCOVERY_H
#include <stddef.h>
#include <stdint.h>

#define DISCOVERY_REQUEST_LIMIT 64
#define DISCOVERY_WINDOW_SECONDS 600
#define DISCOVERY_PROFILE "iosbackup-usb-discovery-v1"
#define DISCOVERY_REGISTERED_FILE "usb-registered.devices"
#define DISCOVERY_ID_LIMIT 128
#define DISCOVERY_REGISTERED_MAX 256
#define DISCOVERY_REGISTERED_LIMIT (DISCOVERY_REGISTERED_MAX * (DISCOVERY_ID_LIMIT + 1))

/* Transport reconnect permission only; never evidence of pairing/trust. */
struct discovery_registered {
	size_t count;
	char ids[DISCOVERY_REGISTERED_MAX][DISCOVERY_ID_LIMIT + 1];
};
/* Strict LF records; invalid input always clears out. Serial normalization preserves case. */
int discovery_normalize_serial(const char *serial, size_t size, char out[DISCOVERY_ID_LIMIT + 1]);
int discovery_registered_parse(const char *data, size_t size, struct discovery_registered *out);
int discovery_device_allowed(int window, const struct discovery_registered *registered,
	const char *serial, size_t size);
/* Pinned run directory; no uid/mode restriction. Missing=0, valid=1, invalid=-1; failures clear out. */
int discovery_registered_read(int dirfd, struct discovery_registered *out);

struct discovery_request {
	int64_t deadline;
	char token[33];
};
struct discovery_state {
	char token[33];
	int requested;
	int usb_failed; /* Cleared by a changed registered set, a new token, or main's timed retry for registered devices. */
	int64_t expires_at;
	int64_t until_ms;
	char error[160];
};
enum discovery_action { DISCOVERY_IDLE, DISCOVERY_INIT, DISCOVERY_SCAN, DISCOVERY_SHUTDOWN };
/* Pure parsing/lifecycle: no clocks, files, devices or USB calls. */
int discovery_parse(const char *data, size_t size, struct discovery_request *out);
void discovery_seed(struct discovery_state *state, const struct discovery_request *old);
int discovery_accept(struct discovery_state *state, const struct discovery_request *request,
	int64_t unix_now, int64_t mono_ms);
void discovery_expire(struct discovery_state *state, int64_t mono_ms);
void discovery_close(struct discovery_state *state);
int discovery_enabled(const struct discovery_state *state);
int discovery_active(const struct discovery_state *state, int usb_running);
enum discovery_action discovery_plan(const struct discovery_state *state, int rescan,
	int usb_running, int retained_devices, int registered_devices);

/* Additional USB API, kept here rather than changing the upstream usb.h. */
void usb_discovery_set(int enable, int64_t until_ms);
void usb_registered_set_dir(int dirfd); /* Borrows main's pinned run-directory fd. */
int usb_is_initialized(void);
int usb_retained_devices(void);
int usb_get_error(void);
void usb_clear_error(void);
void usb_hold_set(int hold);
#endif
