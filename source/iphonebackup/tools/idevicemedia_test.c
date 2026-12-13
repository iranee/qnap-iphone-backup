/* Synthetic only: links libplist, NOT libimobiledevice or libusbmuxd. Any new
 * device API used by the implementation must have an explicit mock to link. */
#define _POSIX_C_SOURCE 200809L
#include <stdlib.h>
#include <assert.h>
#include <plist/plist.h>
/* Track helper malloc buffers and mock-owned SpringBoard replies, including
 * replies returned together with an error. Other library allocations remain
 * owned by libplist. No real device/mux library is linked. */
static void *tracked_buffers[256];
static unsigned tracked_count, malloc_calls, malloc_failure;
static plist_t tracked_state, tracked_reply;
static void track_buffer(void *p)
{
    assert(p && tracked_count < 256);
    tracked_buffers[tracked_count++] = p;
}
static void *checked_malloc(size_t size)
{
    if (++malloc_calls == malloc_failure) return NULL;
    void *p = malloc(size);
    if (p) track_buffer(p);
    return p;
}
static void checked_free(void *p)
{
    for (unsigned i = 0; i < tracked_count; i++) {
        if (tracked_buffers[i] == p) {
            tracked_buffers[i] = tracked_buffers[--tracked_count];
            break;
        }
    }
    free(p);
}
static void checked_plist_free(plist_t node)
{
    for (plist_t p = tracked_state; p; p = plist_get_parent(p)) {
        if (p == node) { tracked_state = NULL; break; }
    }
    if (node == tracked_reply) tracked_reply = NULL;
    plist_free(node);
}
#define malloc checked_malloc
#define free checked_free
#define plist_free checked_plist_free
#define main media_main
#include "idevicemedia.c"
#undef main
#undef malloc
#undef free
#undef plist_free
#include <assert.h>
#include <unistd.h>
#include <dirent.h>

struct fake_node { const char *path, *kind; uint64_t size, mtime; };
static struct fake_node nodes[32];
static size_t node_count;
static int devices, clients, services, afcs, dictionaries, handles, insts, houses, sbs;
static int service_calls, browse_calls, lookup_calls, vend_calls, icon_calls, app_afc;
static int inst_failure, browse_failure, lookup_failure, house_failure, vend_failure, result_failure;
static int sb_failure, icon_failure, no_service_port, client_failure;
static int catalog_count, catalog_variant, lookup_variant, flag_variant, house_variant;
static const char *catalog_id, *catalog_name;
static int home_mode, wallpaper_calls, state_calls, wallpaper_failure, state_failure;
static int icon_failure_call, sb_new_calls, sb_poisoned, wallpaper_transport_error;
static sbservices_client_t active_sb, state_sb;
static plist_t home_fixture, metrics_fixture;
static int pls, pls_new_calls, pls_failure, pls_null_client, pls_send_failure, pls_receive_failure;
static int preview_calls, metrics_calls, preview_failure, metrics_failure, wallpaper_valid_replies;
static int pls_command, pls_poisoned, pls_sent, pls_received;
static property_list_service_client_t active_pls, preview_pls, legacy_pls;
static uint64_t expected_width, expected_height;
static char requested_ids[HOME_ICONS][256];
static const char *const system_id = "com.apple.MobileSMS";
static const char *const shared_id = "org.example.Shared";
static const unsigned char png_fixture[] = {
    0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
    0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
    0x08, 0x04, 0x00, 0x00, 0x00, 0xb5, 0x1c, 0x0c, 0x02, 0x00, 0x00, 0x00,
    0x0b, 0x49, 0x44, 0x41, 0x54, 0x78, 0xda, 0x63, 0x64, 0xf8, 0x0f, 0x00,
    0x01, 0x05, 0x01, 0x01, 0x27, 0x18, 0xe3, 0x66, 0x00, 0x00, 0x00, 0x00,
    0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82
};
static int connects, opens, reads, seeks, dir_reads, info_calls;
static enum idevice_options selected;
static uint64_t position;
static int connection_failure, record_failure, session_failure, service_failure, afc_failure;
static int short_read, read_failure, seek_failure, close_failure, open_failure;
static int change_open, change_read, change_directory, corrupt_info, info_failure, directory_failure;
static int generated_dirs, generated_files, malformed_name, broken_pipe, library_noise;
static unsigned cases;
static char *output, *diagnostic;
static size_t output_length;
static const uint64_t timestamp = UINT64_C(1700000000123456789);

static void add(const char *path, const char *kind, uint64_t size)
{
    assert(node_count < sizeof(nodes)/sizeof(nodes[0]));
    nodes[node_count++] = (struct fake_node){path, kind, size, timestamp};
}

static void reset(void)
{
    assert(!tracked_count && !tracked_state && !tracked_reply);
    malloc_calls = malloc_failure = 0;
    if (home_fixture) plist_free(home_fixture);
    home_fixture = NULL;
    if (metrics_fixture) plist_free(metrics_fixture);
    metrics_fixture = NULL;
    assert(!pls && !active_pls);
    pls_new_calls = pls_failure = pls_null_client = pls_send_failure = pls_receive_failure = 0;
    preview_calls = metrics_calls = preview_failure = metrics_failure = wallpaper_valid_replies = 0;
    pls_command = pls_poisoned = pls_sent = pls_received = 0;
    preview_pls = legacy_pls = NULL;
    expected_width = 390; expected_height = 844;
    home_mode = wallpaper_calls = state_calls = wallpaper_failure = state_failure = icon_failure_call = 0;
    sb_new_calls = sb_poisoned = wallpaper_transport_error = 0;
    active_sb = state_sb = NULL;
    memset(requested_ids, 0, sizeof(requested_ids));
    assert(!devices && !clients && !services && !afcs && !dictionaries && !handles && !insts && !houses && !sbs && !pls);
    free(output); output = NULL;
    free(diagnostic); diagnostic = NULL;
    output_length = 0;
    node_count = 0;
    connects = opens = reads = seeks = dir_reads = info_calls = 0;
    connection_failure = record_failure = session_failure = service_failure = afc_failure = 0;
    short_read = read_failure = seek_failure = close_failure = open_failure = 0;
    change_open = change_read = change_directory = corrupt_info = info_failure = directory_failure = 0;
    generated_dirs = generated_files = malformed_name = broken_pipe = library_noise = 0;
    service_calls = browse_calls = lookup_calls = vend_calls = icon_calls = app_afc = 0;
    inst_failure = browse_failure = lookup_failure = house_failure = vend_failure = result_failure = 0;
    sb_failure = icon_failure = no_service_port = client_failure = 0;
    catalog_count = 2;
    catalog_variant = lookup_variant = flag_variant = house_variant = 0;
    catalog_id = NULL; catalog_name = "共享 \"Documents\"";
    position = 0;
    add("DCIM", "S_IFDIR", 0);
    add("DCIM/100APPLE", "S_IFDIR", 0);
    add("DCIM/100APPLE/a.JPG", "S_IFREG", 10);
    add("DCIM/100APPLE/z.MOV", "S_IFREG", 8);
}

static char **strings(size_t count)
{
    char **p = calloc(count+1, sizeof(*p));
    assert(p);
    dictionaries++;
    return p;
}
static char *copy(const char *s) { char *p = strdup(s); assert(p); return p; }
static char *number(uint64_t n) { char b[32]; snprintf(b, sizeof(b), "%" PRIu64, n); return copy(b); }

