/*
 * usb.c
 *
 * Copyright (C) 2009 Hector Martin <hector@marcansoft.com>
 * Copyright (C) 2009 Nikias Bassen <nikias@gmx.li>
 * Copyright (C) 2009-2020 Martin Szulecki <martin.szulecki@libimobiledevice.org>
 * Copyright (C) 2014 Mikkel Kamstrup Erlandsen <mikkel.kamstrup@xamarin.com>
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

// 2026-11-28 iPhoneBackup 修改：初始化失败时释放已取得的资源。
// 2026-12-01 iPhoneBackup 修改：主动接管被 QTS 相册占用的 iPhone（卸载其自动挂载、释放宿主驱动、
// 重试配置切换与 claim）；热插拔之外保留慢速轮询，兜底重试插入瞬间接管失败的设备。
// 2026-12-12 iPhoneBackup 修改：单台设备的传输或接管失败只丢弃该设备，由轮询再试，不再停掉整个 USB。
// 2026-12-13 iPhoneBackup 修改：还原保持期间不接管新设备、不做定时扫描，已连接的设备照常收发。
#ifdef HAVE_CONFIG_H
#include <config.h>
#endif

#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
#include <unistd.h>
#include <errno.h>
#include <sys/mount.h>
#include <sys/stat.h>
#include <fcntl.h>

#include <libusb.h>

#include "usb.h"
#include "log.h"
#include "device.h"
#include "utils.h"
#include "discovery.h"
#include <time.h>

#if (defined(LIBUSB_API_VERSION) && (LIBUSB_API_VERSION >= 0x01000102)) || (defined(LIBUSBX_API_VERSION) && (LIBUSBX_API_VERSION >= 0x01000102))
#define HAVE_LIBUSB_HOTPLUG_API 1
#endif

// interval for device connection/disconnection polling, in milliseconds
// we need this because there is currently no asynchronous device discovery mechanism in libusb
#define DEVICE_POLL_TIME 1000

// Number of parallel bulk transfers we have running for reading data from the device.
// Older versions of usbmuxd kept only 1, which leads to a mostly dormant USB port.
// 3 seems to be an all round sensible number - giving better read perf than
// Apples usbmuxd, at least.
#define NUM_RX_LOOPS 3

struct usb_device {
	libusb_device_handle *dev;
	uint8_t bus, address;
	char serial[256];
	int alive, closing;
	uint8_t interface, ep_in, ep_out;
	struct collection rx_xfers;
	struct collection tx_xfers;
	int wMaxPacketSize;
	uint64_t speed;
	struct libusb_device_descriptor devdesc;
};

static struct collection device_list;

static struct timeval next_dev_poll_time;

static int devlist_failures;
static int device_polling;
static int device_hotplug = 1;
static int hotplug_active;
static int usb_initialized;
static int discovery_new_devices;
static int64_t discovery_until_ms;
static int usb_last_error;
static int usb_draining;
static int usb_hold;

static int new_discovery_allowed(void)
{
	struct timespec now;
	if (!discovery_new_devices || usb_draining || usb_last_error || clock_gettime(CLOCK_MONOTONIC, &now))
		return 0;
	return (int64_t)now.tv_sec * 1000 + now.tv_nsec / 1000000 < discovery_until_ms;
}

void usb_discovery_set(int enable, int64_t until_ms)
{
	int opening = enable && !discovery_new_devices;
	int closing = !enable && discovery_new_devices;
	discovery_new_devices = enable;
	discovery_until_ms = enable ? until_ms : 0;
	if (opening) {
		usb_last_error = 0;
		if (usb_initialized)
			get_tick_count(&next_dev_poll_time); /* Next process call scans immediately. */
	} else if (closing && usb_initialized) {
		get_tick_count(&next_dev_poll_time);
		next_dev_poll_time.tv_sec += 5;
	}
	/* Polling and DEVICE_LEFT stay enabled for retained-device cleanup. */
}

int usb_is_initialized(void) { return usb_initialized; }
int usb_retained_devices(void) { return usb_initialized ? collection_count(&device_list) : 0; }
int usb_get_error(void) { return usb_last_error; }
void usb_clear_error(void) { usb_last_error = 0; }

/* Restore hold: retained devices keep working, nothing new is taken over, no timed scans. */
void usb_hold_set(int hold)
{
	if (usb_hold && !hold && usb_initialized)
		get_tick_count(&next_dev_poll_time); /* Next process call picks up what was plugged in meanwhile. */
	usb_hold = hold;
}

static int registered_dirfd = -1;
void usb_registered_set_dir(int dirfd) { registered_dirfd = dirfd; }

#ifdef __linux__
/* Kernel-cached sysfs attributes only: never issue a synchronous USB serial request
 * from a hotplug callback. The standard device-directory symlink is intentional;
 * individual attributes must be ordinary, non-symlink files and are bounded reads. */
static int sysfs_text(int dirfd, const char *name, char *text, size_t capacity)
{
	int fd = openat(dirfd, name, O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0)
		return -1;
	struct stat st;
	size_t size = 0;
	int result = -1;
	if (fstat(fd, &st) || !S_ISREG(st.st_mode))
		goto done;
	while (size < capacity) {
		ssize_t count = read(fd, text + size, capacity - size);
		if (count < 0 && errno == EINTR)
			continue;
		if (count < 0)
			goto done;
		if (!count)
			break;
		size += (size_t)count;
	}
	if (!size || size >= capacity || text[size - 1] != '\n' || memchr(text, 0, size))
		goto done;
	text[--size] = 0;
	result = (int)size;
 done:
	close(fd);
	return result;
}

