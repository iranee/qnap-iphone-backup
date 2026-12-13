#include <stdio.h>
#include <string.h>
#include <stdint.h>
#include <libimobiledevice/libimobiledevice.h>
#include <libimobiledevice/lockdown.h>
#include <plist/plist.h>

static const char *domain = "com.apple.mobile.wireless_lockdown";
static const char *key = "EnableWifiConnections";

static int result(const char *state, int enabled, int code)
{
    printf("{\"state\":\"%s\",\"enabled\":%s}\n", state,
           enabled < 0 ? "null" : enabled ? "true" : "false");
    return code;
}

int main(int argc, char **argv)
{
    if (argc == 2 && strcmp(argv[1], "--help") == 0) {
        puts("Usage: idevicewifi -u UDID enable|status (USB only)");
        return 0;
    }
    if (argc != 4 || strcmp(argv[1], "-u") != 0 || argv[2][0] == '\0' ||
        (strcmp(argv[3], "enable") != 0 && strcmp(argv[3], "status") != 0)) {
        return result("invalid_request", -1, 2);
    }
    idevice_t device = NULL;
    lockdownd_client_t client = NULL;
    plist_t value = NULL;
    const char *state = "connection_failed";
    int enabled = -1, code = 1;
    if (idevice_new_with_options(&device, argv[2], IDEVICE_LOOKUP_USBMUX) != IDEVICE_E_SUCCESS)
        goto done;
    if (lockdownd_client_new_with_handshake(device, &client, "iosbackup-wifi") != LOCKDOWN_E_SUCCESS) {
        state = "trust_required";
        goto done;
    }
    if (strcmp(argv[3], "enable") == 0) {
        if (lockdownd_get_value(client, NULL, "SupportsWifiSyncing", &value) == LOCKDOWN_E_SUCCESS &&
            value && plist_get_node_type(value) == PLIST_BOOLEAN) {
            uint8_t supported = 0;
            plist_get_bool_val(value, &supported);
            if (!supported) {
                state = "unsupported";
                goto done;
            }
        }
        if (value) plist_free(value);
        value = plist_new_bool(1);
        // lockdownd_set_value takes ownership even when sending or readback fails.
        lockdownd_error_t write_result = lockdownd_set_value(client, domain, key, value);
        value = NULL;
        if (write_result != LOCKDOWN_E_SUCCESS) {
            state = "write_failed";
            goto done;
        }
    }
    if (lockdownd_get_value(client, domain, key, &value) != LOCKDOWN_E_SUCCESS ||
        !value || plist_get_node_type(value) != PLIST_BOOLEAN) {
        state = "readback_failed";
        goto done;
    }
    uint8_t active = 0;
    plist_get_bool_val(value, &active);
    enabled = active != 0;
    state = enabled ? "enabled" : "disabled";
    code = enabled || strcmp(argv[3], "status") == 0 ? 0 : 1;
done:
    if (value) plist_free(value);
    if (client) lockdownd_client_free(client);
    if (device) idevice_free(device);
    return result(state, enabled, code);
}