void idevice_set_debug_level(int level) { assert(level == 0); }
void libusbmuxd_set_debug_level(int level) { assert(level == -1); }
idevice_error_t idevice_new_with_options(idevice_t *out, const char *udid, enum idevice_options options)
{
    assert(!strcmp(udid, "SYNTHETIC-ONLY"));
    assert(!strcmp(getenv("USBMUXD_SOCKET_ADDRESS"), "synthetic-inherited-endpoint"));
    selected = options;
    connects++;
    if (library_noise) fprintf(stderr, "SYNTHETIC-ONLY: connection detail must not escape\n");
    if (connection_failure) return IDEVICE_E_NO_DEVICE;
    *out = (idevice_t)(uintptr_t)1;
    devices++;
    return IDEVICE_E_SUCCESS;
}
idevice_error_t idevice_free(idevice_t device)
{ assert(device && devices == 1); devices--; return IDEVICE_E_SUCCESS; }
int usbmuxd_read_pair_record(const char *udid, char **data, uint32_t *size)
{
    assert(!strcmp(udid, "SYNTHETIC-ONLY"));
    if (record_failure == 1) return -1;
    if (record_failure == 2) { *data = copy("invalid"); *size = 7; return 0; }
    plist_t record = plist_new_dict();
    if (record_failure != 3) plist_dict_set_item(record, "HostID", plist_new_string("SYNTHETIC-HOST"));
    assert(plist_to_bin(record, data, size) == PLIST_ERR_SUCCESS);
    plist_free(record);
    return 0;
}
lockdownd_error_t lockdownd_client_new(idevice_t device, lockdownd_client_t *out, const char *label)
{
    assert(device && !strcmp(label, "iosbackup-media"));
    *out = (lockdownd_client_t)(uintptr_t)2;
    clients++;
    return client_failure ? LOCKDOWN_E_RECEIVE_TIMEOUT : LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t lockdownd_start_session(lockdownd_client_t client, const char *host, char **session, int *ssl)
{
    assert(client && !strcmp(host, "SYNTHETIC-HOST") && !session && !ssl);
    if (session_failure == 1) return LOCKDOWN_E_INVALID_HOST_ID;
    if (session_failure == 2) return LOCKDOWN_E_RECEIVE_TIMEOUT;
    return LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t lockdownd_client_free(lockdownd_client_t client)
{ assert(client && clients == 1); clients--; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t lockdownd_start_service(lockdownd_client_t client, const char *name, lockdownd_service_descriptor_t *out)
{
    assert(client && clients == 1 && services == 0);
    assert(!strcmp(name, AFC_SERVICE_NAME) || !strcmp(name, INSTPROXY_SERVICE_NAME) ||
           !strcmp(name, HOUSE_ARREST_SERVICE_NAME) || !strcmp(name, SBSERVICES_SERVICE_NAME));
    if (home_mode) {
        assert(!strcmp(name, SBSERVICES_SERVICE_NAME) && service_calls < 4 && !lookup_calls && !sbs && !pls);
        if (service_calls) assert(state_calls == 1 && icon_calls > 0 && !active_sb && !active_pls);
    }
    service_calls++;
    if (service_calls == 2 && !home_mode) assert(lookup_calls == 1 && !insts);
    *out = calloc(1, sizeof(**out)); assert(*out);
    (*out)->port = no_service_port == service_calls ? 0 : 123;
    services++;
    return service_failure == service_calls ? LOCKDOWN_E_PASSWORD_PROTECTED : LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t lockdownd_service_descriptor_free(lockdownd_service_descriptor_t service)
{ assert(service && services == 1); free(service); services--; return LOCKDOWN_E_SUCCESS; }
static void noise(void)
{
    if (library_noise) fprintf(stderr, "SYNTHETIC-ONLY: app library detail must not escape\n");
}

instproxy_error_t instproxy_client_new(idevice_t device, lockdownd_service_descriptor_t service, instproxy_client_t *out)
{
    assert(device && service && service->port == 123 && clients == 1);
    *out = (instproxy_client_t)(uintptr_t)4; insts++;
    noise();
    return inst_failure ? INSTPROXY_E_CONN_FAILED : INSTPROXY_E_SUCCESS;
}
instproxy_error_t instproxy_client_free(instproxy_client_t client)
{ assert(client && insts == 1); insts--; noise(); return INSTPROXY_E_SUCCESS; }

static plist_t fake_app(const char *id, int shared)
{
    plist_t app = plist_new_dict();
    plist_dict_set_item(app, "CFBundleIdentifier", plist_new_string(id));
    plist_dict_set_item(app, catalog_variant == 1 ? "CFBundleName" : "CFBundleDisplayName", plist_new_string(catalog_name));
    plist_t flag = NULL;
    switch (flag_variant) {
    case 1: flag = plist_new_uint(shared ? 1 : 0); break;
    case 2: flag = plist_new_bool(0); break;
    case 3: flag = plist_new_uint(0); break;
    case 4: flag = plist_new_uint(2); break;
    case 5: flag = plist_new_string("true"); break;
    case 6: break;
    default: flag = plist_new_bool(shared); break;
    }
    if (flag) plist_dict_set_item(app, "UIFileSharingEnabled", flag);
    if (catalog_variant == 4) plist_dict_remove_item(app, "CFBundleIdentifier");
    if (catalog_variant == 5) plist_dict_remove_item(app, "CFBundleDisplayName");
    if (catalog_variant == 6) plist_dict_set_item(app, "CFBundleDisplayName", plist_new_uint(1));
    if (catalog_variant == 7) plist_dict_set_item(app, "CFBundleIdentifier", plist_new_uint(1));
    return app;
}
static void check_options(plist_t options)
{
    assert(plist_get_node_type(options) == PLIST_DICT);
    plist_t attrs = plist_dict_get_item(options, "ReturnAttributes");
    assert(plist_get_node_type(attrs) == PLIST_ARRAY && plist_array_get_size(attrs) == 4);
}
instproxy_error_t instproxy_browse(instproxy_client_t client, plist_t options, plist_t *out)
{
    assert(client && insts == 1); check_options(options); browse_calls++; noise();
    *out = catalog_variant == 3 ? plist_new_dict() : plist_new_array();
    if (catalog_variant != 3) {
        /* Always include a nonsharing app; it must never appear in output. */
        plist_array_append_item(*out, fake_app("org.example.Private", 0));
        for (int i = 0; i < catalog_count; i++) {
            char id[64]; snprintf(id, sizeof(id), "org.example.Shared%d", catalog_variant == 2 ? 0 : i);
            plist_array_append_item(*out, fake_app(catalog_id ? catalog_id : id, 1));
        }
    }
    return browse_failure ? INSTPROXY_E_OP_FAILED : INSTPROXY_E_SUCCESS;
}
instproxy_error_t instproxy_lookup(instproxy_client_t client, const char **ids, plist_t options, plist_t *out)
{
    assert(client && insts == 1 && ids && ids[0] && !ids[1] && valid_app_id(ids[0]));
    check_options(options); lookup_calls++; noise();
    *out = lookup_variant == 3 ? plist_new_array() : plist_new_dict();
    if (lookup_variant != 3 && lookup_variant != 4) {
        plist_t app = fake_app(lookup_variant == 1 ? "org.example.Other" : shared_id, 1);
        plist_dict_set_item(*out, lookup_variant == 2 ? "org.example.Other" : shared_id, app);
    }
    return lookup_failure ? INSTPROXY_E_OP_FAILED : INSTPROXY_E_SUCCESS;
}
house_arrest_error_t house_arrest_client_new(idevice_t device, lockdownd_service_descriptor_t service, house_arrest_client_t *out)
{
    assert(device && service && service->port == 123 && lookup_calls == 1);
    *out = (house_arrest_client_t)(uintptr_t)5; houses++; noise();
    return house_failure ? HOUSE_ARREST_E_CONN_FAILED : HOUSE_ARREST_E_SUCCESS;
}
house_arrest_error_t house_arrest_client_free(house_arrest_client_t client)
{ assert(client && houses == 1 && !afcs && !handles); houses--; noise(); return HOUSE_ARREST_E_SUCCESS; }
house_arrest_error_t house_arrest_send_command(house_arrest_client_t client, const char *command, const char *id)
{
    assert(client && houses == 1 && !strcmp(command, "VendDocuments") && !strcmp(id, shared_id));
    vend_calls++; noise();
    return vend_failure ? HOUSE_ARREST_E_CONN_FAILED : HOUSE_ARREST_E_SUCCESS;
}
house_arrest_error_t house_arrest_get_result(house_arrest_client_t client, plist_t *out)
{
    assert(client && vend_calls == 1); noise();
    if (house_variant == 5) *out = plist_new_array();
    else if (house_variant != 6) {
        *out = plist_new_dict();
        if (house_variant != 3)
            plist_dict_set_item(*out, "Status", house_variant == 4 ? plist_new_uint(1) :
                                plist_new_string(house_variant == 2 ? "Pending" : "Complete"));
        if (house_variant == 1) plist_dict_set_item(*out, "Error", plist_new_string(""));
    }
    return result_failure ? HOUSE_ARREST_E_PLIST_ERROR : HOUSE_ARREST_E_SUCCESS;
}
afc_error_t afc_client_new_from_house_arrest_client(house_arrest_client_t client, afc_client_t *out)
{
    assert(client && houses == 1 && vend_calls == 1 && !house_variant && !result_failure);
    *out = (afc_client_t)(uintptr_t)3; afcs++; app_afc = 1;
    return afc_failure ? AFC_E_MUX_ERROR : AFC_E_SUCCESS;
}
sbservices_error_t sbservices_client_new(idevice_t device, lockdownd_service_descriptor_t service, sbservices_client_t *out)
{
    assert(device && service && service->port == 123 && lookup_calls == (home_mode ? 0 : 1));
    assert(!sbs && !active_sb);
    *out = (sbservices_client_t)(uintptr_t)(6 + ++sb_new_calls);
    active_sb = *out; sb_poisoned = 0; sbs++; noise();
    return sb_failure == sb_new_calls ? SBSERVICES_E_CONN_FAILED : SBSERVICES_E_SUCCESS;
}
sbservices_error_t sbservices_client_free(sbservices_client_t client)
{
    assert(client && client == active_sb && sbs == 1);
    active_sb = NULL; sbs--; noise(); return SBSERVICES_E_SUCCESS;
}
sbservices_error_t sbservices_get_icon_pngdata(sbservices_client_t client, const char *id, char **data, uint64_t *size)
{
    assert(client && client == active_sb && !sb_poisoned && sbs == 1 &&
           (home_mode ? valid_app_id(id) : !strcmp(id, shared_id)));
    if (home_mode) {
        assert(icon_calls < HOME_ICONS && !wallpaper_calls && state_calls == 1 && client == state_sb);
        strcpy(requested_ids[icon_calls], id);
        for (int i = 0; i < icon_calls; i++) assert(strcmp(requested_ids[i], id));
    }
    icon_calls++; noise();
    int failure = !icon_failure_call || icon_calls == icon_failure_call ? icon_failure : 0;
    *size = failure == 4 ? MAX_ICON_BYTES + 1 : failure == 5 ? MAX_ICON_BYTES : sizeof(png_fixture);
    *data = calloc((size_t)*size, 1); assert(*data);
    memcpy(*data, png_fixture, sizeof(png_fixture));
    if (failure == 2) (*data)[0] = 'X';
    if (failure == 3) *size = 7;
    if (failure == 6) { free(*data); *data = NULL; }
    if (home_mode && *data) track_buffer(*data);
    if (failure == 1) sb_poisoned = 1;
    return failure == 1 ? SBSERVICES_E_UNKNOWN_ERROR : SBSERVICES_E_SUCCESS;
}

property_list_service_error_t property_list_service_client_new(idevice_t device,
    lockdownd_service_descriptor_t service, property_list_service_client_t *out)
{
    assert(home_mode && device && service && service->port == 123 && !sbs && !active_sb && !pls && !tracked_reply);
    assert(state_calls == 1 && icon_calls > 0);
    pls_new_calls++;
    if (pls_null_client == pls_new_calls) return PROPERTY_LIST_SERVICE_E_SUCCESS;
    *out = (property_list_service_client_t)(uintptr_t)(100 + service_calls);
    active_pls = *out; pls++;
    pls_command = pls_poisoned = pls_sent = pls_received = 0;
    noise();
    if (pls_failure == pls_new_calls) { pls_poisoned = 1; return PROPERTY_LIST_SERVICE_E_SSL_ERROR; }
    return PROPERTY_LIST_SERVICE_E_SUCCESS;
}
property_list_service_error_t property_list_service_client_free(property_list_service_client_t client)
{
    assert(client == active_pls && pls == 1);
    active_pls = NULL; pls--; noise(); return PROPERTY_LIST_SERVICE_E_SUCCESS;
}
property_list_service_error_t property_list_service_send_binary_plist(property_list_service_client_t client, plist_t request)
{
    assert(client == active_pls && pls == 1 && !pls_poisoned && !pls_sent && !pls_received && !sbs);
    assert(plist_get_node_type(request) == PLIST_DICT);
    const char *command = plist_text(plist_dict_get_item(request, "command"));
    assert(command);
    if (!strcmp(command, "getWallpaperPreviewImage")) {
        assert(service_calls == 2 && !preview_calls && !wallpaper_calls && !metrics_calls);
        assert(plist_dict_get_size(request) == 2);
        assert(!plist_string_val_compare(plist_dict_get_item(request, "wallpaperName"), "homescreen"));
        preview_calls++; preview_pls = client; pls_command = 1;
    } else if (!strcmp(command, "getHomeScreenWallpaperPNGData")) {
        assert(service_calls == 3 && !wallpaper_valid_replies && !wallpaper_calls && !metrics_calls);
        assert(client != preview_pls && plist_dict_get_size(request) == 1);
        wallpaper_calls++; legacy_pls = client; pls_command = 2;
    } else {
        assert(!strcmp(command, "getHomeScreenIconMetrics") && !metrics_calls);
        assert(service_calls >= 3 && client != preview_pls && client != legacy_pls);
        assert(plist_dict_get_size(request) == 1);
        metrics_calls++; pls_command = 3;
    }
    pls_sent = 1; noise();
    if (pls_send_failure == pls_new_calls) { pls_poisoned = 1; return PROPERTY_LIST_SERVICE_E_SSL_ERROR; }
    return PROPERTY_LIST_SERVICE_E_SUCCESS;
}
static plist_t wallpaper_reply(int failure)
{
    if (failure == 13) return NULL;
    if (failure == 8) return plist_new_array();
    plist_t reply = plist_new_dict();
    if (failure == 6) return reply;
    uint64_t size = failure == 4 ? HOME_WALLPAPER_BYTES + 1 :
                    failure == 5 ? HOME_WALLPAPER_BYTES : sizeof(png_fixture);
    char *data = calloc((size_t)size, 1); assert(data);
    memcpy(data, png_fixture, sizeof(png_fixture));
    if (failure == 2) data[0] = 'X';
    if (failure == 3) size = 7;
    plist_dict_set_item(reply, "pngData", failure == 9 ? plist_new_string("not DATA") : plist_new_data(data, size));
    free(data);
    if (failure >= 10 && failure <= 12)
        plist_dict_set_item(reply, failure == 11 ? "error" : "Error",
                            plist_new_string(failure == 12 ? "PasswordProtected" : "UnsupportedCommand"));
    return reply;
}
property_list_service_error_t property_list_service_receive_plist_with_timeout(
    property_list_service_client_t client, plist_t *reply, unsigned int timeout)
{
    assert(client == active_pls && pls == 1 && !pls_poisoned && pls_sent && !pls_received && !*reply);
    assert(timeout == 3000 && !tracked_reply);
    pls_received = 1; noise();
    int failure = pls_command == 1 ? preview_failure : pls_command == 2 ? wallpaper_failure : metrics_failure;
    *reply = pls_command == 3 ? plist_copy(metrics_fixture) : wallpaper_reply(failure);
    tracked_reply = *reply;
    if (failure == 1 || failure == 7 || pls_receive_failure == pls_new_calls) {
        pls_poisoned = 1;
        if (pls_command == 2 && failure == 7) wallpaper_transport_error = -4;
        return failure == 7 ? PROPERTY_LIST_SERVICE_E_SSL_ERROR : PROPERTY_LIST_SERVICE_E_RECEIVE_TIMEOUT;
    }
    if (pls_command != 3 && (!failure || failure == 5)) wallpaper_valid_replies++;
    return PROPERTY_LIST_SERVICE_E_SUCCESS;
}

sbservices_error_t sbservices_get_icon_state(sbservices_client_t client, plist_t *state, const char *format)
{
    assert(home_mode && client == active_sb && !sb_poisoned && sbs == 1 &&
           !wallpaper_calls && !state_calls && !icon_calls && sb_new_calls == 1);
    assert(format && !strcmp(format, "1") && !tracked_state);
    state_sb = client;
    state_calls++; noise();
    if (state_failure != 2) { *state = plist_copy(home_fixture); assert(*state); tracked_state = *state; }
    return state_failure == 1 ? SBSERVICES_E_PLIST_ERROR : SBSERVICES_E_SUCCESS;
}

afc_error_t afc_client_new(idevice_t device, lockdownd_service_descriptor_t service, afc_client_t *out)
{
    assert(device && service && service->port == 123);
    if (afc_failure) return AFC_E_MUX_ERROR;
    *out = (afc_client_t)(uintptr_t)3; afcs++;
    return AFC_E_SUCCESS;
}
afc_error_t afc_client_free(afc_client_t client)
{ assert(client && afcs == 1 && !handles); afcs--; return AFC_E_SUCCESS; }
afc_error_t afc_dictionary_free(char **dict)
{
    assert(dict && dictionaries > 0);
    for (size_t i = 0; dict[i]; i++) free(dict[i]);
    free(dict); dictionaries--;
    return AFC_E_SUCCESS;
}
afc_error_t afc_get_file_info(afc_client_t client, const char *path, char ***out)
{
    assert(client && (app_afc ? documents_path(path) : valid_path(path, 1)));
    info_calls++;
    if (library_noise) fprintf(stderr, "SYNTHETIC-ONLY: unconditional AFC detail must not escape\n");
    struct fake_node generated;
    const struct fake_node *node = NULL;
    for (size_t i = 0; i < node_count; i++) if (!strcmp(path, nodes[i].path)) node = &nodes[i];
    if (generated_dirs && !strncmp(path, "DCIM/d", 6) && !strchr(path+5, '/')) {
        generated = (struct fake_node){path, "S_IFDIR", 0, timestamp}; node = &generated;
    }
    if (generated_files && (!strncmp(path, "DCIM/f", 6) || !strncmp(path, "Documents/f", 11))) {
        generated = (struct fake_node){path, "S_IFREG", 0, timestamp}; node = &generated;
    }
    if (!node) return AFC_E_OBJECT_NOT_FOUND;
    char **d = strings(6);
    d[0] = copy("st_ifmt"); d[1] = copy(node->kind);
    d[2] = copy("st_size"); d[3] = number(node->size);
    d[4] = copy("st_mtime"); d[5] = number(node->mtime);
    if (corrupt_info) { free(d[3]); d[3] = copy("18446744073709551616"); }
    *out = d;
    return info_failure ? AFC_E_READ_ERROR : AFC_E_SUCCESS;
}
afc_error_t afc_read_directory(afc_client_t client, const char *path, char ***out)
{
    assert(client && (app_afc ? documents_path(path) : valid_path(path, 1)));
    dir_reads++;
    if (generated_dirs || generated_files) {
        size_t count = (!strcmp(path, "DCIM") || !strcmp(path, "Documents")) ?
                       (size_t)(generated_dirs + generated_files) : 0;
        *out = strings(count);
        for (size_t i = 0; i < count; i++) {
            char name[32];
            snprintf(name, sizeof(name), generated_dirs ? "d%06zu" : "f%06zu.jpg", count-i);
            (*out)[i] = copy(name);
        }
        return AFC_E_SUCCESS;
    }
    if (malformed_name) {
        *out = strings(1);
        static const char *const bad[] = { NULL, "a/b.JPG", "bad\\x.JPG", "bad\n.JPG", "", "\xc0\xaf.jpg" };
        (*out)[0] = copy(bad[malformed_name]);
        return AFC_E_SUCCESS;
    }
    *out = strings(node_count+2);
    size_t n = 0, len = strlen(path);
    (*out)[n++] = copy("."); (*out)[n++] = copy("..");
    /* Deliberately unsorted. */
    for (size_t i = node_count; i > 0; i--) {
        const char *p = nodes[i-1].path;
        if (!strncmp(p, path, len) && p[len] == '/' && !strchr(p+len+1, '/'))
            (*out)[n++] = copy(p+len+1);
    }
    if (change_directory) nodes[0].mtime++;
    return directory_failure ? AFC_E_READ_ERROR : AFC_E_SUCCESS;
}
afc_error_t afc_file_open(afc_client_t client, const char *path, afc_file_mode_t mode, uint64_t *handle)
{
    assert(client && !strcmp(path, nodes[2].path) && mode == AFC_FOPEN_RDONLY);
    assert(app_afc ? documents_path(path) : valid_path(path, 0));
    opens++;
    if (open_failure) return AFC_E_OBJECT_NOT_FOUND;
    *handle = UINT64_C(0x100000001); handles++;
    if (change_open == 1) nodes[2].mtime++;
    if (change_open == 2) nodes[2].kind = "S_IFLNK";
    if (change_open == 3) nodes[1].kind = "S_IFLNK";
    return AFC_E_SUCCESS;
}
afc_error_t afc_file_close(afc_client_t client, uint64_t handle)
{
    assert(client && handle == UINT64_C(0x100000001) && handles == 1); handles--;
    return close_failure ? AFC_E_READ_ERROR : AFC_E_SUCCESS;
}
afc_error_t afc_file_seek(afc_client_t client, uint64_t handle, int64_t offset, int whence)
{
    assert(client && handle == UINT64_C(0x100000001) && offset >= 0 && whence == SEEK_SET);
    seeks++; position = (uint64_t)offset;
    return seek_failure ? AFC_E_READ_ERROR : AFC_E_SUCCESS;
}
afc_error_t afc_file_read(afc_client_t client, uint64_t handle, char *data, uint32_t length, uint32_t *received)
{
    assert(client && handle == UINT64_C(0x100000001) && length);
    reads++;
    *received = short_read ? length - 1 : length;
    for (uint32_t i = 0; i < *received; i++) data[i] = (char)((position+i) & 255);
    position += *received;
    if (change_read) nodes[2].size++;
    return read_failure ? AFC_E_READ_ERROR : AFC_E_SUCCESS;
}

static char *slurp(FILE *file, size_t *length)
{
    assert(fflush(file) == 0 && fseek(file, 0, SEEK_END) == 0);
    long size = ftell(file); assert(size >= 0);
    rewind(file);
    char *data = calloc((size_t)size + 1, 1); assert(data);
    assert(fread(data, 1, (size_t)size, file) == (size_t)size);
    *length = (size_t)size;
    return data;
}

static size_t descriptor_count(void)
{
    DIR *dir = opendir("/proc/self/fd"); assert(dir);
    size_t count = 0;
    while (readdir(dir)) count++;
    assert(closedir(dir) == 0);
    return count;
}

static int invoke(int argc, char **argv)
{
    size_t original_fds = descriptor_count();
    FILE *out = tmpfile(), *err = tmpfile(); assert(out && err);
    assert(fflush(stdout) == 0 && fflush(stderr) == 0);
    int saved_out = dup(STDOUT_FILENO), saved_err = dup(STDERR_FILENO);
    assert(saved_out >= 0 && saved_err >= 0);
    assert(dup2(fileno(out), STDOUT_FILENO) >= 0 && dup2(fileno(err), STDERR_FILENO) >= 0);
    if (broken_pipe) {
        int p[2]; assert(pipe(p) == 0); close(p[0]);
        assert(dup2(p[1], STDOUT_FILENO) >= 0); close(p[1]);
    }
    int rc = media_main(argc, argv);
    fflush(stdout); fflush(stderr);
    assert(dup2(saved_out, STDOUT_FILENO) >= 0 && dup2(saved_err, STDERR_FILENO) >= 0);
    close(saved_out); close(saved_err);
    clearerr(stdout); clearerr(stderr);
    output = slurp(out, &output_length);
    size_t err_length;
    diagnostic = slurp(err, &err_length);
    fclose(out); fclose(err);
    assert(descriptor_count() == original_fds);
    assert(!devices && !clients && !services && !afcs && !dictionaries && !handles && !insts && !houses && !sbs && !pls);
    assert(!strcmp(getenv("USBMUXD_SOCKET_ADDRESS"), "synthetic-inherited-endpoint"));
    static const char *const errors[] = { "", "", "invalid_request", "connection_failed", "trust_required",
                                         "read_failed", "changed", "limit_exceeded", "not_found" };
    if (rc == 0) assert(err_length == 0);
    else {
        assert(rc >= 2 && rc <= 8);
        char expected[80]; snprintf(expected, sizeof(expected), "{\"code\":\"%s\"}\n", errors[rc]);
        assert(!strcmp(diagnostic, expected));
    }
    assert(!tracked_count && !tracked_state && !tracked_reply);
    if (home_mode) assert(!browse_calls && !lookup_calls && !vend_calls && !app_afc &&
                          !opens && !info_calls && !dir_reads && !reads);
    cases++;
    return rc;
}

static int call(const char *operation, const char *path, const char *offset, const char *length, int network)
{
    char *argv[10] = {"idevicemedia", "-u", "SYNTHETIC-ONLY"};
    int argc = 3;
    if (network) argv[argc++] = "-n";
    argv[argc++] = (char *)operation;
    if (path) argv[argc++] = (char *)path;
    if (offset) argv[argc++] = (char *)offset;
    if (length) argv[argc++] = (char *)length;
    return invoke(argc, argv);
}
static int stat_call(const char *path) { return call("stat", path, NULL, NULL, 0); }
static int read_call(const char *offset, const char *length)
{ return call("read", "DCIM/100APPLE/a.JPG", offset, length, 0); }
static int list_call(void) { return call("list", NULL, NULL, NULL, 0); }

static plist_t header(void)
{
    char *newline = memchr(output, '\n', output_length); assert(newline);
    plist_t node = NULL;
    plist_err_t error = plist_from_json(output, (uint32_t)(newline-output), &node);
    if (error != PLIST_ERR_SUCCESS || !node)
        fprintf(stderr, "JSON parse failed at CLI case %u, code %d, bytes %zu: %.1024s\n",
                cases, error, output_length, output);
    assert(error == PLIST_ERR_SUCCESS && node);
    return node;
}
static uint64_t integer(plist_t node, const char *key)
{
    plist_t p = plist_dict_get_item(node, key); assert(p && plist_get_node_type(p) == PLIST_INT);
    uint64_t n; plist_get_uint_val(p, &n); return n;
}
static void text(plist_t node, const char *key, const char *expected)
{
    char *value = NULL; plist_get_string_val(plist_dict_get_item(node, key), &value);
    assert(value && !strcmp(value, expected)); free(value);
}

static void paths_and_arguments(void)
{
    static const char *const bad[] = { "", "/DCIM/a.JPG", "DCIM", "DCIM/", "dcim/a.JPG", "DCIMevil/a.JPG",
        "DCIM//a.JPG", "DCIM/./a.JPG", "DCIM/../a.JPG", "DCIM/x/../../a.JPG", "DCIM/a.JPG/",
        "DCIM\\a.JPG", "DCIM/a\n.JPG", "DCIM/a\t.JPG", "DCIM/a\x7f.JPG", "DCIM/a\xc2\x85.JPG",
        "DCIM/\xc0\xaf.JPG", "DCIM/\xed\xa0\x80.JPG", "DCIM/\xf4\x90\x80\x80.JPG", "DCIM/a.txt" };
    for (size_t i = 0; i < sizeof(bad)/sizeof(bad[0]); i++) {
        reset(); assert(stat_call(bad[i]) == INVALID && !connects && !output_length);
    }
    struct request r;
    char large[MAX_PATH_BYTES+2];
    memset(large, 'a', sizeof(large)); memcpy(large, "DCIM/", 5);
    memcpy(large+MAX_PATH_BYTES-4, ".JPG", 5);
    assert(valid_path(large, 0));
    char *valid[] = {"idevicemedia", "-u", "SYNTHETIC-ONLY", "stat", large};
    assert(parse_request(5, valid, &r) == 0);
    memcpy(large+MAX_PATH_BYTES-3, ".JPG", 5);
    reset(); assert(stat_call(large) == INVALID && !connects);
    static const char *const invalid_numbers[] = {"-1", "+1", " 1", "1 ", "1x", "", "18446744073709551616"};
    for (size_t i = 0; i < sizeof(invalid_numbers)/sizeof(invalid_numbers[0]); i++) {
        reset(); assert(read_call(invalid_numbers[i], "0") == INVALID && !connects);
        reset(); assert(read_call("0", invalid_numbers[i]) == INVALID && !connects);
    }
    reset(); assert(read_call("9223372036854775808", "0") == INVALID && !connects);
    reset(); assert(read_call("1", "18446744073709551615") == INVALID && !connects);
    reset(); assert(call("list", "DCIM", NULL, NULL, 0) == INVALID && !connects);
    reset(); assert(call("read", "DCIM/a.JPG", NULL, NULL, 0) == INVALID && !connects);
    reset(); assert(call("delete", "DCIM/a.JPG", NULL, NULL, 0) == INVALID && !connects);
    reset(); char *missing[] = {"idevicemedia", "-u", "SYNTHETIC-ONLY", "-n"};
    assert(invoke(4, missing) == INVALID && !connects);
    reset(); char *network_first[] = {"idevicemedia", "-n", "-u", "SYNTHETIC-ONLY", "list"};
    assert(invoke(5, network_first) == OK && connects == 1 && selected == IDEVICE_LOOKUP_NETWORK);
    static char *invalid[][8] = {
        {"idevicemedia", "-u", "SYNTHETIC-ONLY", "-u", "SYNTHETIC-ONLY", "list"},
        {"idevicemedia", "-n", "-u", "SYNTHETIC-ONLY", "-n", "list"},
        {"idevicemedia", "-n", "-n", "-u", "SYNTHETIC-ONLY", "list"},
        {"idevicemedia", "-x", "-u", "SYNTHETIC-ONLY", "list"},
        {"idevicemedia", "-u", "-n", "list"},
        {"idevicemedia", "-n", "list"},
        {"idevicemedia", "-n", "-u"},
        {"idevicemedia", "-u", "SYNTHETIC-ONLY", "list", "-n"},
        {"idevicemedia", "-u", "SYNTHETIC-ONLY", "--", "list"}
    };
    for (size_t i = 0; i < sizeof(invalid)/sizeof(invalid[0]); i++) {
        int argc = 0;
        while (invalid[i][argc]) argc++;
        reset(); assert(invoke(argc, invalid[i]) == INVALID && !connects && !output_length);
    }
    reset(); char *extra[] = {"idevicemedia", "-u", "SYNTHETIC-ONLY", "-n", "-n", "list"};
    assert(invoke(6, extra) == INVALID && !connects);
    reset(); char *empty[] = {"idevicemedia", "-u", "", "list"};
    assert(invoke(4, empty) == INVALID && !connects);
}

static void normal_and_json(void)
{
    reset(); assert(stat_call("DCIM/100APPLE/a.JPG") == OK && selected == IDEVICE_LOOKUP_USBMUX && !opens);
    plist_t p = header(); assert(integer(p, "size") == 10); text(p, "modified_ns", "1700000000123456789"); plist_free(p);
    reset(); nodes[2].size = UINT64_MAX;
    assert(call("stat", "DCIM/100APPLE/a.JPG", NULL, NULL, 1) == OK && selected == IDEVICE_LOOKUP_NETWORK);
    /* This cached libplist's JSON parser saturates values above INT64_MAX.
     * Check the serialized uint64 token exactly instead of that parser. */
    assert(!strcmp(output, "{\"size\":18446744073709551615,\"modified_ns\":\"1700000000123456789\"}\n"));
    reset(); assert(read_call("0", "10") == OK && opens == 1 && seeks == 1 && reads == 1);
    p = header(); assert(integer(p, "length") == 10); plist_free(p);
    size_t start = (size_t)(strchr(output, '\n') - output) + 1;
    assert(output_length == start+10);
    for (size_t i = 0; i < 10; i++) assert((unsigned char)output[start+i] == i);
    reset(); assert(read_call("2", "4") == OK && position == 6);
    start = (size_t)(strchr(output, '\n') - output) + 1;
    assert(output_length == start+4 && output[start] == 2 && output[start+3] == 5);
    reset(); assert(read_call("10", "0") == OK && !opens && !seeks && !reads);
    p = header(); assert(integer(p, "length") == 0); plist_free(p);
    reset(); nodes[2].size = UINT64_C(4294967310);
    assert(read_call("4294967297", "3") == OK && position == UINT64_C(4294967300));
    reset(); nodes[2].size = (uint64_t)INT64_MAX;
    assert(read_call("9223372036854775806", "1") == OK && position == (uint64_t)INT64_MAX);
    reset(); nodes[2].size = 131073; assert(read_call("0", "131073") == OK && reads == 3);
    reset(); add("DCIM/100APPLE/album", "S_IFDIR", 0);
    add("DCIM/100APPLE/album/q\"<>&.HEIC", "S_IFREG", 123);
    add("DCIM/100APPLE/album/中文.PNG", "S_IFREG", 12);
    add("DCIM/100APPLE/ignored.txt", "S_IFREG", 1);
    add("DCIM/100APPLE/link.JPG", "S_IFLNK", 1);
    add("DCIM/100APPLE/socket.JPG", "S_IFSOCK", 1);
    add("DCIM/linkdir", "S_IFLNK", 1);
    assert(list_call() == OK && !opens && dir_reads == 3);
    assert(strstr(output, "q\\\"<>&.HEIC"));
    assert((size_t)(strchr(output, '\n')-output)+1 == output_length);
    p = header(); plist_t items = plist_dict_get_item(p, "items"); assert(plist_array_get_size(items) == 4);
    text(plist_array_get_item(items, 0), "path", "DCIM/100APPLE/a.JPG");
    text(plist_array_get_item(items, 1), "name", "q\"<>&.HEIC");
    text(plist_array_get_item(items, 1), "modified", "2023-11-14T22:13:20.123456789Z");
    text(plist_array_get_item(items, 1), "media", "photos");
    text(plist_array_get_item(items, 3), "media", "videos"); plist_free(p);
    static const char *const formats[] = {"DCIM/a.JPG", "DCIM/a.jpeg", "DCIM/a.PNG", "DCIM/a.GIF", "DCIM/a.WeBp",
        "DCIM/a.HEIC", "DCIM/a.heif", "DCIM/a.MOV", "DCIM/a.mp4", "DCIM/a.M4V"};
    for (size_t i = 0; i < sizeof(formats)/sizeof(formats[0]); i++) assert(media_type(formats[i]));
    reset(); node_count = 1; assert(list_call() == OK); p = header();
    assert(plist_array_get_size(plist_dict_get_item(p, "items")) == 0); plist_free(p);
}

static void list_stat_nanoseconds(void)
{
    const struct { uint64_t mtime; const char *modified; } samples[] = {
        {timestamp, "2023-11-14T22:13:20.123456789Z"},
        {UINT64_C(1700000000000000000), "2023-11-14T22:13:20.000000000Z"},
        {UINT64_C(1700000000000000001), "2023-11-14T22:13:20.000000001Z"},
        {UINT64_C(1700000000999999999), "2023-11-14T22:13:20.999999999Z"}
    };
    for (size_t i = 0; i < sizeof(samples)/sizeof(samples[0]); i++) {
        reset(); nodes[2].mtime = samples[i].mtime;
        assert(list_call() == OK);
        plist_t p = header();
        plist_t item = plist_array_get_item(plist_dict_get_item(p, "items"), 0);
        text(item, "path", "DCIM/100APPLE/a.JPG");
        text(item, "modified", samples[i].modified);
        uint64_t size = integer(item, "size");
        char *modified = NULL;
        plist_get_string_val(plist_dict_get_item(item, "modified"), &modified);
        assert(modified && strlen(modified) == 30);
        /* The checked UTC date is epoch second 1700000000. Preserve all nine
         * fractional digits from list when comparing with stat's decimal ns. */
        char ns[21];
        assert(snprintf(ns, sizeof(ns), "1700000000%.9s", modified + 20) == 19);
        free(modified); plist_free(p);
        reset(); nodes[2].mtime = samples[i].mtime;
        assert(stat_call("DCIM/100APPLE/a.JPG") == OK);
        p = header(); assert(integer(p, "size") == size);
        text(p, "modified_ns", ns); plist_free(p);
    }
}

static void failures_and_limits(void)
{
    reset(); connection_failure = 1; assert(list_call() == CONNECTION);
    for (int i = 1; i <= 3; i++) { reset(); record_failure = i; assert(list_call() == TRUST && !info_calls); }
    reset(); session_failure = 1; assert(list_call() == TRUST);
    reset(); session_failure = 2; assert(list_call() == CONNECTION);
    reset(); service_failure = 1; assert(list_call() == TRUST);
    reset(); afc_failure = 1; assert(list_call() == CONNECTION);
    reset(); assert(stat_call("DCIM/missing.JPG") == NOT_FOUND);
    for (int i = 0; i < 3; i++) {
        reset(); nodes[i].kind = "S_IFLNK";
        assert(stat_call("DCIM/100APPLE/a.JPG") == NOT_FOUND && !opens);
    }
    reset(); nodes[2].kind = "S_IFDIR"; assert(stat_call("DCIM/100APPLE/a.JPG") == NOT_FOUND);
    reset(); nodes[2].kind = "S_IFIFO"; assert(read_call("0", "1") == NOT_FOUND && !opens);
    reset(); assert(read_call("11", "0") == INVALID && !opens);
    reset(); assert(read_call("9", "2") == INVALID && !opens);
    reset(); open_failure = 1; assert(read_call("0", "1") == NOT_FOUND);
    for (int i = 1; i <= 3; i++) {
        reset(); change_open = i; assert(read_call("0", "2") == CHANGED && !reads && !output_length);
    }
    reset(); change_read = 1; assert(read_call("0", "2") == CHANGED);
    reset(); seek_failure = 1; assert(read_call("0", "2") == READ_ERROR && !reads && !output_length);
    reset(); close_failure = 1; assert(read_call("0", "2") == READ_ERROR);
    reset(); short_read = 1; assert(read_call("0", "2") == READ_ERROR);
    reset(); short_read = 1; assert(read_call("0", "1") == READ_ERROR);
    reset(); read_failure = 1; assert(read_call("0", "2") == READ_ERROR);
    reset(); corrupt_info = 1; assert(stat_call("DCIM/100APPLE/a.JPG") == READ_ERROR);
    reset(); info_failure = 1; assert(list_call() == READ_ERROR);
    reset(); directory_failure = 1; assert(list_call() == READ_ERROR && !output_length);
    reset(); change_directory = 1; assert(list_call() == CHANGED && !output_length);
    for (int i = 1; i <= 5; i++) { reset(); malformed_name = i; assert(list_call() == READ_ERROR && !output_length); }
    reset(); add("DCIM/100APPLE/sub", "S_IFDIR", 0); add("DCIM/100APPLE/sub/third", "S_IFDIR", 0);
    assert(list_call() == LIMIT && !output_length && dir_reads == 3);
    reset(); generated_dirs = MAX_DIRS - 1; assert(list_call() == OK && dir_reads == MAX_DIRS);
    reset(); generated_dirs = MAX_DIRS; assert(list_call() == LIMIT && !output_length && dir_reads == MAX_DIRS);
    reset(); generated_files = MAX_ENTRIES; assert(list_call() == OK);
    plist_t p = header(); assert(plist_array_get_size(plist_dict_get_item(p, "items")) == MAX_ENTRIES); plist_free(p);
    reset(); generated_files = MAX_ENTRIES+1; assert(list_call() == LIMIT && !output_length);
    reset(); broken_pipe = 1; assert(read_call("0", "1") == READ_ERROR && !reads);
    reset(); broken_pipe = 1; assert(list_call() == READ_ERROR);
    reset(); library_noise = 1; assert(list_call() == OK);
    reset(); library_noise = info_failure = 1; assert(list_call() == READ_ERROR);
    reset(); library_noise = connection_failure = 1; assert(list_call() == CONNECTION);
}

static int app_call(const char *operation, const char *id, const char *path,
                    const char *offset, const char *length)
{
    char *argv[10] = {"idevicemedia", "-u", "SYNTHETIC-ONLY", (char *)operation};
    int argc = 4;
    if (id) argv[argc++] = (char *)id;
    if (path) argv[argc++] = (char *)path;
    if (offset) argv[argc++] = (char *)offset;
    if (length) argv[argc++] = (char *)length;
    return invoke(argc, argv);
}
static int apps_call(void) { return app_call("apps", NULL, NULL, NULL, NULL); }
static int documents_call(const char *op, const char *path)
{ return app_call(op, shared_id, path, NULL, NULL); }
static int app_read_call(const char *offset, const char *length)
{ return app_call("app-read", shared_id, "folder/a.bin", offset, length); }
static int icon_call(void) { return app_call("app-icon", shared_id, NULL, NULL, NULL); }
static void reset_documents(void)
{
    reset(); node_count = 0;
    add("Documents", "S_IFDIR", 0);
    add("Documents/folder", "S_IFDIR", 0);
    add("Documents/folder/a.bin", "S_IFREG", 10);
    add("Documents/plain", "S_IFREG", 8);
}

static void dcim_directories(void)
{
    reset(); add("DCIM/143APPLE", "S_IFDIR", 0);
    add("DCIM/100APPLE/empty", "S_IFDIR", 0);
    add("DCIM/link", "S_IFLNK", 0);
    assert(list_call() == OK);
    plist_t p = header(), dirs = plist_dict_get_item(p, "directories");
    assert(plist_array_get_size(dirs) == 3);
    text(plist_array_get_item(dirs, 0), "path", "DCIM/100APPLE");
    text(plist_array_get_item(dirs, 1), "path", "DCIM/100APPLE/empty");
    text(plist_array_get_item(dirs, 2), "path", "DCIM/143APPLE");
    text(plist_array_get_item(dirs, 2), "name", "143APPLE");
    assert(plist_array_get_size(plist_dict_get_item(p, "items")) == 2); plist_free(p);
    reset(); node_count = 1; assert(list_call() == OK); p = header();
    assert(plist_array_get_size(plist_dict_get_item(p, "directories")) == 0); plist_free(p);
    reset(); generated_dirs = MAX_DIRS - 1; assert(list_call() == OK); p = header();
    dirs = plist_dict_get_item(p, "directories");
    assert(plist_array_get_size(dirs) == MAX_DIRS - 1);
    text(plist_array_get_item(dirs, 0), "path", "DCIM/d000001");
    text(plist_array_get_item(dirs, MAX_DIRS - 2), "path", "DCIM/d001023"); plist_free(p);
    reset(); add("DCIM/100APPLE", "S_IFDIR", 0); assert(list_call() == READ_ERROR && !output_length);
}

static void app_arguments(void)
{
    static const char *const ids[] = {"", "-bad", "a/b", "a\\b", "a b", "a\n", "中文", "a\x7f", "a:b"};
    for (size_t i = 0; i < sizeof(ids)/sizeof(ids[0]); i++) {
        reset(); assert(app_call("app-list", ids[i], "", NULL, NULL) == INVALID && !connects);
        reset(); assert(app_call("app-icon", ids[i], NULL, NULL, NULL) == INVALID && !connects);
    }
    char id[257]; memset(id, 'a', 255); id[255] = 0; assert(valid_app_id(id));
    id[255] = 'a'; id[256] = 0;
    reset(); assert(app_call("app-stat", id, "file", NULL, NULL) == INVALID && !connects);
    assert(valid_app_id("aA09.-_"));
    static const char *const paths[] = {"/", "/Documents/a", "../a", "folder/../a", "./a", "folder/./a",
        "folder//a", "folder/", "a\\b", "a\n", "a\t", "a\x7f", "a\xc2\x85", "\xc0\xaf", "\xed\xa0\x80"};
    for (size_t i = 0; i < sizeof(paths)/sizeof(paths[0]); i++) {
        reset(); assert(documents_call("app-list", paths[i]) == INVALID && !connects);
        reset(); assert(app_call("app-read", shared_id, paths[i], "0", "1") == INVALID && !connects);
    }
    reset(); assert(documents_call("app-stat", "") == INVALID && !connects);
    reset(); assert(app_call("app-read", shared_id, "", "0", "0") == INVALID && !connects);
    char path[MAX_PATH_BYTES + 2]; memset(path, 'a', MAX_PATH_BYTES); path[MAX_PATH_BYTES] = 0;
    assert(valid_app_path(path, 0));
    path[MAX_PATH_BYTES] = 'a'; path[MAX_PATH_BYTES + 1] = 0;
    reset(); assert(documents_call("app-list", path) == INVALID && !connects);
    for (unsigned i = 0; i < MAX_APP_DEPTH; i++) { path[2*i] = 'a'; path[2*i+1] = '/'; }
    path[2*MAX_APP_DEPTH-1] = 0; assert(valid_app_path(path, 0));
    path[2*MAX_APP_DEPTH-1] = '/'; path[2*MAX_APP_DEPTH] = 'a'; path[2*MAX_APP_DEPTH+1] = 0;
    reset(); assert(documents_call("app-list", path) == INVALID && !connects);
    reset(); assert(documents_call("app-remove", "a") == INVALID && !connects);
    reset(); assert(app_call("app-list", shared_id, NULL, NULL, NULL) == INVALID && !connects);
    reset(); assert(app_call("app-icon", shared_id, "extra", NULL, NULL) == INVALID && !connects);
    reset(); assert(app_call("apps", shared_id, NULL, NULL, NULL) == INVALID && !connects);
    reset(); assert(app_read_call("-1", "1") == INVALID && !connects);
    reset(); assert(app_read_call("0", "18446744073709551616") == INVALID && !connects);
    reset(); assert(app_read_call("9223372036854775808", "0") == INVALID && !connects);
    reset(); assert(app_read_call("1", "18446744073709551615") == INVALID && !connects);
}

static void app_discovery(void)
{
    for (int flag = 0; flag <= 6; flag++) {
        reset(); flag_variant = flag; assert(apps_call() == OK && browse_calls == 1 && service_calls == 1);
        plist_t p = header(), items = plist_dict_get_item(p, "items");
        assert(plist_array_get_size(items) == (flag <= 1 ? 2 : 0));
        if (flag <= 1) {
            text(plist_array_get_item(items, 0), "id", "org.example.Shared0");
            text(plist_array_get_item(items, 0), "name", catalog_name);
        }
        assert(!icon_calls && !vend_calls && !opens); plist_free(p);
    }
    reset(); catalog_count = 0; assert(apps_call() == OK); plist_t p = header();
    assert(plist_array_get_size(plist_dict_get_item(p, "items")) == 0); plist_free(p);
    reset(); catalog_variant = 1; assert(apps_call() == OK); p = header();
    text(plist_array_get_item(plist_dict_get_item(p, "items"), 0), "name", catalog_name); plist_free(p);
    for (int variant = 2; variant <= 7; variant++) {
        reset(); catalog_variant = variant; assert(apps_call() == READ_ERROR && !output_length);
    }
    static const char *const bad_names[] = {"", "bad\nname", "bad\\name", "\xc0\xaf", "\xc2\x85", "\xed\xa0\x80"};
    for (size_t i = 0; i < sizeof(bad_names)/sizeof(bad_names[0]); i++) {
        reset(); catalog_name = bad_names[i]; assert(apps_call() == READ_ERROR && !output_length);
    }
    reset(); catalog_id = "-invalid"; assert(apps_call() == READ_ERROR && !output_length);
    reset(); catalog_id = "org/invalid"; assert(apps_call() == READ_ERROR && !output_length);
    reset(); catalog_count = MAX_APPS; assert(apps_call() == OK); p = header();
    assert(plist_array_get_size(plist_dict_get_item(p, "items")) == MAX_APPS); plist_free(p);
    reset(); catalog_count = MAX_APPS+1; assert(apps_call() == LIMIT && !output_length);
    reset(); broken_pipe = 1; assert(apps_call() == READ_ERROR);
    reset(); library_noise = 1; assert(apps_call() == OK);
}

static void app_authorization(void)
{
    for (int flag = 2; flag <= 6; flag++) {
        reset_documents(); flag_variant = flag;
        assert(documents_call("app-list", "") == NOT_FOUND && service_calls == 1 && !vend_calls && !info_calls);
        reset(); flag_variant = flag;
        assert(icon_call() == NOT_FOUND && !icon_calls && service_calls == 1);
    }
    for (int variant = 1; variant <= 4; variant++) {
        reset_documents(); lookup_variant = variant;
        assert(documents_call("app-list", "") == (variant == 3 ? READ_ERROR : NOT_FOUND));
        assert(!vend_calls && !info_calls && !output_length && service_calls == 1);
    }
    static const char *const ops[] = {"app-list", "app-stat", "app-read", "app-icon"};
    for (size_t i = 0; i < sizeof(ops)/sizeof(ops[0]); i++) {
        reset_documents();
        assert(app_call(ops[i], "org.example.Private", i == 3 ? NULL : "plain",
                        i == 2 ? "0" : NULL, i == 2 ? "1" : NULL) == NOT_FOUND);
        assert(lookup_calls == 1 && service_calls == 1 && !vend_calls && !icon_calls && !info_calls && !output_length);
    }
    reset_documents(); assert(documents_call("app-stat", "Library/secret") == NOT_FOUND && !opens);
    reset_documents(); flag_variant = 1; assert(documents_call("app-stat", "plain") == OK && lookup_calls == 1);
}

static void app_documents_normal(void)
{
    reset_documents(); add("Documents/empty", "S_IFDIR", 0);
    add("Documents/link", "S_IFLNK", 0); add("Documents/socket", "S_IFSOCK", 0);
    assert(documents_call("app-list", "") == OK && lookup_calls == 1 && vend_calls == 1 && dir_reads == 1 && !opens);
    plist_t p = header(), items = plist_dict_get_item(p, "items"); assert(plist_array_get_size(items) == 3);
    text(plist_array_get_item(items, 0), "path", "empty");
    text(plist_array_get_item(items, 0), "kind", "directory");
    text(plist_array_get_item(items, 1), "path", "folder");
    text(plist_array_get_item(items, 2), "path", "plain");
    text(plist_array_get_item(items, 2), "kind", "file");
    text(plist_array_get_item(items, 2), "modified", "2023-11-14T22:13:20.123456789Z");
    assert(integer(plist_array_get_item(items, 2), "size") == 8); plist_free(p);
    reset_documents(); add("Documents/folder/中文\".db", "S_IFREG", 7);
    assert(documents_call("app-list", "folder") == OK && dir_reads == 1); p = header();
    items = plist_dict_get_item(p, "items"); assert(plist_array_get_size(items) == 2);
    text(plist_array_get_item(items, 0), "path", "folder/a.bin");
    text(plist_array_get_item(items, 1), "name", "中文\".db"); plist_free(p);
    reset_documents(); node_count = 1; assert(documents_call("app-list", "") == OK); p = header();
    assert(plist_array_get_size(plist_dict_get_item(p, "items")) == 0); plist_free(p);
    reset_documents(); assert(documents_call("app-stat", "folder/a.bin") == OK && !opens); p = header();
    assert(integer(p, "size") == 10); text(p, "modified_ns", "1700000000123456789"); plist_free(p);
    reset_documents(); assert(app_read_call("2", "4") == OK && opens == 1 && reads == 1); p = header();
    assert(integer(p, "length") == 4); plist_free(p);
    size_t start = (size_t)(strchr(output, '\n') - output) + 1;
    assert(output_length == start + 4 && output[start] == 2 && output[start+3] == 5);
    reset_documents(); assert(app_read_call("10", "0") == OK && !opens && !reads); p = header();
    assert(integer(p, "length") == 0); plist_free(p);
    reset_documents(); nodes[2].size = 131073; assert(app_read_call("0", "131073") == OK && reads == 3);
    reset_documents(); nodes[2].size = UINT64_C(4294967310);
    assert(app_read_call("4294967297", "3") == OK && position == UINT64_C(4294967300));
    reset_documents(); nodes[2].path = "Documents/folder/database.sqlite";
    assert(app_call("app-read", shared_id, "folder/database.sqlite", "0", "1") == OK);
    reset_documents(); generated_files = MAX_APP_ENTRIES; assert(documents_call("app-list", "") == OK); p = header();
    assert(plist_array_get_size(plist_dict_get_item(p, "items")) == MAX_APP_ENTRIES); plist_free(p);
    reset_documents(); generated_files = MAX_APP_ENTRIES + 1;
    assert(documents_call("app-list", "") == LIMIT && !output_length);
}

static void app_boundaries(void)
{
    char id[257], name[MAX_PATH_BYTES + 2];
    memset(id, 'a', 255); id[255] = 0;
    memset(name, 'b', MAX_PATH_BYTES); name[MAX_PATH_BYTES] = 0;
    reset(); catalog_count = 1; catalog_id = id; catalog_name = name;
    assert(apps_call() == OK);
    id[255] = 'a'; id[256] = 0;
    reset(); catalog_count = 1; catalog_id = id; assert(apps_call() == READ_ERROR && !output_length);
    name[MAX_PATH_BYTES] = 'b'; name[MAX_PATH_BYTES + 1] = 0;
    reset(); catalog_name = name; assert(apps_call() == READ_ERROR && !output_length);

    char absolute[MAX_PATH_BYTES + DOCUMENTS_PREFIX + 2];
    memcpy(absolute, "Documents/", DOCUMENTS_PREFIX);
    memset(absolute + DOCUMENTS_PREFIX, 'a', MAX_PATH_BYTES);
    absolute[MAX_PATH_BYTES + DOCUMENTS_PREFIX] = 0;
    reset_documents(); nodes[2].path = absolute;
    assert(documents_call("app-stat", absolute + DOCUMENTS_PREFIX) == OK);
    reset_documents(); nodes[2].path = absolute;
    assert(app_call("app-read", shared_id, absolute + DOCUMENTS_PREFIX, "0", "1") == OK);
    reset_documents(); nodes[2].path = absolute;
    assert(documents_call("app-list", "") == OK);
    absolute[MAX_PATH_BYTES + DOCUMENTS_PREFIX] = 'a';
    absolute[MAX_PATH_BYTES + DOCUMENTS_PREFIX + 1] = 0;
    reset_documents(); nodes[2].path = absolute;
    assert(documents_call("app-list", "") == LIMIT && !output_length);

    char paths[MAX_APP_DEPTH + 2][64];
    for (int action = 0; action < 3; action++) {
        reset_documents(); node_count = 0;
        strcpy(paths[0], "Documents"); add(paths[0], "S_IFDIR", 0);
        for (unsigned i = 1; i <= MAX_APP_DEPTH; i++) {
            size_t length = strlen(paths[i-1]);
            assert(length + 3 <= sizeof(paths[i]));
            memcpy(paths[i], paths[i-1], length);
            memcpy(paths[i] + length, "/a", 3);
            add(paths[i], i == MAX_APP_DEPTH ? "S_IFREG" : "S_IFDIR", 0);
        }
        if (action == 0) assert(documents_call("app-stat", paths[MAX_APP_DEPTH] + DOCUMENTS_PREFIX) == OK);
        else if (action == 1) assert(documents_call("app-list", paths[MAX_APP_DEPTH-1] + DOCUMENTS_PREFIX) == OK);
        else {
            nodes[MAX_APP_DEPTH].kind = "S_IFDIR";
            strcpy(paths[MAX_APP_DEPTH+1], paths[MAX_APP_DEPTH]);
            strcat(paths[MAX_APP_DEPTH+1], "/a"); add(paths[MAX_APP_DEPTH+1], "S_IFREG", 0);
            assert(documents_call("app-list", paths[MAX_APP_DEPTH] + DOCUMENTS_PREFIX) == LIMIT && !output_length);
        }
    }
}

static void app_documents_failures(void)
{
    for (int i = 0; i < 3; i++) {
        reset_documents(); nodes[i].kind = "S_IFLNK";
        assert(app_read_call("0", "1") == NOT_FOUND && !opens && !output_length);
    }
    reset_documents(); nodes[0].kind = "S_IFLNK";
    assert(documents_call("app-list", "") == NOT_FOUND && !dir_reads);
    reset_documents(); nodes[1].kind = "S_IFLNK";
    assert(documents_call("app-list", "folder") == NOT_FOUND && !dir_reads);
    reset_documents(); nodes[2].kind = "S_IFSOCK"; assert(app_read_call("0", "1") == NOT_FOUND && !opens);
    reset_documents(); assert(documents_call("app-list", "plain") == NOT_FOUND && !dir_reads);
    reset_documents(); assert(documents_call("app-stat", "folder") == NOT_FOUND);
    reset_documents(); short_read = 1; assert(app_read_call("0", "2") == READ_ERROR);
    reset_documents(); short_read = 1; assert(app_read_call("0", "1") == READ_ERROR);
    reset_documents(); read_failure = 1; assert(app_read_call("0", "2") == READ_ERROR);
    reset_documents(); seek_failure = 1; assert(app_read_call("0", "2") == READ_ERROR && !output_length);
    reset_documents(); close_failure = 1; assert(app_read_call("0", "2") == READ_ERROR);
    reset_documents(); open_failure = 1; assert(app_read_call("0", "2") == NOT_FOUND);
    reset_documents(); assert(app_read_call("9", "2") == INVALID && !opens);
    reset_documents(); assert(app_read_call("11", "0") == INVALID && !opens);
    for (int i = 1; i <= 3; i++) {
        reset_documents(); change_open = i; assert(app_read_call("0", "2") == CHANGED && !reads && !output_length);
    }
    reset_documents(); change_read = 1; assert(app_read_call("0", "2") == CHANGED);
    reset_documents(); change_directory = 1; assert(documents_call("app-list", "") == CHANGED && !output_length);
    reset_documents(); directory_failure = 1; assert(documents_call("app-list", "") == READ_ERROR && !output_length);
    reset_documents(); corrupt_info = 1; assert(documents_call("app-stat", "plain") == READ_ERROR);
    reset_documents(); info_failure = 1; assert(documents_call("app-list", "") == READ_ERROR);
    for (int i = 1; i <= 5; i++) {
        reset_documents(); malformed_name = i; assert(documents_call("app-list", "") == READ_ERROR && !output_length);
    }
    reset_documents(); add("Documents/plain", "S_IFREG", 8);
    assert(documents_call("app-list", "") == READ_ERROR && !output_length);
    reset_documents(); broken_pipe = 1; assert(app_read_call("0", "1") == READ_ERROR && !reads);
    reset_documents(); broken_pipe = 1; assert(documents_call("app-list", "") == READ_ERROR);
    reset_documents(); library_noise = 1; assert(documents_call("app-list", "") == OK);
    reset_documents(); library_noise = info_failure = 1; assert(documents_call("app-list", "") == READ_ERROR);
}

static void app_service_cleanup(void)
{
    reset(); client_failure = 1; assert(apps_call() == CONNECTION);
    reset(); inst_failure = 1; assert(apps_call() == CONNECTION);
    reset(); browse_failure = library_noise = 1; assert(apps_call() == READ_ERROR && !output_length);
    reset_documents(); lookup_failure = library_noise = 1;
    assert(documents_call("app-list", "") == READ_ERROR && !vend_calls);
    for (int stage = 1; stage <= 2; stage++) {
        reset_documents(); service_failure = stage; assert(documents_call("app-list", "") == TRUST);
        reset(); service_failure = stage; assert(icon_call() == TRUST);
        reset_documents(); no_service_port = stage; assert(documents_call("app-list", "") == CONNECTION);
        reset(); no_service_port = stage; assert(icon_call() == CONNECTION);
    }
    reset_documents(); house_failure = 1; assert(documents_call("app-list", "") == CONNECTION && !vend_calls);
    reset_documents(); vend_failure = 1; assert(documents_call("app-list", "") == READ_ERROR && !info_calls);
    reset_documents(); result_failure = 1; assert(documents_call("app-list", "") == READ_ERROR && !info_calls);
    for (int i = 1; i <= 6; i++) {
        reset_documents(); house_variant = i;
        assert(documents_call("app-list", "") == READ_ERROR && !info_calls && !app_afc && !output_length);
    }
    reset_documents(); afc_failure = 1; assert(documents_call("app-list", "") == CONNECTION && !info_calls);
    reset(); sb_failure = 1; assert(icon_call() == CONNECTION && !icon_calls);
}

static void app_icons(void)
{
    reset(); assert(icon_call() == OK && lookup_calls == 1 && icon_calls == 1 && !vend_calls);
    assert(output_length == sizeof(png_fixture) && !memcmp(output, png_fixture, sizeof(png_fixture)));
    for (int i = 1; i <= 6; i++) {
        reset(); icon_failure = i;
        assert(icon_call() == (i == 5 ? OK : READ_ERROR));
        assert(i == 5 ? output_length == MAX_ICON_BYTES : output_length == 0);
    }
    reset(); library_noise = icon_failure = 1; assert(icon_call() == READ_ERROR && !output_length);
    reset(); broken_pipe = 1; assert(icon_call() == READ_ERROR);
    reset(); library_noise = 1; assert(icon_call() == OK);
}

static plist_t home_app(const char *id)
{
    plist_t cell = plist_new_dict(); assert(cell);
    assert(plist_dict_set_item(cell, "displayIdentifier", plist_new_string(id)) == PLIST_ERR_SUCCESS);
    return cell;
}
static plist_t home_row(void)
{ return plist_array_get_item(plist_array_get_item(home_fixture, 1), 0); }
static void reset_home(void)
{
    reset(); home_mode = 1;
    const char *json = "[[[{\"displayIdentifier\":\"com.apple.MobileSMS\"}]],"
        "[[0,{\"displayIdentifier\":\"com.apple.MobileSMS\"},false,null,{},"
        "{\"displayIdentifier\":\"org.example.Private\"}]],"
        "[[{\"displayIdentifier\":\"org.example.Offscreen\"}]]]";
    assert(plist_from_json(json, (uint32_t)strlen(json), &home_fixture) == PLIST_ERR_SUCCESS);
    metrics_fixture = plist_new_dict();
    plist_dict_set_item(metrics_fixture, "homeScreenWidth", plist_new_real(390.0));
    plist_dict_set_item(metrics_fixture, "homeScreenHeight", plist_new_real(844.0));
}
static int home_call(void) { return call("home-preview", NULL, NULL, NULL, 0); }
static void home_state_equal(plist_t state)
{
    char *expected = NULL, *actual = NULL;
    uint32_t a = 0, b = 0;
    assert(plist_to_json(home_fixture, &expected, &a, 0) == PLIST_ERR_SUCCESS);
    assert(plist_to_json(state, &actual, &b, 0) == PLIST_ERR_SUCCESS);
    assert(a == b && !memcmp(expected, actual, a));
    plist_mem_free(expected); plist_mem_free(actual);
}
/* Independent base64 decoding of the real PNG fixture, including pad bits. */
static void home_png_equal(plist_t node)
{
    const char *table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    uint64_t n = 0;
    const char *s = plist_get_string_ptr(node, &n);
    assert(s && n == ((sizeof(png_fixture) + 2) / 3) * 4);
    unsigned bits = 0, value = 0;
    size_t used = 0;
    int padding = 0;
    for (size_t i = 0; i < n; i++) {
        if (s[i] == '=') { padding++; continue; }
        const char *digit = strchr(table, s[i]);
        assert(digit && !padding);
        value = (value << 6) | (unsigned)(digit - table);
        bits += 6;
        if (bits >= 8) {
            bits -= 8;
            assert(used < sizeof(png_fixture) && ((value >> bits) & 255) == png_fixture[used++]);
        }
    }
    assert(used == sizeof(png_fixture) && padding == 1 && (value & ((1U << bits) - 1)) == 0);
}
static void home_contract(unsigned count)
{
    assert(output_length <= HOME_JSON_BYTES && output[output_length-1] == '\n');
    assert((size_t)(strchr(output, '\n') - output) == output_length - 1);
    plist_t p = header();
    assert(plist_dict_get_size(p) == 4);
    plist_t screen = plist_dict_get_item(p, "screen");
    if (!expected_width) assert(plist_get_node_type(screen) == PLIST_NULL);
    else {
        uint64_t width = 0, height = 0;
        assert(plist_get_node_type(screen) == PLIST_DICT && plist_dict_get_size(screen) == 2);
        assert(plist_get_node_type(plist_dict_get_item(screen, "width")) == PLIST_INT);
        assert(plist_get_node_type(plist_dict_get_item(screen, "height")) == PLIST_INT);
        plist_get_uint_val(plist_dict_get_item(screen, "width"), &width);
        plist_get_uint_val(plist_dict_get_item(screen, "height"), &height);
        assert(width == expected_width && height == expected_height);
    }
    if (!wallpaper_valid_replies)
        assert(plist_get_node_type(plist_dict_get_item(p, "wallpaper")) == PLIST_NULL);
    else home_png_equal(plist_dict_get_item(p, "wallpaper"));
    home_state_equal(plist_dict_get_item(p, "state"));
    plist_t icons = plist_dict_get_item(p, "icons");
    assert(plist_get_node_type(icons) == PLIST_ARRAY && plist_array_get_size(icons) == count);
    for (uint32_t i = 0; i < count; i++) {
        plist_t icon = plist_array_get_item(icons, i);
        assert(plist_dict_get_size(icon) == 2);
        home_png_equal(plist_dict_get_item(icon, "png"));
        const char *id = plist_text(plist_dict_get_item(icon, "id"));
        assert(id && valid_app_id(id) && strcmp(id, "org.example.Offscreen"));
    }
    plist_free(p);
}
static plist_t home_folder(int rows)
{
    plist_t folder = plist_new_dict(), lists = plist_new_array(), first = plist_new_array();
    plist_dict_set_item(folder, "iconType", plist_new_string("folder"));
    plist_dict_set_item(folder, "iconLists", lists);
    plist_array_append_item(lists, first);
    for (unsigned y = 0; y < (rows ? 4U : 1U); y++) {
        plist_t row = rows ? plist_new_array() : first;
        if (rows) plist_array_append_item(first, row);
        for (unsigned x = 0; x < (rows ? 4U : 10U); x++) {
            char id[64]; snprintf(id, sizeof(id), "org.folder.p0.r%u.c%u", y, x);
            plist_array_append_item(row, home_app(id));
        }
    }
    plist_t second = plist_new_array();
    plist_array_append_item(second, home_app("org.folder.hidden"));
    plist_array_append_item(lists, second);
    return folder;
}
static void home_normal(void)
{
    static const char *const plain[] = {"", "f", "fo", "foo", "foob", "fooba", "foobar", "\xff\xfe\xfd"};
    static const char *const encoded[] = {"", "Zg==", "Zm8=", "Zm9v", "Zm9vYg==", "Zm9vYmE=", "Zm9vYmFy", "//79"};
    for (unsigned i = 0; i < sizeof(plain)/sizeof(plain[0]); i++) {
        plist_t p = home_base64(plain[i], strlen(plain[i]));
        assert(p && !plist_string_val_compare(p, encoded[i])); plist_free(p);
        assert(!tracked_count);
    }
    reset_home(); flag_variant = 6; /* No sharing flag, system apps still allowed. */
    assert(home_call() == OK && service_calls == 3 && sb_new_calls == 1 && icon_calls == 2);
    assert(preview_calls == 1 && !wallpaper_calls && metrics_calls == 1 && pls_new_calls == 2);
    assert(!strcmp(requested_ids[0], system_id) && !strcmp(requested_ids[1], "org.example.Private"));
    home_contract(2);
    const char *fixture_path = getenv("MEDIA_HOME_TEST_JSON");
    if (fixture_path) {
        FILE *fixture = fopen(fixture_path, "wb"); assert(fixture);
        assert(fwrite(output, 1, output_length, fixture) == output_length);
        assert(fclose(fixture) == 0);
    }
    reset_home(); assert(call("home-preview", NULL, NULL, NULL, 1) == OK && selected == IDEVICE_LOOKUP_NETWORK);
    home_contract(2);
    reset_home(); assert(call("home-preview", "extra", NULL, NULL, 0) == INVALID && !connects && !output_length);
    reset_home(); library_noise = 1; assert(home_call() == OK); home_contract(2);
    reset_home(); plist_dict_set_item(plist_array_get_item(home_row(), 4), "label", plist_new_string("中文\n\t\""));
    assert(home_call() == OK); home_contract(2);
    for (int rows = 0; rows <= 1; rows++) {
        reset_home(); plist_array_append_item(home_row(), home_folder(rows));
        assert(home_call() == OK && icon_calls == 11); home_contract(11);
        for (int i = 2; i < icon_calls; i++) {
            char expected[64]; unsigned at = (unsigned)i - 2;
            snprintf(expected, sizeof(expected), "org.folder.p0.r%u.c%u", rows ? at / 3 : 0, rows ? at % 3 : at);
            assert(!strcmp(requested_ids[i], expected));
        }
    }
    reset_home();
    plist_t folder = home_folder(0), first = plist_array_get_item(plist_dict_get_item(folder, "iconLists"), 0);
    plist_array_set_item(first, home_app(system_id), 0);
    plist_array_set_item(first, plist_new_uint(0), 1);
    plist_array_set_item(first, home_folder(0), 2);
    plist_t widget = home_app("org.widget.hidden");
    plist_dict_set_item(widget, "isWidget", plist_new_bool(0));
    plist_array_set_item(first, widget, 3);
    plist_array_append_item(home_row(), folder);
    assert(home_call() == OK && icon_calls == 7); home_contract(7);
}

static void home_save_fixture(const char *name)
{
    const char *dir = getenv("MEDIA_HOME_TEST_DIR");
    if (!dir) return;
    char path[4096];
    int n = snprintf(path, sizeof(path), "%s/%s", dir, name);
    assert(n > 0 && (size_t)n < sizeof(path));
    FILE *file = fopen(path, "wb"); assert(file);
    assert(fwrite(output, 1, output_length, file) == output_length);
    assert(fclose(file) == 0);
}

static plist_t test_date(int32_t seconds, int32_t microseconds)
{
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wdeprecated-declarations"
    plist_t date = plist_new_date(seconds, microseconds);
#pragma GCC diagnostic pop
    assert(date); return date;
}

/* Independent expected tag, not the implementation's conversion. */
static plist_t expected_date(int32_t seconds, int32_t microseconds)
{
    char json[96];
    int n = snprintf(json, sizeof(json), "{\"$appleDate\":[%" PRId32 ",%" PRId32 "]}", seconds, microseconds);
    assert(n > 0 && (size_t)n < sizeof(json));
    plist_t tag = NULL;
    assert(plist_from_json(json, (uint32_t)n, &tag) == PLIST_ERR_SUCCESS);
    return tag;
}

static void home_date_contract(void)
{
    static const int32_t seconds[] = {0, 1, -1, -978307200, 800000000, INT32_MIN, INT32_MAX};
    static const int32_t micros[] = {999999, 125000, 0, 0, 500000, 0, 0};
    for (unsigned i = 0; i < sizeof(seconds)/sizeof(seconds[0]); i++) {
        reset_home();
        plist_t app = plist_array_get_item(home_row(), 1);
        plist_dict_set_item(app, "iconModDate", test_date(seconds[i], micros[i]));
        plist_t unknown = plist_new_array();
        plist_array_append_item(unknown, test_date(1234, 250000));
        plist_array_append_item(unknown, plist_new_unix_date(0));
        plist_dict_set_item(app, "unknownDates", unknown);
        plist_t folder = home_folder(1);
        plist_dict_set_item(folder, "iconModDate", test_date(1234, 125000));
        plist_array_append_item(home_row(), folder);
        assert(home_call() == OK && icon_calls == 11);
        /* Only the four DATE nodes change; all rows, holes and fields survive. */
        plist_dict_set_item(app, "iconModDate", expected_date(seconds[i], micros[i]));
        plist_array_set_item(unknown, expected_date(1234, 250000), 0);
        plist_array_set_item(unknown, expected_date(-978307200, 0), 1);
        plist_dict_set_item(folder, "iconModDate", expected_date(1234, 125000));
        home_contract(11);
        if (i == 4) home_save_fixture("synthetic-dates.json");
    }
    reset_home(); preview_failure = wallpaper_failure = 7;
    plist_dict_set_item(plist_array_get_item(home_row(), 1), "iconModDate", test_date(800000000, 125000));
    assert(home_call() == OK && wallpaper_transport_error == -4);
    plist_dict_set_item(plist_array_get_item(home_row(), 1), "iconModDate", expected_date(800000000, 125000));
    home_contract(2); home_save_fixture("synthetic-wallpaper-ssl.json");

    /* Expansion must be checked, not just the original date-bearing tree. */
    for (unsigned over = 0; over <= 1; over++) {
        reset_home(); plist_t cell = plist_array_get_item(home_row(), 4);
        plist_dict_set_item(cell, "date", test_date(0, 125000));
        plist_t arrays[20];
        for (unsigned i = 0; i < 20; i++) {
            char key[16]; snprintf(key, sizeof(key), "dateNodes%u", i);
            arrays[i] = plist_new_array(); plist_dict_set_item(cell, key, arrays[i]);
        }
        unsigned nodes_used = 4; size_t bytes_used = 128;
        assert(home_validate(home_fixture, 1, &nodes_used, &bytes_used) == OK);
        metrics_failure = 1; expected_width = 0;
        unsigned target = HOME_NODES - 6 - 3 + over; /* Two icons; one DATE gains 3 nodes. */
        for (unsigned i = 0; nodes_used < target; i++, nodes_used++)
            plist_array_append_item(arrays[i / 1000], plist_new_null());
        assert(home_call() == (over ? LIMIT : OK));
        if (over) assert(!output_length && !icon_calls && !wallpaper_calls);
        else {
            plist_dict_set_item(cell, "date", expected_date(0, 125000));
            home_contract(2);
        }
        reset_home(); cell = plist_array_get_item(home_row(), 4);
        for (unsigned depth = 5; depth < HOME_DEPTH - 2 + over; depth++) {
            plist_t next = plist_new_dict(); plist_dict_set_item(cell, "child", next); cell = next;
        }
        plist_dict_set_item(cell, "date", test_date(0, 125000));
        nodes_used = 4; bytes_used = 128;
        assert(home_validate(home_fixture, 1, &nodes_used, &bytes_used) == OK);
        assert(home_call() == (over ? LIMIT : OK));
        if (over) assert(!output_length && !icon_calls && !wallpaper_calls);
        else {
            plist_dict_set_item(cell, "date", expected_date(0, 125000));
            home_contract(2);
        }
    }
    /* A near-full byte budget accepts the original DATE but not the tag. */
    plist_t date = test_date(0, 125000), array = plist_new_array();
    plist_array_append_item(array, date);
    unsigned used = 0; size_t bytes = HOME_JSON_BYTES - 64;
    assert(home_validate(array, 0, &used, &bytes) == OK);
    assert(home_dates(array) == OK);
    used = 0; bytes = HOME_JSON_BYTES - 64;
    assert(home_validate(array, 0, &used, &bytes) == LIMIT);
    plist_free(array);
}

static void home_unknown_cells(void)
{
    /* Each unsupported cell remains in state and must never request its ID. */
    for (unsigned variant = 0; variant < 19; variant++) {
        reset_home(); plist_t cell = home_app("org.must.not.request");
        switch (variant) {
        case 0: plist_dict_set_item(cell, "someWiDgEtInfo", plist_new_bool(0)); break;
        case 1: plist_dict_set_item(cell, "type", plist_new_string("widget")); break;
        case 2: plist_dict_set_item(cell, "iconType", plist_new_string("unknown")); break;
        case 3: plist_dict_set_item(cell, "type", plist_new_uint(1)); break;
        case 4: plist_dict_set_item(cell, "iconType", plist_new_null()); break;
        case 5: plist_dict_set_item(cell, "type", plist_new_string("folder")); break;
        case 6: plist_dict_set_item(cell, "displayIdentifier", plist_new_string("bad/id")); break;
        case 7: plist_dict_set_item(cell, "displayIdentifier", plist_new_uint(1)); break;
        case 8: plist_dict_set_item(cell, "displayIdentifier", plist_new_string("")); break;
        case 9: plist_dict_set_item(cell, "iconLists", plist_new_null()); break;
        case 10: plist_dict_set_item(cell, "iconLists", plist_new_array()); break;
        default: {
            plist_t lists = plist_new_array(), first = plist_new_array();
            plist_dict_set_item(cell, "iconLists", lists);
            plist_array_append_item(lists, variant == 11 ? plist_new_dict() : first);
            if (variant == 11) { plist_free(first); break; }
            if (variant == 12) {
                for (unsigned i = 1; i < 65; i++) plist_array_append_item(lists, plist_new_array());
            } else if (variant == 13) {
                for (unsigned i = 0; i < 257; i++) plist_array_append_item(first, home_app("org.must.not.request"));
            } else if (variant == 14) {
                plist_array_append_item(first, home_app("org.must.not.request"));
                plist_array_append_item(first, plist_new_array());
            } else if (variant == 15) {
                plist_array_append_item(first, home_folder(0));
            } else if (variant == 16) {
                plist_t child = home_app("org.must.not.request");
                plist_dict_set_item(child, "iconLists", plist_new_null());
                plist_array_append_item(first, child);
            } else if (variant == 17) {
                plist_t row = plist_new_array();
                plist_array_append_item(first, row);
                for (unsigned i = 0; i < 17; i++) plist_array_append_item(row, home_app("org.must.not.request"));
            } /* variant 18: empty first folder group */
            break;
        }
        }
        plist_array_append_item(home_row(), cell);
        assert(home_call() == OK && icon_calls == 2); home_contract(2);
    }
    reset_home();
    plist_t unicode_widget = home_app("org.must.not.request");
    plist_dict_set_item(unicode_widget, "w\xc4\xb0" "DGET", plist_new_bool(0));
    plist_array_append_item(home_row(), unicode_widget);
    assert(home_call() == OK && icon_calls == 2); home_contract(2);
    reset_home();
    plist_t cell = home_app("org.allowed.App");
    plist_dict_set_item(cell, "iconType", plist_new_string("application"));
    plist_dict_set_item(cell, "type", plist_new_string("app"));
    plist_array_append_item(home_row(), cell);
    assert(home_call() == OK && icon_calls == 3); home_contract(3);
}

static void home_failures(void)
{
    for (int i = 1; i <= 7; i++) {
        reset_home(); preview_failure = 1; wallpaper_failure = i;
        assert(home_call() == OK && icon_calls == 2 && state_calls == 1 && wallpaper_calls == 1);
        if (i != 5) home_contract(2); /* Failure/SSL/non-PNG/short/oversize/null are optional. */
        else {
            plist_t p = header(); uint64_t length = 0;
            assert(plist_get_string_ptr(plist_dict_get_item(p, "wallpaper"), &length));
            assert(length == ((HOME_WALLPAPER_BYTES + 2) / 3) * 4);
            plist_free(p);
        }
        if (i == 7) assert(wallpaper_transport_error == -4);
    }
    for (int i = 1; i <= 2; i++) {
        reset_home(); state_failure = i;
        assert(home_call() == READ_ERROR && !icon_calls && !output_length);
    }
    for (int i = 1; i <= 6; i++) {
        reset_home(); icon_failure = i;
        assert(home_call() == (i == 5 ? OK : READ_ERROR));
        if (i != 5) assert(!output_length && !wallpaper_calls && service_calls == 1);
        reset_home(); icon_failure = i; icon_failure_call = 1;
        if (i == 1) {
            assert(home_call() == READ_ERROR && icon_calls == 1 && !wallpaper_calls && !output_length);
            continue; /* A failed connection is not usable for the next icon. */
        }
        assert(home_call() == OK && icon_calls == 2);
        if (i != 5) {
            home_contract(1); plist_t p = header();
            text(plist_array_get_item(plist_dict_get_item(p, "icons"), 0), "id", "org.example.Private");
            plist_free(p);
        }
    }
    for (unsigned i = 1; i <= 3; i++) {
        reset_home(); malloc_failure = i;
        assert(home_call() == READ_ERROR && !output_length);
    }
    reset_home(); icon_failure = 1; icon_failure_call = 2;
    assert(home_call() == OK && icon_calls == 2 && preview_calls == 1 && !wallpaper_calls); home_contract(1);
    reset_home(); service_failure = 2;
    assert(home_call() == TRUST && icon_calls == 2 && !wallpaper_calls && !output_length);
    reset_home(); no_service_port = 2;
    assert(home_call() == OK && sb_new_calls == 1 && !preview_calls && wallpaper_calls == 1); home_contract(2);
    reset_home(); preview_failure = 1; pls_failure = 2;
    assert(home_call() == OK && pls_new_calls == 3 && !wallpaper_calls); home_contract(2);
    reset_home(); service_failure = 1; assert(home_call() == TRUST && !wallpaper_calls);
    reset_home(); no_service_port = 1; assert(home_call() == CONNECTION && !wallpaper_calls);
    reset_home(); sb_failure = 1; assert(home_call() == CONNECTION && !wallpaper_calls);
    reset_home(); connection_failure = 1; assert(home_call() == CONNECTION && !service_calls);
    reset_home(); client_failure = 1; assert(home_call() == CONNECTION && !service_calls);
    reset_home(); record_failure = 1; assert(home_call() == TRUST && !service_calls);
    reset_home(); session_failure = 1; assert(home_call() == TRUST && !service_calls);
    reset_home(); session_failure = 2; assert(home_call() == CONNECTION && !service_calls);
    reset_home(); broken_pipe = 1; assert(home_call() == READ_ERROR);
    reset_home(); library_noise = state_failure = 1; assert(home_call() == READ_ERROR && !output_length);
    reset_home(); plist_array_set_item(home_fixture, plist_new_array(), 0);
    plist_array_set_item(home_fixture, plist_new_array(), 1);
    assert(home_call() == READ_ERROR && !icon_calls && !output_length); /* Only offscreen IDs. */
}

static void home_optional_queries(void)
{
    for (int failure = 1; failure <= 13; failure++) {
        if (failure == 5 || failure == 12) continue;
        for (int old_failure = 0; old_failure <= 7; old_failure += 7) {
            reset_home(); preview_failure = failure; wallpaper_failure = old_failure;
            assert(home_call() == OK && preview_calls == 1 && wallpaper_calls == 1 && metrics_calls == 1);
            assert(service_calls == 4 && pls_new_calls == 3 && sb_new_calls == 1);
            home_contract(2);
            if (failure == 7 && !old_failure) home_save_fixture("synthetic-wallpaper-fallback.json");
        }
    }
    reset_home(); preview_failure = 5;
    assert(home_call() == OK && !wallpaper_calls);
    plist_t reply = header(); uint64_t size = 0;
    assert(plist_get_string_ptr(plist_dict_get_item(reply, "wallpaper"), &size));
    assert(size == ((HOME_WALLPAPER_BYTES + 2) / 3) * 4); plist_free(reply);
    for (int stage = 1; stage <= 3; stage++) {
        for (int failure = 0; failure < 4; failure++) {
            reset_home();
            if (stage > 1) preview_failure = 7;
            if (stage == 3) expected_width = 0;
            switch (failure) {
            case 0: pls_failure = stage; break;
            case 1: pls_null_client = stage; break;
            case 2: pls_send_failure = stage; break;
            case 3: pls_receive_failure = stage; break;
            }
            assert(home_call() == OK && pls_new_calls == 3);
            if (stage == 1) assert(wallpaper_calls == 1 && wallpaper_valid_replies == 1);
            if (stage == 2) assert(!wallpaper_valid_replies);
            home_contract(2);
        }
    }
    for (int stage = 2; stage <= 4; stage++) {
        reset_home(); service_failure = stage;
        if (stage == 4) preview_failure = 7;
        assert(home_call() == TRUST && !output_length && service_calls == stage);
    }
    for (int stage = 0; stage < 3; stage++) {
        reset_home();
        if (stage == 0) preview_failure = 12;
        if (stage == 1) { preview_failure = 7; wallpaper_failure = 12; }
        if (stage == 2) plist_dict_set_item(metrics_fixture, "error", plist_new_string("InvalidHostID"));
        assert(home_call() == TRUST && !output_length);
        if (stage == 0) assert(!wallpaper_calls && !metrics_calls);
        if (stage == 1) assert(wallpaper_calls == 1 && !metrics_calls);
    }
    for (int stage = 0; stage < 3; stage++) {
        reset_home(); no_service_port = stage == 2 ? 4 : 3;
        if (stage != 1) preview_failure = 7;
        if (stage != 0) expected_width = 0;
        assert(home_call() == OK); home_contract(2);
    }
}

static void home_metrics_contract(void)
{
    for (unsigned variant = 0; variant < 4; variant++) {
        reset_home();
        expected_width = variant < 2 ? 1170 : 1;
        expected_height = variant < 2 ? 2532 : 16384;
        plist_dict_set_item(metrics_fixture, "homeScreenWidth", variant % 2 ?
                            plist_new_real((double)expected_width) : plist_new_uint(expected_width));
        plist_dict_set_item(metrics_fixture, "homeScreenHeight", variant == 0 || variant == 3 ?
                            plist_new_uint(expected_height) : plist_new_real((double)expected_height));
        assert(home_call() == OK); home_contract(2);
        if (!variant) home_save_fixture("synthetic-metrics-integer.json");
    }
    for (unsigned field = 0; field < 2; field++) {
        for (unsigned variant = 0; variant < 24; variant++) {
            reset_home(); expected_width = 0;
            plist_t bad = NULL;
            switch (variant) {
            case 0: bad = plist_new_uint(0); break;
            case 1: bad = plist_new_int(-1); break;
            case 2: bad = plist_new_uint(16385); break;
            case 3: bad = plist_new_uint(UINT64_MAX); break;
            case 4: bad = plist_new_real(0); break;
            case 5: bad = plist_new_real(-0.0); break;
            case 6: bad = plist_new_real(-1); break;
            case 7: bad = plist_new_real(0.5); break;
            case 8: bad = plist_new_real(390.5); break;
            case 9: bad = plist_new_real(16384.5); break;
            case 10: bad = plist_new_real(INFINITY); break;
            case 11: bad = plist_new_real(-INFINITY); break;
            case 12: bad = plist_new_real(NAN); break;
            case 13: bad = plist_new_real(1e300); break;
            case 14: bad = plist_new_string("390"); break;
            case 15: bad = plist_new_bool(1); break;
            case 16: bad = plist_new_null(); break;
            case 17: bad = plist_new_data("390", 3); break;
            case 18: bad = plist_new_array(); break;
            case 19: bad = plist_new_dict(); break;
            case 20: bad = test_date(390, 0); break;
            case 21: bad = plist_new_uid(390); break;
            case 22: bad = plist_new_real(16385.0); break;
            case 23: break;
            }
            const char *key = field ? "homeScreenHeight" : "homeScreenWidth";
            if (bad) plist_dict_set_item(metrics_fixture, key, bad);
            else plist_dict_remove_item(metrics_fixture, key);
            assert(home_call() == OK && metrics_calls == 1 && !wallpaper_calls); home_contract(2);
            if (!field && variant == 8) home_save_fixture("synthetic-metrics-invalid.json");
        }
    }
    for (unsigned variant = 0; variant < 8; variant++) {
        reset_home(); expected_width = 0;
        switch (variant) {
        case 0: plist_free(metrics_fixture); metrics_fixture = plist_new_array(); break;
        case 1: plist_free(metrics_fixture); metrics_fixture = NULL; break;
        case 2: plist_dict_set_item(metrics_fixture, "Error", plist_new_string("UnsupportedCommand")); break;
        case 3: plist_dict_set_item(metrics_fixture, "error", plist_new_bool(0)); break;
        case 4: metrics_failure = 1; break;
        case 5: metrics_failure = 7; break;
        case 6: plist_dict_set_item(metrics_fixture, "unknown", plist_new_real(NAN)); break;
        case 7: plist_dict_set_item(metrics_fixture, "unknown", plist_new_data("x", 1)); break;
        }
        assert(home_call() == OK); home_contract(2);
        if (variant == 4) home_save_fixture("synthetic-metrics-unavailable.json");
    }
    for (unsigned over = 0; over <= 3; over++) {
        reset_home();
        unsigned state_nodes = 4, raw_nodes = 0; size_t bytes = 128;
        assert(home_validate(home_fixture, 1, &state_nodes, &bytes) == OK);
        plist_t arrays[20];
        for (unsigned i = 0; i < 20; i++) {
            char key[16]; snprintf(key, sizeof(key), "raw%u", i);
            arrays[i] = plist_new_array(); plist_dict_set_item(metrics_fixture, key, arrays[i]);
        }
        bytes = 0;
        assert(home_validate(metrics_fixture, 1, &raw_nodes, &bytes) == OK);
        unsigned target = HOME_NODES - state_nodes - 6 - 2 + over;
        for (unsigned i = 0; raw_nodes < target; i++, raw_nodes++)
            plist_array_append_item(arrays[i / 1000], plist_new_null());
        assert(home_call() == (over ? LIMIT : OK));
        if (over) assert(!output_length && metrics_calls == 1); else home_contract(2);
    }
    for (unsigned variant = 0; variant < 3; variant++) {
        reset_home();
        if (variant == 0) {
            plist_t array = plist_new_array(); plist_dict_set_item(metrics_fixture, "unknown", array);
            for (unsigned i = 0; i <= 1024; i++) plist_array_append_item(array, plist_new_null());
        } else {
            size_t length = variant == 1 ? HOME_JSON_BYTES / 6 + 1 : HOME_JSON_BYTES / 12;
            char *large = malloc(length + 1); assert(large); memset(large, 'x', length); large[length] = 0;
            plist_dict_set_item(metrics_fixture, "unknown", plist_new_string(large));
            if (variant == 2) plist_dict_set_item(plist_array_get_item(home_row(), 4), "unknown", plist_new_string(large));
            free(large);
        }
        assert(home_call() == LIMIT && !output_length && metrics_calls == 1);
    }
}

static void home_layout_limits(void)
{
    for (unsigned variant = 0; variant < 8; variant++) {
        reset_home();
        switch (variant) {
        case 0: plist_free(home_fixture); home_fixture = plist_new_dict(); break;
        case 1: plist_array_remove_item(home_fixture, 2); plist_array_remove_item(home_fixture, 1); break;
        case 2: while (plist_array_get_size(home_fixture) < 65) plist_array_append_item(home_fixture, plist_new_array()); break;
        case 3: plist_array_set_item(home_fixture, home_app("org.flat"), 1); break;
        case 4: plist_array_set_item(plist_array_get_item(home_fixture, 1), home_app("org.flat"), 0); break;
        case 5: plist_array_append_item(home_row(), plist_new_array()); break;
        case 6: while (plist_array_get_size(home_row()) < 17) plist_array_append_item(home_row(), plist_new_uint(0)); break;
        case 7: plist_array_set_item(home_fixture, plist_new_string("invalid offscreen page"), 2); break;
        }
        assert(home_call() == READ_ERROR && !icon_calls && !output_length);
    }
    reset_home(); plist_t page = plist_array_get_item(home_fixture, 1);
    while (plist_array_get_size(page) < 17) plist_array_append_item(page, plist_new_array());
    assert(home_call() == READ_ERROR && !output_length);
    reset_home();
    while (plist_array_get_size(home_fixture) < 64) plist_array_append_item(home_fixture, plist_new_array());
    assert(home_call() == OK); home_contract(2);
    reset_home(); page = plist_array_get_item(home_fixture, 1);
    while (plist_array_get_size(page) < 16) plist_array_append_item(page, plist_new_array());
    while (plist_array_get_size(home_row()) < 16) plist_array_append_item(home_row(), plist_new_uint(0));
    assert(home_call() == OK); home_contract(2);
    for (unsigned count = 80; count <= 81; count++) {
        reset_home(); plist_array_set_item(home_fixture, plist_new_array(), 0);
        page = plist_new_array(); plist_array_set_item(home_fixture, page, 1);
        for (unsigned i = 0; i < count; i++) {
            if (i % 16 == 0) plist_array_append_item(page, plist_new_array());
            char id[64]; snprintf(id, sizeof(id), "org.unique.%u", i);
            plist_array_append_item(plist_array_get_item(page, i / 16), home_app(id));
        }
        assert(home_call() == (count == 80 ? OK : LIMIT));
        if (count == 80) { assert(icon_calls == 80); home_contract(80); }
        else assert(!icon_calls && !output_length);
    }
    reset_home(); /* Aggregate base64 exceeds 32 MiB although each PNG fits. */
    page = plist_array_get_item(home_fixture, 1);
    for (unsigned i = 0; i < 4; i++) {
        plist_t row = plist_new_array(); plist_array_append_item(page, row);
        for (unsigned j = 0; j < 16; j++) {
            char id[64]; snprintf(id, sizeof(id), "org.large.%u.%u", i, j);
            plist_array_append_item(row, home_app(id));
        }
    }
    preview_failure = 1; wallpaper_failure = icon_failure = 5;
    assert(home_call() == LIMIT && !output_length && icon_calls == 66 && wallpaper_calls == 1);
}

static void home_plist_limits(void)
{
    for (unsigned over = 0; over <= 1; over++) {
        reset_home(); plist_t cell = plist_array_get_item(home_row(), 4), array = plist_new_array();
        plist_dict_set_item(cell, "unknown", array);
        for (unsigned i = 0; i < 1024 + over; i++) plist_array_append_item(array, plist_new_null());
        assert(home_call() == (over ? LIMIT : OK));
        if (!over) home_contract(2); else assert(!icon_calls && !output_length);
        reset_home(); cell = plist_array_get_item(home_row(), 4);
        for (unsigned i = 0; i < 128 + over; i++) {
            char key[16]; snprintf(key, sizeof(key), "k%u", i);
            plist_dict_set_item(cell, key, plist_new_bool(0));
        }
        assert(home_call() == (over ? LIMIT : OK));
        if (!over) home_contract(2); else assert(!icon_calls && !output_length);
        reset_home(); cell = plist_array_get_item(home_row(), 4);
        char key[1026]; memset(key, 'k', 1024 + over); key[1024 + over] = 0;
        plist_dict_set_item(cell, key, plist_new_uint(0));
        assert(home_call() == (over ? LIMIT : OK));
        if (!over) home_contract(2); else assert(!icon_calls && !output_length);
        reset_home(); cell = plist_array_get_item(home_row(), 4);
        /* Cell depth 4; its deepest child is exactly depth 24, then 25. */
        for (unsigned depth = 5; depth <= HOME_DEPTH + over; depth++) {
            plist_t next = plist_new_dict(); plist_dict_set_item(cell, "child", next); cell = next;
        }
        assert(home_call() == (over ? LIMIT : OK));
        if (!over) home_contract(2); else assert(!icon_calls && !output_length);
    }
    for (unsigned variant = 0; variant < 8; variant++) {
        reset_home(); plist_t cell = plist_array_get_item(home_row(), 4), bad = NULL;
        switch (variant) {
        case 0: bad = plist_new_data("binary", 6); break;
        case 1: bad = plist_new_uid(1); break;
        case 2: bad = plist_new_string("\xf4\x90\x80\x80"); break;
        case 3: bad = plist_new_real(INFINITY); break;
        case 4: bad = plist_new_real(NAN); break;
        case 5: bad = plist_new_string("\xc0\xaf"); break;
        case 6: bad = plist_new_string("\xed\xa0\x80"); break;
        case 7: bad = plist_new_string("literal\\n"); break;
        }
        plist_dict_set_item(cell, "bad", bad);
        assert(home_call() == READ_ERROR && !output_length && !icon_calls);
    }
    reset_home(); plist_dict_set_item(plist_array_get_item(home_row(), 4), "\xff", plist_new_bool(0));
    assert(home_call() == READ_ERROR && !output_length);
    reset_home(); plist_t cell = plist_array_get_item(home_row(), 4);
    for (unsigned i = 0; i < 20; i++) {
        plist_t array = plist_new_array(); char key[16]; snprintf(key, sizeof(key), "nodes%u", i);
        plist_dict_set_item(cell, key, array);
        for (unsigned j = 0; j < 1000; j++) plist_array_append_item(array, plist_new_null());
    }
    assert(home_call() == LIMIT && !output_length && !icon_calls);
    for (unsigned over = 0; over <= 1; over++) {
        reset_home(); cell = plist_array_get_item(home_row(), 4);
        plist_t arrays[20];
        for (unsigned i = 0; i < 20; i++) {
            char key[16]; snprintf(key, sizeof(key), "exact%u", i);
            arrays[i] = plist_new_array(); plist_dict_set_item(cell, key, arrays[i]);
        }
        unsigned nodes_used = 4; size_t bytes_used = 0;
        assert(home_validate(home_fixture, 1, &nodes_used, &bytes_used) == OK);
        metrics_failure = 1; expected_width = 0;
        unsigned target = HOME_NODES - 6 + over; /* Two output icon objects. */
        for (unsigned i = 0; nodes_used < target; i++, nodes_used++)
            plist_array_append_item(arrays[i / 1000], plist_new_null());
        assert(home_call() == (over ? LIMIT : OK));
        if (!over) home_contract(2); else assert(!output_length && !icon_calls);
    }
    reset_home(); plist_dict_set_item(plist_array_get_item(home_row(), 4), "literal\\n", plist_new_uint(0));
    assert(home_call() == READ_ERROR && !output_length && !icon_calls);
    reset_home(); cell = plist_array_get_item(home_row(), 4);
    size_t length = HOME_JSON_BYTES / 6 + 1;
    char *huge = malloc(length + 1); assert(huge); memset(huge, 'x', length); huge[length] = 0;
    plist_dict_set_item(cell, "huge", plist_new_string(huge)); free(huge);
    assert(home_call() == LIMIT && !output_length && !icon_calls);
    reset_home(); cell = plist_array_get_item(home_row(), 4);
    plist_dict_set_item(cell, "finite", plist_new_real(1.25));
    assert(home_call() == OK); home_contract(2);
}

int main(void)
{
    assert(setenv("USBMUXD_SOCKET_ADDRESS", "synthetic-inherited-endpoint", 1) == 0);
    reset();
    paths_and_arguments();
    normal_and_json();
    list_stat_nanoseconds();
    failures_and_limits();
    dcim_directories();
    app_arguments();
    app_discovery();
    app_authorization();
    app_documents_normal();
    app_boundaries();
    app_documents_failures();
    app_service_cleanup();
    app_icons();
    assert(cases == 316); /* Preserve the complete pre-home regression suite. */
    home_normal();
    home_date_contract();
    home_unknown_cells();
    home_failures();
    home_optional_queries();
    home_metrics_contract();
    home_layout_limits();
    home_plist_limits();
    reset();
    printf("PASS: %u synthetic CLI cases (316 original); home JSON/state/slots/folders/widgets, "
           "Apple-date tags/expanded budgets, version-1 rows, binary wallpaper fallback/SSL isolation, measured screen, "
           "PNG/base64/budgets, SpringBoard-only, reply-buffer/plist cleanup; "
           "DCIM directories, shared-app authorization, VendDocuments-only, "
           "PNG boundaries, path/UTF-8 validation, JSON/binary framing, uint64/seek, "
           "symlinks/races, short reads, depth/entry/directory boundaries, trust/transport, "
           "USB/network selection, inherited endpoint, RDONLY, SIGPIPE and all service/resource cleanup.\n", cases);
    return 0;
}