static int sysfs_serial(libusb_device *dev, char serial[DISCOVERY_ID_LIMIT + 1])
{
	uint8_t ports[7]; /* USB topology permits at most seven port numbers. */
	int count = libusb_get_port_numbers(dev, ports, sizeof(ports));
	if (count <= 0 || count > (int)sizeof(ports))
		return -1;
	unsigned int bus = libusb_get_bus_number(dev), address = libusb_get_device_address(dev);
	if (!bus || !address)
		return -1;
	char path[128];
	int length = snprintf(path, sizeof(path), "/sys/bus/usb/devices/%u-", bus);
	for (int i = 0; i < count; i++) {
		if (!ports[i])
			return -1;
		int added = snprintf(path + length, sizeof(path) - (size_t)length, "%s%u", i ? "." : "", ports[i]);
		if (added < 0 || (size_t)added >= sizeof(path) - (size_t)length)
			return -1;
		length += added;
	}
	int dirfd = open(path, O_RDONLY | O_DIRECTORY | O_CLOEXEC);
	if (dirfd < 0)
		return -1;
	char expected_bus[16], expected_address[16], busnum[16], devnum[16];
	char text[DISCOVERY_ID_LIMIT + 2];
	snprintf(expected_bus, sizeof(expected_bus), "%u", bus);
	snprintf(expected_address, sizeof(expected_address), "%u", address);
	int result = -1;
	/* Pin the directory and check both sides of the read against this libusb device.
	 * A stale address, unplug/replug or unreadable sysfs never earns an exemption. */
	if (sysfs_text(dirfd, "busnum", busnum, sizeof(busnum)) <= 0 || strcmp(busnum, expected_bus) ||
		sysfs_text(dirfd, "devnum", devnum, sizeof(devnum)) <= 0 || strcmp(devnum, expected_address))
		goto done;
	int size = sysfs_text(dirfd, "serial", text, sizeof(text));
	if (size <= 0 || sysfs_text(dirfd, "devnum", devnum, sizeof(devnum)) <= 0 || strcmp(devnum, expected_address) ||
		sysfs_text(dirfd, "busnum", busnum, sizeof(busnum)) <= 0 || strcmp(busnum, expected_bus))
		goto done;
	result = discovery_normalize_serial(text, (size_t)size, serial);
 done:
	close(dirfd);
	return result;
}
#endif

static int new_device_allowed(libusb_device *dev, char identity[DISCOVERY_ID_LIMIT + 1])
{
	if (usb_hold || usb_draining || usb_last_error)
		return 0;
	if (new_discovery_allowed())
		return 1;
#ifdef __linux__
	struct discovery_registered registered;
	char serial[DISCOVERY_ID_LIMIT + 1];
	/* Re-read on EVERY takeover boundary, including retries; main's snapshot is
	 * only for lifecycle decisions and cannot authorize a stale/removed entry. */
	if (discovery_registered_read(registered_dirfd, &registered) != 1 || !registered.count ||
		sysfs_serial(dev, serial) || (identity[0] && strcmp(identity, serial)) ||
		!discovery_device_allowed(0, &registered, serial, strlen(serial)))
		return 0;
	strcpy(identity, serial);
	return 1;
#else
	(void)dev;
	(void)identity;
	return 0;
#endif
}

// QTS 相册服务把 iPhone 以 PTP 只读挂载到 /share/mtp_external/usb.BBB.DDD，
// 挂载进程经 usbfs 占用接口。仅 root 卸载本设备这一个自动挂载点，使其释放占用。
static void usb_release_qts_automount(uint8_t bus, uint8_t address)
{
	if (geteuid() != 0)
		return;
	char path[64];
	snprintf(path, sizeof(path), "/share/mtp_external/usb.%03d.%03d", bus, address);
	if (umount2(path, MNT_DETACH) == 0)
		usbmuxd_log(LL_NOTICE, "已卸载 QTS 相册自动挂载 %s，准备接管设备 %d-%d", path, bus, address);
	else if (errno == EINVAL || errno == ENOENT)
		usbmuxd_log(LL_NOTICE, "未发现 QTS 相册自动挂载 %s，直接接管设备 %d-%d", path, bus, address);
	else
		usbmuxd_log(LL_WARNING, "卸载 QTS 相册自动挂载 %s 失败: %s", path, strerror(errno));
}

// 释放当前配置上所有宿主内核驱动，为本服务接管让路；usbfs 占用靠卸载自动挂载解除。
static int usb_detach_host_drivers(libusb_device_handle *handle, libusb_device *dev, uint8_t bus, uint8_t address,
	char identity[DISCOVERY_ID_LIMIT + 1])
{
	int j, res;
	struct libusb_config_descriptor *config;
	res = libusb_get_active_config_descriptor(dev, &config);
	if (res != 0) {
		usbmuxd_log(LL_WARNING, "无法确认设备 %d-%d 当前配置: %s", bus, address, libusb_error_name(res));
		return 0;
	}
	for (j = 0; j < config->bNumInterfaces; j++) {
		const struct libusb_interface_descriptor *intf = &config->interface[j].altsetting[0];
		if (libusb_kernel_driver_active(handle, intf->bInterfaceNumber) != 1)
			continue;
		usbmuxd_log(LL_NOTICE, "接管设备 %d-%d：释放接口 %d 的宿主驱动", bus, address, intf->bInterfaceNumber);
		if (!new_device_allowed(dev, identity)) {
			libusb_free_config_descriptor(config);
			return -1;
		}
		res = libusb_detach_kernel_driver(handle, intf->bInterfaceNumber);
		if (res != 0 && res != LIBUSB_ERROR_NOT_FOUND)
			usbmuxd_log(LL_WARNING, "释放接口 %d 宿主驱动失败: %s", intf->bInterfaceNumber, libusb_error_name(res));
	}
	libusb_free_config_descriptor(config);
	return 0;
}

