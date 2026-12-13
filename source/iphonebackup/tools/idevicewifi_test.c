#define main wifi_main
#include "idevicewifi.c"
#undef main
#include <assert.h>

static int supported, active, read_failure, write_failure, writes;

idevice_error_t idevice_new_with_options(idevice_t *out, const char *udid, enum idevice_options options)
{
    assert(strcmp(udid, "SYNTHETIC-USB") == 0);
    assert(options == IDEVICE_LOOKUP_USBMUX);
    *out = (idevice_t)(uintptr_t)1;
    return IDEVICE_E_SUCCESS;
}
idevice_error_t idevice_free(idevice_t device) { (void)device; return IDEVICE_E_SUCCESS; }
lockdownd_error_t lockdownd_client_new_with_handshake(idevice_t device, lockdownd_client_t *out, const char *label)
{
    (void)device; (void)label;
    *out = (lockdownd_client_t)(uintptr_t)1;
    return LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t lockdownd_client_free(lockdownd_client_t client) { (void)client; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t lockdownd_get_value(lockdownd_client_t client, const char *d, const char *k, plist_t *value)
{
    (void)client;
    if (!d) {
        assert(strcmp(k, "SupportsWifiSyncing") == 0);
        *value = plist_new_bool(supported);
    } else {
        assert(strcmp(d, domain) == 0 && strcmp(k, key) == 0);
        if (read_failure) return LOCKDOWN_E_UNKNOWN_ERROR;
        *value = plist_new_bool(active);
    }
    return LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t lockdownd_set_value(lockdownd_client_t client, const char *d, const char *k, plist_t value)
{
    (void)client;
    uint8_t enabled = 0;
    assert(strcmp(d, domain) == 0 && strcmp(k, key) == 0);
    plist_get_bool_val(value, &enabled);
    assert(enabled == 1);
    plist_free(value);
    writes++;
    return write_failure ? LOCKDOWN_E_UNKNOWN_ERROR : LOCKDOWN_E_SUCCESS;
}
int main(void)
{
    char *enable[] = {"idevicewifi", "-u", "SYNTHETIC-USB", "enable"};
    char *status[] = {"idevicewifi", "-u", "SYNTHETIC-USB", "status"};
    supported = 1; active = 1;
    assert(wifi_main(4, enable) == 0 && writes == 1);
    active = 0;
    assert(wifi_main(4, enable) == 1 && writes == 2);
    assert(wifi_main(4, status) == 0 && writes == 2);
    read_failure = 1;
    assert(wifi_main(4, enable) == 1 && writes == 3);
    read_failure = 0; write_failure = 1; active = 1;
    assert(wifi_main(4, enable) == 1 && writes == 4);
    write_failure = 0; supported = 0;
    assert(wifi_main(4, enable) == 1 && writes == 4);
    assert(wifi_main(3, enable) == 2 && writes == 4);
    puts("PASS: USB-only selection, strict readback, no writes for status/unsupported/invalid request");
    return 0;
}
