// SPDX-License-Identifier: GPL-2.0-or-GPL-3.0
/* Fake lifecycle only: never links libusb and never represents a real USB test. */
#include <stdlib.h>
#include <string.h>
#include "usb.h"
#include "discovery.h"

static int running, enabled, retained, last_error, hold;
static int registered_dirfd = -1;
void usb_registered_set_dir(int dirfd) { registered_dirfd = dirfd; }
/* Policy probe only: does not enumerate, add, publish or simulate a physical device. */
int usb_test_new_device_allowed(const char *serial)
{
	struct discovery_registered registered;
	discovery_registered_read(registered_dirfd, &registered);
	return running && !hold && !last_error && discovery_device_allowed(enabled, &registered,
		serial, serial ? strlen(serial) : 0);
}
int usb_test_window_enabled(void) { return enabled; }
int usb_test_init_calls, usb_test_shutdown_calls, usb_test_scan_calls;
int usb_test_init_error, usb_test_process_error, usb_test_scan_error;

void usb_test_reset(void)
{
	running = enabled = retained = last_error = hold = 0;
	usb_test_init_calls = usb_test_shutdown_calls = usb_test_scan_calls = 0;
	usb_test_init_error = usb_test_process_error = usb_test_scan_error = 0;
}
void usb_test_devices(int count) { retained = running ? count : 0; }
void usb_discovery_set(int enable, int64_t until_ms)
{
	(void)until_ms;
	if (enable && !enabled)
		last_error = 0;
	enabled = enable;
}
int usb_is_initialized(void) { return running; }
int usb_retained_devices(void) { return running ? retained : 0; }
int usb_get_error(void) { return last_error; }
void usb_clear_error(void) { last_error = 0; }
void usb_hold_set(int value) { hold = value; }
int usb_init(void)
{
	if (running)
		return retained;
	usb_test_init_calls++;
	const char *fail = getenv("IOSBK_TEST_USB_INIT_FAIL_ONCE");
	int error = usb_test_init_error ? usb_test_init_error :
		(fail && fail[0] == '1' && usb_test_init_calls == 1 ? -99 : 0);
	if (error)
		return last_error = error;
	last_error = 0;
	running = 1;
	return usb_discover();
}
void usb_shutdown(void)
{
	if (!running)
		return;
	usb_test_shutdown_calls++;
	running = retained = 0;
}
void usb_get_fds(struct fdlist *list) { (void)list; }
int usb_get_timeout(void) { return 1000; }
int usb_process(void)
{
	if (!running)
		return 0;
	const char *fail = getenv("IOSBK_TEST_USB_PROCESS_ERROR");
	if (usb_test_process_error || (fail && fail[0] == '1'))
		return last_error = usb_test_process_error ? usb_test_process_error : -98;
	return 0;
}
int usb_process_timeout(int msec) { (void)msec; return usb_process(); }
int usb_discover(void)
{
	if (!running)
		return 0;
	usb_test_scan_calls++;
	if (usb_test_scan_error)
		return last_error = usb_test_scan_error;
	return retained;
}
void usb_autodiscover(int enable) { (void)enable; }
const char *usb_get_serial(struct usb_device *dev) { (void)dev; abort(); }
uint32_t usb_get_location(struct usb_device *dev) { (void)dev; abort(); }
uint16_t usb_get_pid(struct usb_device *dev) { (void)dev; abort(); }
uint64_t usb_get_speed(struct usb_device *dev) { (void)dev; abort(); }
int usb_send(struct usb_device *dev, const unsigned char *buf, int length)
{
	(void)dev;
	(void)buf;
	(void)length;
	abort();
}