static void usb_disconnect(struct usb_device *dev)
{
	if(!dev->dev) {
		return;
	}

	/* Cancel in the main loop; callbacks must not resubmit on this handle. */
	dev->closing = 1;
	FOREACH(struct libusb_transfer *xfer, &dev->rx_xfers) {
		libusb_cancel_transfer(xfer);
	} ENDFOREACH
	FOREACH(struct libusb_transfer *xfer, &dev->tx_xfers) {
		libusb_cancel_transfer(xfer);
	} ENDFOREACH

	/* Bound the drain so a broken USB event source cannot stall the socket loop. */
	usb_draining = 1;
	for (int i = 0; i < 20 && (collection_count(&dev->rx_xfers) || collection_count(&dev->tx_xfers)); i++) {
		struct timeval tv = { .tv_usec = 1000 };
		int res = libusb_handle_events_timeout(NULL, &tv);
		if (res < 0 && res != LIBUSB_ERROR_INTERRUPTED) {
			usb_last_error = res;
			usbmuxd_log(LL_ERROR, "USB cancellation drain failed: %s", libusb_error_name(res));
			break;
		}
	}
	usb_draining = 0;
	if (collection_count(&dev->rx_xfers) || collection_count(&dev->tx_xfers)) {
		if (!usb_last_error)
			usb_last_error = LIBUSB_ERROR_TIMEOUT;
		usbmuxd_log(LL_ERROR, "USB cancellations incomplete for device %d-%d; closing handle", dev->bus, dev->address);
	} else {
		libusb_release_interface(dev->dev, dev->interface);
	}
	/* On Linux, close removes this handle's in-flight transfers and closes the
	 * usbfs fd. Free any uncompleted transfers only after that point. */
	libusb_close(dev->dev);
	FOREACH(struct libusb_transfer *xfer, &dev->rx_xfers) {
		xfer->flags |= LIBUSB_TRANSFER_FREE_BUFFER;
		libusb_free_transfer(xfer);
	} ENDFOREACH
	FOREACH(struct libusb_transfer *xfer, &dev->tx_xfers) {
		xfer->flags |= LIBUSB_TRANSFER_FREE_BUFFER;
		libusb_free_transfer(xfer);
	} ENDFOREACH
	collection_free(&dev->tx_xfers);
	collection_free(&dev->rx_xfers);
	dev->dev = NULL;
	collection_remove(&device_list, dev);
	free(dev);
}

static void reap_dead_devices(void) {
	FOREACH(struct usb_device *usbdev, &device_list) {
		if(!usbdev->alive) {
			device_remove(usbdev);
			usb_disconnect(usbdev);
		}
	} ENDFOREACH
}

// Callback from write operation
static void tx_callback(struct libusb_transfer *xfer)
{
	struct usb_device *dev = xfer->user_data;
	usbmuxd_log(LL_SPEW, "TX callback dev %d-%d len %d -> %d status %d", dev->bus, dev->address, xfer->length, xfer->actual_length, xfer->status);
	if(xfer->status != LIBUSB_TRANSFER_COMPLETED) {
		switch(xfer->status) {
			case LIBUSB_TRANSFER_COMPLETED: //shut up compiler
			case LIBUSB_TRANSFER_ERROR:
				// funny, this happens when we disconnect the device while waiting for a transfer, sometimes
				usbmuxd_log(LL_INFO, "Device %d-%d TX aborted due to error or disconnect", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_TIMED_OUT:
				usbmuxd_log(LL_ERROR, "TX transfer timed out for device %d-%d", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_CANCELLED:
				usbmuxd_log(LL_DEBUG, "Device %d-%d TX transfer cancelled", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_STALL:
				usbmuxd_log(LL_ERROR, "TX transfer stalled for device %d-%d", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_NO_DEVICE:
				// other times, this happens, and also even when we abort the transfer after device removal
				usbmuxd_log(LL_INFO, "Device %d-%d TX aborted due to disconnect", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_OVERFLOW:
				usbmuxd_log(LL_ERROR, "TX transfer overflow for device %d-%d", dev->bus, dev->address);
				break;
			// and nothing happens (this never gets called) if the device is freed after a disconnect! (bad)
			default:
				// this should never be reached.
				break;
		}
		// we can't usb_disconnect here due to a deadlock, so instead mark it as dead and reap it after processing events
		// we'll do device_remove there too
		dev->alive = 0;
	}
	if(xfer->buffer)
		free(xfer->buffer);
	collection_remove(&dev->tx_xfers, xfer);
	libusb_free_transfer(xfer);
}

int usb_send(struct usb_device *dev, const unsigned char *buf, int length)
{
	int res;
	struct libusb_transfer *xfer = libusb_alloc_transfer(0);
	if (!xfer)
		return usb_last_error = LIBUSB_ERROR_NO_MEM;
	libusb_fill_bulk_transfer(xfer, dev->dev, dev->ep_out, (void*)buf, length, tx_callback, dev, 0);
	if((res = libusb_submit_transfer(xfer)) < 0) {
		dev->alive = 0;
		usbmuxd_log(LL_ERROR, "Failed to submit TX transfer %p len %d to device %d-%d: %s", buf, length, dev->bus, dev->address, libusb_error_name(res));
		libusb_free_transfer(xfer);
		return res;
	}
	collection_add(&dev->tx_xfers, xfer);
	if (length % dev->wMaxPacketSize == 0) {
		usbmuxd_log(LL_DEBUG, "Send ZLP");
		// Send Zero Length Packet
		xfer = libusb_alloc_transfer(0);
		void *buffer = malloc(1);
		if (!xfer || !buffer) {
			usb_last_error = LIBUSB_ERROR_NO_MEM;
			libusb_free_transfer(xfer);
			free(buffer);
			return 0; /* The submitted bulk transfer already owns buf; main handles the latched error. */
		}
		libusb_fill_bulk_transfer(xfer, dev->dev, dev->ep_out, buffer, 0, tx_callback, dev, 0);
		if((res = libusb_submit_transfer(xfer)) < 0) {
			dev->alive = 0;
			usbmuxd_log(LL_ERROR, "Failed to submit TX ZLP transfer to device %d-%d: %s", dev->bus, dev->address, libusb_error_name(res));
			libusb_free_transfer(xfer);
			free(buffer);
			return 0; /* Do not let the caller free the already submitted bulk buffer. */
		}
		collection_add(&dev->tx_xfers, xfer);
	}
	return 0;
}

// Callback from read operation
// Under normal operation this issues a new read transfer request immediately,
// doing a kind of read-callback loop
static void rx_callback(struct libusb_transfer *xfer)
{
	struct usb_device *dev = xfer->user_data;
	usbmuxd_log(LL_SPEW, "RX callback dev %d-%d len %d status %d", dev->bus, dev->address, xfer->actual_length, xfer->status);
	if (dev->closing) {
		free(xfer->buffer);
		collection_remove(&dev->rx_xfers, xfer);
		libusb_free_transfer(xfer);
		return;
	}
	if(xfer->status == LIBUSB_TRANSFER_COMPLETED) {
		device_data_input(dev, xfer->buffer, xfer->actual_length);
		int submitted = libusb_submit_transfer(xfer);
		if (submitted < 0) {
			dev->alive = 0;
			free(xfer->buffer);
			collection_remove(&dev->rx_xfers, xfer);
			libusb_free_transfer(xfer);
		}
	} else {
		switch(xfer->status) {
			case LIBUSB_TRANSFER_COMPLETED: //shut up compiler
			case LIBUSB_TRANSFER_ERROR:
				// funny, this happens when we disconnect the device while waiting for a transfer, sometimes
				usbmuxd_log(LL_INFO, "Device %d-%d RX aborted due to error or disconnect", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_TIMED_OUT:
				usbmuxd_log(LL_ERROR, "RX transfer timed out for device %d-%d", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_CANCELLED:
				usbmuxd_log(LL_DEBUG, "Device %d-%d RX transfer cancelled", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_STALL:
				usbmuxd_log(LL_ERROR, "RX transfer stalled for device %d-%d", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_NO_DEVICE:
				// other times, this happens, and also even when we abort the transfer after device removal
				usbmuxd_log(LL_INFO, "Device %d-%d RX aborted due to disconnect", dev->bus, dev->address);
				break;
			case LIBUSB_TRANSFER_OVERFLOW:
				usbmuxd_log(LL_ERROR, "RX transfer overflow for device %d-%d", dev->bus, dev->address);
				break;
			// and nothing happens (this never gets called) if the device is freed after a disconnect! (bad)
			default:
				// this should never be reached.
				break;
		}

		free(xfer->buffer);
		collection_remove(&dev->rx_xfers, xfer);
		libusb_free_transfer(xfer);

		// we can't usb_disconnect here due to a deadlock, so instead mark it as dead and reap it after processing events
		// we'll do device_remove there too
		dev->alive = 0;
	}
}

// Start a read-callback loop for this device
static int start_rx_loop(struct usb_device *dev)
{
	int res;
	void *buf;
	struct libusb_transfer *xfer = libusb_alloc_transfer(0);
	buf = malloc(USB_MRU);
	if (!xfer || !buf) {
		libusb_free_transfer(xfer);
		free(buf);
		return usb_last_error = LIBUSB_ERROR_NO_MEM;
	}
	libusb_fill_bulk_transfer(xfer, dev->dev, dev->ep_in, buf, USB_MRU, rx_callback, dev, 0);
	if((res = libusb_submit_transfer(xfer)) != 0) {
		usbmuxd_log(LL_ERROR, "Failed to submit RX transfer to device %d-%d: %s", dev->bus, dev->address, libusb_error_name(res));
		libusb_free_transfer(xfer);
		free(buf);
		return res;
	}

	collection_add(&dev->rx_xfers, xfer);

	return 0;
}

static void get_serial_callback(struct libusb_transfer *transfer)
{
	unsigned int di, si;
	struct usb_device *usbdev = transfer->user_data;
	collection_remove(&usbdev->rx_xfers, transfer);
	if (usbdev->closing) {
		libusb_free_transfer(transfer);
		return;
	}

	if(transfer->status != LIBUSB_TRANSFER_COMPLETED) {
		usbdev->alive = 0;
		usbmuxd_log(LL_ERROR, "Failed to request serial for device %d-%d (%i)", usbdev->bus, usbdev->address, transfer->status);
		libusb_free_transfer(transfer);
		return;
	}

	/* De-unicode, taken from libusb */
	unsigned char *data = libusb_control_transfer_get_data(transfer);
	for (di = 0, si = 2; si < data[0] && di < sizeof(usbdev->serial)-1; si += 2) {
		if ((data[si] & 0x80) || (data[si + 1])) /* non-ASCII */
			usbdev->serial[di++] = '?';
		else if (data[si] == '\0')
			break;
		else
			usbdev->serial[di++] = data[si];
	}
	usbdev->serial[di] = '\0';

	usbmuxd_log(LL_INFO, "Got serial for device %d-%d", usbdev->bus, usbdev->address);

	libusb_free_transfer(transfer);

	/* Use the same 24 -> 8-16 normalization as the cached sysfs admission path.
	 * Other legacy serial strings still follow the explicit-window setup path. */
	char normalized[DISCOVERY_ID_LIMIT + 1];
	if (!discovery_normalize_serial(usbdev->serial, di, normalized))
		strcpy(usbdev->serial, normalized);

	/* Finish setup now */
	if(device_add(usbdev) < 0) {
		usbdev->alive = 0; /* Reap outside the libusb callback. */
		return;
	}

	// Spin up NUM_RX_LOOPS parallel usb data retrieval loops
	// Old usbmuxds used only 1 rx loop, but that leaves the
	// USB port sleeping most of the time
	int rx_loops = NUM_RX_LOOPS;
	for (rx_loops = NUM_RX_LOOPS; rx_loops > 0; rx_loops--) {
		if(start_rx_loop(usbdev) < 0) {
			usbmuxd_log(LL_WARNING, "Failed to start RX loop number %d", NUM_RX_LOOPS - rx_loops);
			break;
		}
	}

	// Ensure we have at least 1 RX loop going
	if (rx_loops == NUM_RX_LOOPS) {
		usbmuxd_log(LL_FATAL, "Failed to start any RX loop for device %d-%d",
					usbdev->bus, usbdev->address);
		usbdev->alive = 0; /* The main loop removes the device and drains transfers. */
		return;
	} else if (rx_loops > 0) {
		usbmuxd_log(LL_WARNING, "Failed to start all %d RX loops. Going on with %d loops. "
					"This may have negative impact on device read speed.",
					NUM_RX_LOOPS, NUM_RX_LOOPS - rx_loops);
	} else {
		usbmuxd_log(LL_DEBUG, "All %d RX loops started successfully", NUM_RX_LOOPS);
	}
}

static void get_langid_callback(struct libusb_transfer *transfer)
{
	int res;
	struct usb_device *usbdev = transfer->user_data;

	transfer->flags |= LIBUSB_TRANSFER_FREE_BUFFER;
	if (usbdev->closing) {
		collection_remove(&usbdev->rx_xfers, transfer);
		libusb_free_transfer(transfer);
		return;
	}

	if(transfer->status != LIBUSB_TRANSFER_COMPLETED) {
		 collection_remove(&usbdev->rx_xfers, transfer);
		 usbdev->alive = 0;
		 usbmuxd_log(LL_ERROR, "Failed to request lang ID for device %d-%d (%i)", usbdev->bus,
				 usbdev->address, transfer->status);
		 libusb_free_transfer(transfer);
		 return;
	}

	unsigned char *data = libusb_control_transfer_get_data(transfer);
	uint16_t langid = (uint16_t)(data[2] | (data[3] << 8));
	usbmuxd_log(LL_INFO, "Got lang ID %u for device %d-%d", langid, usbdev->bus, usbdev->address);

	/* re-use the same transfer */
	libusb_fill_control_setup(transfer->buffer, LIBUSB_ENDPOINT_IN, LIBUSB_REQUEST_GET_DESCRIPTOR,
			(uint16_t)((LIBUSB_DT_STRING << 8) | usbdev->devdesc.iSerialNumber),
			langid, 1024 + LIBUSB_CONTROL_SETUP_SIZE);
	libusb_fill_control_transfer(transfer, usbdev->dev, transfer->buffer, get_serial_callback, usbdev, 1000);

	if((res = libusb_submit_transfer(transfer)) < 0) {
		usbmuxd_log(LL_ERROR, "Could not request transfer for device %d-%d: %s", usbdev->bus, usbdev->address, libusb_error_name(res));
		collection_remove(&usbdev->rx_xfers, transfer);
		usbdev->alive = 0;
		libusb_free_transfer(transfer);
	}
}

static int usb_device_add(libusb_device* dev)
{
	int j, res;
	char identity[DISCOVERY_ID_LIMIT + 1] = {0};
	struct usb_device *usbdev = NULL;
	// the following are non-blocking operations on the device list
	uint8_t bus = libusb_get_bus_number(dev);
	uint8_t address = libusb_get_device_address(dev);
	struct libusb_device_descriptor devdesc;
	struct libusb_transfer *transfer;
	int found = 0;
	FOREACH(struct usb_device *usbdev, &device_list) {
		if(usbdev->bus == bus && usbdev->address == address) {
			usbdev->alive = 1;
			found = 1;
			break;
		}
	} ENDFOREACH
	if(found)
		return 0; //device already found, always marked alive even with discovery closed
	if (!new_device_allowed(dev, identity))
		return -1; /* Closed window: only a cached sysfs identity in the current registered set. */

	if((res = libusb_get_device_descriptor(dev, &devdesc)) != 0) {
		usbmuxd_log(LL_WARNING, "Could not get device descriptor for device %d-%d: %s", bus, address, libusb_error_name(res));
		return -1;
	}
	if(devdesc.idVendor != VID_APPLE)
		return -1;
	if((devdesc.idProduct != PID_APPLE_T2_COPROCESSOR) &&
		((devdesc.idProduct < PID_RANGE_LOW) ||
		(devdesc.idProduct > PID_RANGE_MAX)))
		return -1;
	libusb_device_handle *handle;
	usbmuxd_log(LL_NOTICE, "Found new device with v/p %04x:%04x at %d-%d", devdesc.idVendor, devdesc.idProduct, bus, address);
	// No synchronous USB serial reads here: this may run in the libusb hotplug callback.
	if (!new_device_allowed(dev, identity))
		return -1;
	if((res = libusb_open(dev, &handle)) != 0) {
		usbmuxd_log(LL_WARNING, "Could not open device %d-%d: %s", bus, address, libusb_error_name(res));
		return -1;
	}

	int desired_config = devdesc.bNumConfigurations;
	if (desired_config > 4) {
		desired_config = 4;
	}
	int current_config = 0;
	if (!new_device_allowed(dev, identity))
		goto takeover_denied;
	if((res = libusb_get_configuration(handle, &current_config)) != 0) {
		usbmuxd_log(LL_WARNING, "Could not get configuration for device %d-%d: %s", bus, address, libusb_error_name(res));
		libusb_close(handle);
		return -1;
	}
	if (current_config != desired_config) {
		if (!new_device_allowed(dev, identity))
			goto takeover_denied;
		usb_release_qts_automount(bus, address);
		res = LIBUSB_ERROR_BUSY;
		for (j = 0; j < 5 && res != 0; j++) {
			if (j)
				usleep(200 * 1000);
			if (!new_device_allowed(dev, identity))
				goto takeover_denied;
			if (current_config != 0 && usb_detach_host_drivers(handle, dev, bus, address, identity) < 0)
				goto takeover_denied;
			usbmuxd_log(LL_NOTICE, "Setting configuration for device %d-%d, from %d to %d (takeover attempt %d)", bus, address, current_config, desired_config, j + 1);
			if (!new_device_allowed(dev, identity))
				goto takeover_denied;
			res = libusb_set_configuration(handle, desired_config);
			if (res != 0)
				usbmuxd_log(LL_WARNING, "Could not set configuration %d for device %d-%d: %s", desired_config, bus, address, libusb_error_name(res));
		}
		if (res != 0) {
			libusb_close(handle);
			return -1; /* 仍被占用：下一轮轮询再试。 */
		}
	}

	struct libusb_config_descriptor *config;
	if((res = libusb_get_active_config_descriptor(dev, &config)) != 0) {
		usbmuxd_log(LL_WARNING, "Could not get configuration descriptor for device %d-%d: %s", bus, address, libusb_error_name(res));
		libusb_close(handle);
		return -1;
	}

	usbdev = calloc(1, sizeof(struct usb_device));
	if (!usbdev) {
		usb_last_error = LIBUSB_ERROR_NO_MEM;
		libusb_free_config_descriptor(config);
		libusb_close(handle);
		return -1;
	}

	for(j=0; j<config->bNumInterfaces; j++) {
		const struct libusb_interface_descriptor *intf = &config->interface[j].altsetting[0];
		if(intf->bInterfaceClass != INTERFACE_CLASS ||
		   intf->bInterfaceSubClass != INTERFACE_SUBCLASS ||
		   intf->bInterfaceProtocol != INTERFACE_PROTOCOL)
			continue;
		if(intf->bNumEndpoints != 2) {
			usbmuxd_log(LL_WARNING, "Endpoint count mismatch for interface %d of device %d-%d", intf->bInterfaceNumber, bus, address);
			continue;
		}
		if((intf->endpoint[0].bEndpointAddress & 0x80) == LIBUSB_ENDPOINT_OUT &&
		   (intf->endpoint[1].bEndpointAddress & 0x80) == LIBUSB_ENDPOINT_IN) {
			usbdev->interface = intf->bInterfaceNumber;
			usbdev->ep_out = intf->endpoint[0].bEndpointAddress;
			usbdev->ep_in = intf->endpoint[1].bEndpointAddress;
			usbmuxd_log(LL_INFO, "Found interface %d with endpoints %02x/%02x for device %d-%d", usbdev->interface, usbdev->ep_out, usbdev->ep_in, bus, address);
			break;
		} else if((intf->endpoint[1].bEndpointAddress & 0x80) == LIBUSB_ENDPOINT_OUT &&
		          (intf->endpoint[0].bEndpointAddress & 0x80) == LIBUSB_ENDPOINT_IN) {
			usbdev->interface = intf->bInterfaceNumber;
			usbdev->ep_out = intf->endpoint[1].bEndpointAddress;
			usbdev->ep_in = intf->endpoint[0].bEndpointAddress;
			usbmuxd_log(LL_INFO, "Found interface %d with swapped endpoints %02x/%02x for device %d-%d", usbdev->interface, usbdev->ep_out, usbdev->ep_in, bus, address);
			break;
		} else {
			usbmuxd_log(LL_WARNING, "Endpoint type mismatch for interface %d of device %d-%d", intf->bInterfaceNumber, bus, address);
		}
	}

	if(j == config->bNumInterfaces) {
		usbmuxd_log(LL_WARNING, "Could not find a suitable USB interface for device %d-%d", bus, address);
		libusb_free_config_descriptor(config);
		libusb_close(handle);
		free(usbdev);
		return -1;
	}

	libusb_free_config_descriptor(config);
	if (!new_device_allowed(dev, identity))
		goto takeover_denied;

	if (libusb_kernel_driver_active(handle, usbdev->interface) == 1) {
		usbmuxd_log(LL_NOTICE, "接管设备 %d-%d：claim 前释放接口 %d 的宿主驱动", bus, address, usbdev->interface);
		if (!new_device_allowed(dev, identity))
			goto takeover_denied;
		res = libusb_detach_kernel_driver(handle, usbdev->interface);
		if (res != 0 && res != LIBUSB_ERROR_NOT_FOUND)
			usbmuxd_log(LL_WARNING, "释放接口 %d 宿主驱动失败: %s", usbdev->interface, libusb_error_name(res));
	}
	if (!new_device_allowed(dev, identity))
		goto takeover_denied;
	res = libusb_claim_interface(handle, usbdev->interface);
	for (j = 0; res == LIBUSB_ERROR_BUSY && j < 5; j++) {
		usleep(200 * 1000);
		if (!new_device_allowed(dev, identity))
			goto takeover_denied;
		usb_release_qts_automount(bus, address);
		if (libusb_kernel_driver_active(handle, usbdev->interface) == 1) {
			if (!new_device_allowed(dev, identity))
				goto takeover_denied;
			libusb_detach_kernel_driver(handle, usbdev->interface);
		}
		if (!new_device_allowed(dev, identity))
			goto takeover_denied;
		res = libusb_claim_interface(handle, usbdev->interface);
	}
	if(res != 0) {
		usbmuxd_log(LL_WARNING, "Could not claim interface %d for device %d-%d: %s", usbdev->interface, bus, address, libusb_error_name(res));
		libusb_close(handle);
		free(usbdev);
		return -1;
	}

	transfer = libusb_alloc_transfer(0);
	if(!transfer) {
		usb_last_error = LIBUSB_ERROR_NO_MEM;
		usbmuxd_log(LL_WARNING, "Failed to allocate transfer for device %d-%d: %s", bus, address, libusb_error_name(res));
		libusb_close(handle);
		free(usbdev);
		return -1;
	}

	unsigned char *transfer_buffer = malloc(1024 + LIBUSB_CONTROL_SETUP_SIZE + 8);
	if (!transfer_buffer) {
		usb_last_error = LIBUSB_ERROR_NO_MEM;
		libusb_free_transfer(transfer);
		usbmuxd_log(LL_WARNING, "Failed to allocate transfer buffer for device %d-%d: %s", bus, address, libusb_error_name(res));
		libusb_close(handle);
		free(usbdev);
		return -1;
	}
	memset(transfer_buffer, '\0', 1024 + LIBUSB_CONTROL_SETUP_SIZE + 8);

	usbdev->serial[0] = 0;
	usbdev->bus = bus;
	usbdev->address = address;
	usbdev->devdesc = devdesc;
	usbdev->speed = 480000000;
	usbdev->dev = handle;
	usbdev->alive = 1;
	usbdev->wMaxPacketSize = libusb_get_max_packet_size(dev, usbdev->ep_out);
	if (usbdev->wMaxPacketSize <= 0) {
		usbmuxd_log(LL_ERROR, "Could not determine wMaxPacketSize for device %d-%d, setting to 64", usbdev->bus, usbdev->address);
		usbdev->wMaxPacketSize = 64;
	} else {
		usbmuxd_log(LL_INFO, "Using wMaxPacketSize=%d for device %d-%d", usbdev->wMaxPacketSize, usbdev->bus, usbdev->address);
	}

	switch (libusb_get_device_speed(dev)) {
		case LIBUSB_SPEED_LOW:
			usbdev->speed = 1500000;
			break;
		case LIBUSB_SPEED_FULL:
			usbdev->speed = 12000000;
			break;
		case LIBUSB_SPEED_SUPER:
			usbdev->speed = 5000000000;
			break;
		case LIBUSB_SPEED_HIGH:
		case LIBUSB_SPEED_UNKNOWN:
		default:
			usbdev->speed = 480000000;
			break;
	}

	usbmuxd_log(LL_NOTICE, "USB Speed is %g MBit/s for device %d-%d", (double)(usbdev->speed / 1000000.0), usbdev->bus, usbdev->address);

	/**
	 * From libusb:
	 * 	Asking for the zero'th index is special - it returns a string
	 * 	descriptor that contains all the language IDs supported by the
	 * 	device.
	 **/
	libusb_fill_control_setup(transfer_buffer, LIBUSB_ENDPOINT_IN, LIBUSB_REQUEST_GET_DESCRIPTOR, LIBUSB_DT_STRING << 8, 0, 1024 + LIBUSB_CONTROL_SETUP_SIZE);
	libusb_fill_control_transfer(transfer, handle, transfer_buffer, get_langid_callback, usbdev, 1000);

	collection_init(&usbdev->tx_xfers);
	collection_init(&usbdev->rx_xfers);
	if((res = libusb_submit_transfer(transfer)) < 0) {
		usbmuxd_log(LL_ERROR, "Could not request transfer for device %d-%d: %s", usbdev->bus, usbdev->address, libusb_error_name(res));
		libusb_free_transfer(transfer);
		libusb_close(handle);
		free(transfer_buffer);
		collection_free(&usbdev->tx_xfers);
		collection_free(&usbdev->rx_xfers);
		free(usbdev);
		return -1;
	}
	/* Claimed/pending devices must be retained and their control transfers drained on shutdown. */
	collection_add(&usbdev->rx_xfers, transfer);
	collection_add(&device_list, usbdev);

	return 0;
 takeover_denied:
	libusb_close(handle);
	free(usbdev);
	return -1; /* Policy revocation is not a USB fault and must not drop retained connections. */
}

int usb_discover(void)
{
	int cnt, i;
	int valid_count = 0;
	int poll_interval = new_discovery_allowed() ? DEVICE_POLL_TIME : 5000;
	libusb_device **devs;
	if (!usb_initialized)
		return 0;

	cnt = libusb_get_device_list(NULL, &devs);
	if(cnt < 0) {
		usbmuxd_log(LL_WARNING, "Could not get device list: %d (failure %d)", cnt, ++devlist_failures);
		usb_last_error = cnt;
		get_tick_count(&next_dev_poll_time);
		next_dev_poll_time.tv_usec += poll_interval * 1000;
		next_dev_poll_time.tv_sec += next_dev_poll_time.tv_usec / 1000000;
		next_dev_poll_time.tv_usec %= 1000000;
		return cnt; /* Even the first failed scan is unknown, never an active acknowledgement. */
	}
	devlist_failures = 0;

	usbmuxd_log(LL_SPEW, "usb_discover: scanning %d devices", cnt);

	// Mark all devices as dead, and do a mark-sweep like
	// collection of dead devices
	FOREACH(struct usb_device *usbdev, &device_list) {
		usbdev->alive = 0;
	} ENDFOREACH

	// Enumerate all USB devices and mark the ones we already know
	// about as live, again
	for(i=0; i<cnt; i++) {
		libusb_device *dev = devs[i];
		if (usb_device_add(dev) < 0) {
			continue;
		}
		valid_count++;
	}

	// Clean out any device we didn't mark back as live
	reap_dead_devices();

	libusb_free_device_list(devs, 1);

	get_tick_count(&next_dev_poll_time);
	next_dev_poll_time.tv_usec += poll_interval * 1000;
	next_dev_poll_time.tv_sec += next_dev_poll_time.tv_usec / 1000000;
	next_dev_poll_time.tv_usec = next_dev_poll_time.tv_usec % 1000000;

	return usb_last_error < 0 ? usb_last_error : valid_count;
}

const char *usb_get_serial(struct usb_device *dev)
{
	if(!dev->dev) {
		return NULL;
	}
	return dev->serial;
}

uint32_t usb_get_location(struct usb_device *dev)
{
	if(!dev->dev) {
		return 0;
	}
	return (dev->bus << 16) | dev->address;
}

uint16_t usb_get_pid(struct usb_device *dev)
{
	if(!dev->dev) {
		return 0;
	}
	return dev->devdesc.idProduct;
}

uint64_t usb_get_speed(struct usb_device *dev)
{
	if (!dev->dev) {
		return 0;
	}
	return dev->speed;
}

void usb_get_fds(struct fdlist *list)
{
	if (!usb_initialized)
		return;
	const struct libusb_pollfd **usbfds;
	const struct libusb_pollfd **p;
	usbfds = libusb_get_pollfds(NULL);
	if(!usbfds) {
		usbmuxd_log(LL_ERROR, "libusb_get_pollfds failed");
		usb_last_error = LIBUSB_ERROR_OTHER;
		return;
	}
	p = usbfds;
	while(*p) {
		fdlist_add(list, FD_USB, (*p)->fd, (*p)->events);
		p++;
	}
	free(usbfds);
}

void usb_autodiscover(int enable)
{
	usbmuxd_log(LL_DEBUG, "usb polling enable: %d", enable);
	device_polling = enable;
	device_hotplug = enable;
}

static int dev_poll_remain_ms(void)
{
	int msecs;
	struct timeval tv;
	if(!device_polling || usb_hold)
		return 100000; // devices will never be polled if this is > 0
	get_tick_count(&tv);
	msecs = (next_dev_poll_time.tv_sec - tv.tv_sec) * 1000;
	msecs += (next_dev_poll_time.tv_usec - tv.tv_usec) / 1000;
	if(msecs < 0)
		return 0;
	return msecs;
}

int usb_get_timeout(void)
{
	if (!usb_initialized)
		return 1000;
	struct timeval tv;
	int msec;
	int res;
	int pollrem;
	pollrem = dev_poll_remain_ms();
	res = libusb_get_next_timeout(NULL, &tv);
	if(res == 0)
		return pollrem;
	if(res < 0) {
		usbmuxd_log(LL_ERROR, "libusb_get_next_timeout failed: %s", libusb_error_name(res));
		usb_last_error = res;
		return pollrem;
	}
	msec = tv.tv_sec * 1000;
	msec += tv.tv_usec / 1000;
	if(msec > pollrem)
		return pollrem;
	return msec;
}

int usb_process(void)
{
	if (!usb_initialized)
		return 0;
	int res;
	struct timeval tv;
	tv.tv_sec = tv.tv_usec = 0;
	res = libusb_handle_events_timeout(NULL, &tv);
	if(res < 0) {
		usbmuxd_log(LL_ERROR, "libusb_handle_events_timeout failed: %s", libusb_error_name(res));
		usb_last_error = res;
		return res;
	}

	// reap devices marked dead due to an RX error
	reap_dead_devices();

	if(dev_poll_remain_ms() <= 0) {
		res = usb_discover();
		if(res < 0) {
			usbmuxd_log(LL_ERROR, "usb_discover failed: %s", libusb_error_name(res));
			return res;
		}
	}
	return 0;
}

int usb_process_timeout(int msec)
{
	if (!usb_initialized)
		return 0;
	int res;
	struct timeval tleft, tcur, tfin;
	get_tick_count(&tcur);
	tfin.tv_sec = tcur.tv_sec + (msec / 1000);
	tfin.tv_usec = tcur.tv_usec + (msec % 1000) * 1000;
	tfin.tv_sec += tfin.tv_usec / 1000000;
	tfin.tv_usec %= 1000000;
	while((tfin.tv_sec > tcur.tv_sec) || ((tfin.tv_sec == tcur.tv_sec) && (tfin.tv_usec > tcur.tv_usec))) {
		tleft.tv_sec = tfin.tv_sec - tcur.tv_sec;
		tleft.tv_usec = tfin.tv_usec - tcur.tv_usec;
		if(tleft.tv_usec < 0) {
			tleft.tv_usec += 1000000;
			tleft.tv_sec -= 1;
		}
		res = libusb_handle_events_timeout(NULL, &tleft);
		if(res < 0) {
			usbmuxd_log(LL_ERROR, "libusb_handle_events_timeout failed: %s", libusb_error_name(res));
			usb_last_error = res;
			return res;
		}
		// reap devices marked dead due to an RX error
		reap_dead_devices();
		get_tick_count(&tcur);
	}
	return 0;
}

#ifdef HAVE_LIBUSB_HOTPLUG_API
static libusb_hotplug_callback_handle usb_hotplug_cb_handle;

static int usb_hotplug_cb(libusb_context *ctx, libusb_device *device, libusb_hotplug_event event, void *user_data)
{
	if (LIBUSB_HOTPLUG_EVENT_DEVICE_ARRIVED == event) {
		if (device_hotplug) {
			usb_device_add(device);
		}
	} else if (LIBUSB_HOTPLUG_EVENT_DEVICE_LEFT == event) {
		uint8_t bus = libusb_get_bus_number(device);
		uint8_t address = libusb_get_device_address(device);
		FOREACH(struct usb_device *usbdev, &device_list) {
			if(usbdev->bus == bus && usbdev->address == address) {
				usbdev->alive = 0;
				device_remove(usbdev);
				break;
			}
		} ENDFOREACH
	} else {
		usbmuxd_log(LL_ERROR, "Unhandled event %d", event);
	}
	return 0;
}
#endif

int usb_init(void)
{
	int res;
	if (usb_initialized)
		return usb_retained_devices();
	hotplug_active = 0;
	device_hotplug = 1;
	usb_draining = 0;
	usb_last_error = 0;
	memset(&next_dev_poll_time, 0, sizeof(next_dev_poll_time));
	const struct libusb_version* libusb_version_info = libusb_get_version();
	usbmuxd_log(LL_NOTICE, "Using libusb %d.%d.%d", libusb_version_info->major, libusb_version_info->minor, libusb_version_info->micro);

	devlist_failures = 0;
	device_polling = 1;
	res = libusb_init(NULL);
	if (res != 0) {
		usbmuxd_log(LL_ERROR, "libusb_init failed: %s", libusb_error_name(res));
		usb_last_error = res;
		return res;
	}

#if LIBUSB_API_VERSION >= 0x01000106
	libusb_set_option(NULL, LIBUSB_OPTION_LOG_LEVEL, (log_level >= LL_DEBUG ? LIBUSB_LOG_LEVEL_DEBUG: (log_level >= LL_WARNING ? LIBUSB_LOG_LEVEL_WARNING: LIBUSB_LOG_LEVEL_NONE)));
#else
	libusb_set_debug(NULL, (log_level >= LL_DEBUG ? LIBUSB_LOG_LEVEL_DEBUG: (log_level >= LL_WARNING ? LIBUSB_LOG_LEVEL_WARNING: LIBUSB_LOG_LEVEL_NONE)));
#endif

	collection_init(&device_list);
	usb_initialized = 1;

#ifdef HAVE_LIBUSB_HOTPLUG_API
	if (libusb_has_capability(LIBUSB_CAP_HAS_HOTPLUG)) {
		usbmuxd_log(LL_INFO, "Registering for libusb hotplug events");
		res = libusb_hotplug_register_callback(NULL, LIBUSB_HOTPLUG_EVENT_DEVICE_ARRIVED | LIBUSB_HOTPLUG_EVENT_DEVICE_LEFT, LIBUSB_HOTPLUG_ENUMERATE, VID_APPLE, LIBUSB_HOTPLUG_MATCH_ANY, 0, usb_hotplug_cb, NULL, &usb_hotplug_cb_handle);
		if (res == LIBUSB_SUCCESS) {
			hotplug_active = 1;
			usbmuxd_log(LL_INFO, "热插拔监听已注册；发现窗口内 1 秒轮询，关闭后 5 秒检查已登记重连及保留设备");
		} else {
			usbmuxd_log(LL_ERROR, "ERROR: Could not register for libusb hotplug events. %s", libusb_error_name(res));
		}
	} else {
		usbmuxd_log(LL_ERROR, "libusb does not support hotplug events");
	}
#endif
	if (device_polling) {
		res = usb_discover();
		if (res >= 0 && usb_last_error < 0)
			res = usb_last_error;
		if (res < 0)
			usb_shutdown();
	} else {
		res = collection_count(&device_list);
	}
	return res;
}

void usb_shutdown(void)
{
	if (!usb_initialized)
		return;
	usbmuxd_log(LL_DEBUG, "usb_shutdown");

#ifdef HAVE_LIBUSB_HOTPLUG_API
	if (hotplug_active)
		libusb_hotplug_deregister_callback(NULL, usb_hotplug_cb_handle);
#endif

	FOREACH(struct usb_device *usbdev, &device_list) {
		device_remove(usbdev);
		usb_disconnect(usbdev);
	} ENDFOREACH
	collection_free(&device_list);
	libusb_exit(NULL);
	usb_initialized = 0;
	hotplug_active = 0;
	devlist_failures = 0;
	device_polling = 0;
	device_hotplug = 1;
}
