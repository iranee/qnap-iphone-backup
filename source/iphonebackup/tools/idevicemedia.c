#define _POSIX_C_SOURCE 200809L
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <stdint.h>
#include <inttypes.h>
#include <signal.h>
#include <time.h>
#include <unistd.h>
#include <fcntl.h>
#include <math.h>
#include <libimobiledevice/libimobiledevice.h>
#include <libimobiledevice/lockdown.h>
#include <libimobiledevice/afc.h>
#include <libimobiledevice/installation_proxy.h>
#include <libimobiledevice/house_arrest.h>
#include <libimobiledevice/sbservices.h>
#include <libimobiledevice/property_list_service.h>
#include <usbmuxd.h>
#include <plist/plist.h>

/* Read-only AFC DCIM view, NOT the Photos library. No Photos database access.
 * Shared apps expose only Documents after an exact sharing-enabled lookup;
 * no app container vending, device writes, or automatic pairing.
 * Contract: exit 0 alone validates stdout. A read header's length is the exact
 * payload length on SUCCESS; discard all output on any nonzero exit (including
 * a short read or a change discovered after streaming). The parent owns the
 * overall deadline/cancellation. SIGPIPE becomes read_failed, with cleanup.
 * AFC has no atomic NOFOLLOW or handle-based stat. Component checks and repeated
 * pathname stats detect ordinary changes, NOT an adversarial replace-and-restore
 * race, nor identity changes preserving size/mtime. Do not claim snapshot or
 * race-free confinement. Only a trusted device's AFC service is supported.
 * Limits fail closed, including directories deeper than the advertised view.
 */
enum { OK = 0, INVALID = 2, CONNECTION = 3, TRUST = 4, READ_ERROR = 5,
       CHANGED = 6, LIMIT = 7, NOT_FOUND = 8 };
enum { MAX_PATH_BYTES = 1024, MAX_ENTRIES = 50000, MAX_DIRS = 1024,
       MAX_APPS = 1024, MAX_APP_ENTRIES = 5000, MAX_APP_DEPTH = 24,
       MAX_ICON_BYTES = 300 * 1024, DOCUMENTS_PREFIX = 10 };
enum node_kind { OTHER, DIRECTORY, REGULAR };
struct metadata { enum node_kind kind; uint64_t size, mtime; };
struct request {
    const char *udid, *operation, *path, *app;
    enum idevice_options options;
    uint64_t offset, length;
};
struct item { char *path; struct metadata meta; };
struct listing {
    struct item *items, *dirs;
    size_t count, entries, directories, dir_count;
};

static int fail(int code)
{
    static const char *const codes[] = { NULL, NULL, "invalid_request",
        "connection_failed", "trust_required", "read_failed", "changed",
        "limit_exceeded", "not_found" };
    if (code >= INVALID && code <= NOT_FOUND)
        fprintf(stderr, "{\"code\":\"%s\"}\n", codes[code]);
    return code;
}

/* AFC's unexpected-packet warning bypasses its debug setting. Silence library
 * stderr for the entire connection lifetime, restoring it before our fixed
 * JSON diagnostic. This opens only the LOCAL /dev/null, never an AFC file. */
static int silence_library_stderr(void)
{
    if (fflush(stderr) != 0) return -1;
    int saved = dup(STDERR_FILENO);
    if (saved < 0) return -1;
    int sink = open("/dev/null", O_WRONLY | O_CLOEXEC);
    if (sink < 0) { close(saved); return -1; }
    int rc = dup2(sink, STDERR_FILENO);
    close(sink);
    if (rc < 0) { close(saved); return -1; }
    return saved;
}

static int decimal(const char *s, uint64_t *out)
{
    uint64_t n = 0;
    if (!s || !*s) return 0;
    for (; *s; s++) {
        if (*s < '0' || *s > '9') return 0;
        unsigned digit = (unsigned)(*s - '0');
        if (n > (UINT64_MAX - digit) / 10) return 0;
        n = n * 10 + digit;
    }
    *out = n;
    return 1;
}

/* Validate UTF-8 as well as C0/DEL/C1 controls: JSON must remain valid UTF-8. */
static int safe_text(const char *s)
{
    const unsigned char *p = (const unsigned char *)s;
    while (*p) {
        uint32_t cp, minimum;
        unsigned extra;
        if (*p < 0x80) {
            if (*p < 0x20 || *p == 0x7f || *p == '\\') return 0;
            p++;
            continue;
        }
        if (*p >= 0xc2 && *p <= 0xdf) { cp = *p & 0x1f; extra = 1; minimum = 0x80; }
        else if (*p >= 0xe0 && *p <= 0xef) { cp = *p & 0x0f; extra = 2; minimum = 0x800; }
        else if (*p >= 0xf0 && *p <= 0xf4) { cp = *p & 7; extra = 3; minimum = 0x10000; }
        else return 0;
        p++;
        for (unsigned i = 0; i < extra; i++, p++) {
            if ((*p & 0xc0) != 0x80) return 0;
            cp = (cp << 6) | (*p & 0x3f);
        }
        if (cp < minimum || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff) ||
            (cp >= 0x80 && cp <= 0x9f)) return 0;
    }
    return 1;
}

static int valid_path(const char *path, int allow_root)
{
    size_t length = strlen(path);
    if (length > MAX_PATH_BYTES || !safe_text(path)) return 0;
    if (strcmp(path, "DCIM") == 0) return allow_root;
    if (strncmp(path, "DCIM/", 5) != 0) return 0;
    const char *p = path + 5;
    for (;;) {
        const char *slash = strchr(p, '/');
        size_t n = slash ? (size_t)(slash - p) : strlen(p);
        if (!n || (n == 1 && p[0] == '.') || (n == 2 && p[0] == '.' && p[1] == '.')) return 0;
        if (!slash) return 1;
        p = slash + 1;
    }
}

static int valid_app_id(const char *id)
{
    size_t n = strlen(id);
    if (!n || n > 255 || id[0] == '-') return 0;
    for (const unsigned char *p = (const unsigned char *)id; *p; p++)
        if (!((*p >= 'a' && *p <= 'z') || (*p >= 'A' && *p <= 'Z') ||
              (*p >= '0' && *p <= '9') || *p == '.' || *p == '-' || *p == '_')) return 0;
    return 1;
}

/* Relative to Documents, never a container-relative or absolute path. */
static int valid_app_path(const char *path, int allow_root)
{
    if (!*path) return allow_root;
    if (strlen(path) > MAX_PATH_BYTES || !safe_text(path)) return 0;
    unsigned depth = 0;
    for (const char *p = path; ; ) {
        const char *slash = strchr(p, '/');
        size_t n = slash ? (size_t)(slash - p) : strlen(p);
        if (!n || ++depth > MAX_APP_DEPTH || (n == 1 && p[0] == '.') ||
            (n == 2 && p[0] == '.' && p[1] == '.')) return 0;
        if (!slash) return 1;
        p = slash + 1;
    }
}

static int documents_path(const char *path)
{
    return !strcmp(path, "Documents") ||
        (!strncmp(path, "Documents/", DOCUMENTS_PREFIX) &&
         valid_app_path(path + DOCUMENTS_PREFIX, 0));
}

static const char *media_type(const char *path)
{
    const char *dot = strrchr(path, '.');
    char ext[6];
    if (!dot || strchr(dot, '/') || strlen(++dot) >= sizeof(ext)) return NULL;
    size_t i;
    for (i = 0; dot[i]; i++)
        ext[i] = dot[i] >= 'A' && dot[i] <= 'Z' ? (char)(dot[i] + ('a' - 'A')) : dot[i];
    ext[i] = 0;
    static const char *const photos[] = { "jpg", "jpeg", "png", "gif", "webp", "heic", "heif" };
    static const char *const videos[] = { "mov", "mp4", "m4v" };
    for (i = 0; i < sizeof(photos)/sizeof(photos[0]); i++)
        if (strcmp(ext, photos[i]) == 0) return "photos";
    for (i = 0; i < sizeof(videos)/sizeof(videos[0]); i++)
        if (strcmp(ext, videos[i]) == 0) return "videos";
    return NULL;
}

static int parse_request(int argc, char **argv, struct request *r)
{
    memset(r, 0, sizeof(*r));
    r->options = IDEVICE_LOOKUP_USBMUX;
    int pos = 1, network = 0;
    while (pos < argc && argv[pos][0] == '-') {
        const char *option = argv[pos++];
        if (!strcmp(option, "-n")) {
            if (network++) return INVALID;
            r->options = IDEVICE_LOOKUP_NETWORK;
        } else if (!strcmp(option, "-u")) {
            if (r->udid || pos >= argc) return INVALID;
            const char *udid = argv[pos++];
            if (!udid[0] || udid[0] == '-' || strlen(udid) > 128 || !safe_text(udid)) return INVALID;
            r->udid = udid;
        } else return INVALID;
    }
    if (!r->udid || pos >= argc) return INVALID;
    r->operation = argv[pos++];
    if (!strcmp(r->operation, "list") || !strcmp(r->operation, "apps") ||
        !strcmp(r->operation, "home-preview"))
        return pos == argc ? OK : INVALID;
    int app = !strncmp(r->operation, "app-", 4);
    const char *op = r->operation + (app ? 4 : 0);
    int reading = !strcmp(op, "read"), listing = app && !strcmp(op, "list");
    int icon = app && !strcmp(op, "icon");
    if (!reading && !listing && !icon && strcmp(op, "stat")) return INVALID;
    if (argc - pos != (reading ? 3 : icon ? 0 : 1) + app) return INVALID;
    if (app) {
        r->app = argv[pos++];
        if (!valid_app_id(r->app)) return INVALID;
    }
    if (icon) return OK;
    r->path = argv[pos++];
    if (app ? !valid_app_path(r->path, listing) :
        (!valid_path(r->path, 0) || !media_type(r->path))) return INVALID;
    if (reading && (!decimal(argv[pos], &r->offset) || !decimal(argv[pos+1], &r->length) ||
        r->offset > INT64_MAX || r->length > UINT64_MAX - r->offset)) return INVALID;
    return OK;
}

static int afc_status(afc_error_t status)
{
    return status == AFC_E_OBJECT_NOT_FOUND ? NOT_FOUND : READ_ERROR;
}

static int info(afc_client_t afc, const char *path, struct metadata *m)
{
    char **dict = NULL;
    int result = READ_ERROR, have_type = 0, have_size = 0, have_time = 0;
    memset(m, 0, sizeof(*m));
    afc_error_t e = afc_get_file_info(afc, path, &dict);
    if (e != AFC_E_SUCCESS) { result = afc_status(e); goto done; }
    if (!dict) goto done;
    for (size_t i = 0; dict[i]; i += 2) {
        if (!dict[i+1]) goto done;
        if (strcmp(dict[i], "st_ifmt") == 0) {
            if (have_type++) goto done;
            if (strcmp(dict[i+1], "S_IFDIR") == 0) m->kind = DIRECTORY;
            else if (strcmp(dict[i+1], "S_IFREG") == 0) m->kind = REGULAR;
        } else if (strcmp(dict[i], "st_size") == 0) {
            if (have_size++ || !decimal(dict[i+1], &m->size)) goto done;
        } else if (strcmp(dict[i], "st_mtime") == 0) {
            if (have_time++ || !decimal(dict[i+1], &m->mtime)) goto done;
        }
    }
    if (have_type && (m->kind == OTHER || (have_size && have_time))) result = OK;
 done:
    if (dict) afc_dictionary_free(dict);
    return result;
}

/* All path prefixes, including the fixed root, must be directories. The leaf
 * may be OTHER for list so symlinks/special nodes are skipped, never followed. */
static int checked_info(afc_client_t afc, const char *path, struct metadata *m)
{
    char prefix[MAX_PATH_BYTES + DOCUMENTS_PREFIX + 1];
    if (!valid_path(path, 1) && !documents_path(path)) return INVALID;
    strcpy(prefix, path);
    for (char *p = prefix; ; p++) {
        if (*p != '/' && *p != '\0') continue;
        char saved = *p;
        *p = '\0';
        int rc = info(afc, prefix, m);
        *p = saved;
        if (rc) return rc;
        if (!saved) return OK;
        if (m->kind != DIRECTORY) return NOT_FOUND;
    }
}

static int equal_meta(const struct metadata *a, const struct metadata *b)
{
    return a->kind == b->kind && a->size == b->size && a->mtime == b->mtime;
}

static int unchanged(afc_client_t afc, const char *path, const struct metadata *before)
{
    struct metadata after;
    int rc = checked_info(afc, path, &after);
    if (rc == NOT_FOUND) return CHANGED;
    if (rc) return rc;
    return equal_meta(before, &after) ? OK : CHANGED;
}

static int json_line(plist_t node)
{
    char *json = NULL;
    uint32_t size = 0;
    if (!node) return READ_ERROR;
    plist_err_t e = plist_to_json(node, &json, &size, 0);
    int rc = READ_ERROR;
    if (e == PLIST_ERR_SUCCESS && json) {
        /* libplist versions may append a newline even in compact mode. */
        while (size && (json[size-1] == '\n' || json[size-1] == '\r')) size--;
        if (fwrite(json, 1, size, stdout) == size && fputc('\n', stdout) != EOF &&
            fflush(stdout) == 0) rc = OK;
    }
    if (json) plist_mem_free(json);
    return rc;
}

static int metadata_line(const struct metadata *m, int reading, uint64_t length)
{
    char ns[21];
    snprintf(ns, sizeof(ns), "%" PRIu64, m->mtime);
    plist_t node = plist_new_dict();
    if (!node) return READ_ERROR;
    plist_dict_set_item(node, "size", plist_new_uint(m->size));
    plist_dict_set_item(node, "modified_ns", plist_new_string(ns));
    if (reading) plist_dict_set_item(node, "length", plist_new_uint(length));
    int rc = json_line(node);
    plist_free(node);
    return rc;
}

static int read_or_stat(afc_client_t afc, const struct request *r)
{
    struct metadata before;
    int rc = checked_info(afc, r->path, &before);
    if (rc) return rc;
    if (before.kind != REGULAR) return NOT_FOUND;
    if (!strcmp(r->operation, "stat") || !strcmp(r->operation, "app-stat")) {
        rc = unchanged(afc, r->path, &before);
        return rc ? rc : metadata_line(&before, 0, 0);
    }
    if (r->offset > before.size || r->length > before.size - r->offset) return INVALID;
    if (!r->length) {
        rc = unchanged(afc, r->path, &before);
        return rc ? rc : metadata_line(&before, 1, 0);
    }
    uint64_t handle = 0;
    afc_error_t e = afc_file_open(afc, r->path, AFC_FOPEN_RDONLY, &handle);
    if (e != AFC_E_SUCCESS) return afc_status(e);
    rc = unchanged(afc, r->path, &before);
    if (rc) goto done;
    if (afc_file_seek(afc, handle, (int64_t)r->offset, SEEK_SET) != AFC_E_SUCCESS) {
        rc = READ_ERROR;
        goto done;
    }
    rc = metadata_line(&before, 1, r->length);
    if (rc) goto done;
    char buffer[65536];
    uint64_t remaining = r->length;
    while (remaining) {
        uint32_t wanted = remaining > sizeof(buffer) ? (uint32_t)sizeof(buffer) : (uint32_t)remaining;
        uint32_t received = 0;
        if (afc_file_read(afc, handle, buffer, wanted, &received) != AFC_E_SUCCESS || received != wanted) {
            rc = READ_ERROR;
            goto done;
        }
        if (fwrite(buffer, 1, received, stdout) != received || fflush(stdout) != 0) {
            rc = READ_ERROR;
            goto done;
        }
        remaining -= received;
    }
    rc = unchanged(afc, r->path, &before);
 done:
    if (afc_file_close(afc, handle) != AFC_E_SUCCESS && rc == OK) rc = READ_ERROR;
    return rc;
}

static int scan(afc_client_t afc, const char *path, unsigned depth, struct listing *list)
{
    struct metadata before, entry;
    char **names = NULL;
    int rc = checked_info(afc, path, &before);
    if (rc) return rc;
    if (before.kind != DIRECTORY) return NOT_FOUND;
    if (++list->directories > MAX_DIRS || depth > 2) return LIMIT;
    if (depth) {
        list->dirs[list->dir_count].path = strdup(path);
        if (!list->dirs[list->dir_count].path) return READ_ERROR;
        list->dir_count++;
    }
    afc_error_t e = afc_read_directory(afc, path, &names);
    if (e != AFC_E_SUCCESS) { rc = afc_status(e); goto done; }
    if (!names) { rc = READ_ERROR; goto done; }
    for (size_t i = 0; names[i]; i++) {
        const char *name = names[i];
        if (!strcmp(name, ".") || !strcmp(name, "..")) continue;
        if (++list->entries > MAX_ENTRIES) { rc = LIMIT; goto done; }
        if (!*name || strchr(name, '/') || !safe_text(name)) { rc = READ_ERROR; goto done; }
        char child[MAX_PATH_BYTES+1];
        int n = snprintf(child, sizeof(child), "%s/%s", path, name);
        if (n < 0) { rc = READ_ERROR; goto done; }
        if (n > MAX_PATH_BYTES) { rc = LIMIT; goto done; }
        rc = checked_info(afc, child, &entry);
        if (rc) goto done;
        if (entry.kind == DIRECTORY) {
            if (depth == 2) { rc = LIMIT; goto done; }
            rc = scan(afc, child, depth + 1, list);
            if (rc) goto done;
        } else if (entry.kind == REGULAR && media_type(child)) {
            rc = unchanged(afc, child, &entry);
            if (rc) goto done;
            list->items[list->count].path = strdup(child);
            if (!list->items[list->count].path) { rc = READ_ERROR; goto done; }
            list->items[list->count++].meta = entry;
        }
    }
    rc = unchanged(afc, path, &before);
 done:
    if (names) afc_dictionary_free(names);
    return rc;
}

static int compare_item(const void *a, const void *b)
{
    return strcmp(((const struct item *)a)->path, ((const struct item *)b)->path);
}

static int list_media(afc_client_t afc)
{
    struct listing list = {0};
    plist_t root = NULL, array = NULL;
    list.items = calloc(MAX_ENTRIES, sizeof(*list.items));
    list.dirs = calloc(MAX_DIRS - 1, sizeof(*list.dirs));
    int rc = READ_ERROR;
    if (!list.items || !list.dirs) goto done;
    rc = scan(afc, "DCIM", 0, &list);
    if (rc) goto done;
    qsort(list.items, list.count, sizeof(*list.items), compare_item);
    root = plist_new_dict();
    array = plist_new_array();
    if (!root || !array) { rc = READ_ERROR; goto done; }
    for (size_t i = 0; i < list.count; i++) {
        const struct item *item = &list.items[i];
        if (i && !strcmp(item->path, list.items[i-1].path)) { rc = READ_ERROR; goto done; }
        time_t seconds = (time_t)(item->meta.mtime / UINT64_C(1000000000));
        struct tm utc;
        char date[20], modified[32];
        if (!gmtime_r(&seconds, &utc) || !strftime(date, sizeof(date), "%Y-%m-%dT%H:%M:%S", &utc)) {
            rc = READ_ERROR;
            goto done;
        }
        int n = snprintf(modified, sizeof(modified), "%s.%09" PRIu64 "Z",
                         date, item->meta.mtime % UINT64_C(1000000000));
        if (n < 0 || (size_t)n >= sizeof(modified)) { rc = READ_ERROR; goto done; }
        plist_t node = plist_new_dict();
        if (!node) { rc = READ_ERROR; goto done; }
        plist_dict_set_item(node, "path", plist_new_string(item->path));
        plist_dict_set_item(node, "name", plist_new_string(strrchr(item->path, '/') + 1));
        plist_dict_set_item(node, "kind", plist_new_string("file"));
        plist_dict_set_item(node, "size", plist_new_uint(item->meta.size));
        plist_dict_set_item(node, "modified", plist_new_string(modified));
        plist_dict_set_item(node, "media", plist_new_string(media_type(item->path)));
        plist_array_append_item(array, node);
    }
    plist_dict_set_item(root, "items", array);
    array = plist_new_array();
    if (!array) { rc = READ_ERROR; goto done; }
    qsort(list.dirs, list.dir_count, sizeof(*list.dirs), compare_item);
    for (size_t i = 0; i < list.dir_count; i++) {
        const char *path = list.dirs[i].path;
        if (i && !strcmp(path, list.dirs[i-1].path)) { rc = READ_ERROR; goto done; }
        plist_t node = plist_new_dict();
        if (!node) { rc = READ_ERROR; goto done; }
        plist_dict_set_item(node, "path", plist_new_string(path));
        plist_dict_set_item(node, "name", plist_new_string(strrchr(path, '/') + 1));
        plist_array_append_item(array, node);
    }
    plist_dict_set_item(root, "directories", array);
    array = NULL;
    rc = json_line(root);
 done:
    if (array) plist_free(array);
    if (root) plist_free(root);
    for (size_t i = 0; i < list.count; i++) free(list.items[i].path);
    for (size_t i = 0; i < list.dir_count; i++) free(list.dirs[i].path);
    free(list.items);
    free(list.dirs);
    return rc;
}

static int lockdown_status(lockdownd_error_t e)
{
    switch (e) {
    case LOCKDOWN_E_INVALID_CONF:
    case LOCKDOWN_E_PAIRING_FAILED:
    case LOCKDOWN_E_PASSWORD_PROTECTED:
    case LOCKDOWN_E_USER_DENIED_PAIRING:
    case LOCKDOWN_E_PAIRING_DIALOG_RESPONSE_PENDING:
    case LOCKDOWN_E_MISSING_HOST_ID:
    case LOCKDOWN_E_INVALID_HOST_ID:
    case LOCKDOWN_E_MISSING_PAIR_RECORD:
    case LOCKDOWN_E_INVALID_PAIR_RECORD:
    case LOCKDOWN_E_SERVICE_PROHIBITED:
    case LOCKDOWN_E_ESCROW_LOCKED:
        return TRUST;
    default:
        return CONNECTION;
    }
}

/* Unlike new_with_handshake this never initiates pairing. The existing record
 * is read only at runtime from the inherited usbmuxd endpoint, never persisted
 * or printed. Tests replace ALL device/mux/lockdown/AFC functions with mocks. */
static int existing_session(idevice_t device, const char *udid, lockdownd_client_t *client)
{
    char *data = NULL, *host = NULL;
    uint32_t size = 0;
    plist_t record = NULL;
    int rc = TRUST;
    if (usbmuxd_read_pair_record(udid, &data, &size) < 0 || !data || !size) goto done;
    if (plist_from_memory(data, size, &record, NULL) != PLIST_ERR_SUCCESS || !record ||
        plist_get_node_type(record) != PLIST_DICT) goto done;
    plist_t node = plist_dict_get_item(record, "HostID");
    if (!node || plist_get_node_type(node) != PLIST_STRING) goto done;
    plist_get_string_val(node, &host);
    if (!host || !*host) goto done;
    lockdownd_error_t e = lockdownd_client_new(device, client, "iosbackup-media");
    if (e != LOCKDOWN_E_SUCCESS) { rc = lockdown_status(e); goto done; }
    e = lockdownd_start_session(*client, host, NULL, NULL);
    rc = e == LOCKDOWN_E_SUCCESS ? OK : lockdown_status(e);
 done:
    if (record) plist_free(record);
    free(data);
    free(host);
    return rc;
}

/* Read-only app discovery: explicitly start services on our existing session,
 * never use a *_start_service convenience API (which can initiate pairing). */
static int start_service(lockdownd_client_t lockdown, const char *name,
                         lockdownd_service_descriptor_t *service)
{
    lockdownd_error_t e = lockdownd_start_service(lockdown, name, service);
    if (e != LOCKDOWN_E_SUCCESS) return lockdown_status(e);
    return *service && (*service)->port ? OK : CONNECTION;
}

static const char *plist_text(plist_t node)
{
    uint64_t length = 0;
    if (!node || plist_get_node_type(node) != PLIST_STRING) return NULL;
    const char *text = plist_get_string_ptr(node, &length);
    /* Reject embedded NUL, not just the safe prefix visible to C APIs. */
    if (!text || !length || length > MAX_PATH_BYTES || strlen(text) != length ||
        !safe_text(text)) return NULL;
    return text;
}

static int sharing_enabled(plist_t app)
{
    if (!app || plist_get_node_type(app) != PLIST_DICT) return 0;
    plist_t flag = plist_dict_get_item(app, "UIFileSharingEnabled");
    if (!flag) return 0;
    if (plist_get_node_type(flag) == PLIST_BOOLEAN) {
        uint8_t value = 0;
        plist_get_bool_val(flag, &value);
        return value == 1;
    }
    if (plist_get_node_type(flag) == PLIST_INT) {
        uint64_t value = 0;
        plist_get_uint_val(flag, &value);
        return value == 1;
    }
    return 0;
}

static int app_catalog(idevice_t device, lockdownd_client_t lockdown, const char *id)
{
    lockdownd_service_descriptor_t service = NULL;
    instproxy_client_t client = NULL;
    plist_t result = NULL, root = NULL, seen = NULL, options = NULL;
    int rc = start_service(lockdown, INSTPROXY_SERVICE_NAME, &service);
    if (rc) goto done;
    if (instproxy_client_new(device, service, &client) != INSTPROXY_E_SUCCESS) {
        rc = CONNECTION; goto done;
    }
    options = plist_new_dict();
    plist_t attributes = plist_new_array();
    if (!options || !attributes) {
        if (attributes) plist_free(attributes);
        rc = READ_ERROR; goto done;
    }
    static const char *const keys[] = {"CFBundleIdentifier", "CFBundleDisplayName",
        "CFBundleName", "UIFileSharingEnabled"};
    for (size_t i = 0; i < sizeof(keys)/sizeof(keys[0]); i++)
        plist_array_append_item(attributes, plist_new_string(keys[i]));
    plist_dict_set_item(options, "ReturnAttributes", attributes);
    rc = READ_ERROR;
    if (id) {
        const char *ids[] = { id, NULL };
        if (instproxy_lookup(client, ids, options, &result) != INSTPROXY_E_SUCCESS ||
            !result || plist_get_node_type(result) != PLIST_DICT) goto done;
        plist_t app = plist_dict_get_item(result, id);
        rc = NOT_FOUND;
        if (!sharing_enabled(app)) goto done;
        const char *found = plist_text(plist_dict_get_item(app, "CFBundleIdentifier"));
        if (!found || !valid_app_id(found) || strcmp(found, id)) goto done;
        rc = OK;
        goto done;
    }
    if (instproxy_browse(client, options, &result) != INSTPROXY_E_SUCCESS ||
        !result || plist_get_node_type(result) != PLIST_ARRAY) goto done;
    root = plist_new_dict();
    seen = plist_new_dict();
    if (!root || !seen) goto done;
    plist_t items = plist_new_array();
    if (!items) goto done;
    plist_dict_set_item(root, "items", items);
    for (uint32_t i = 0; i < plist_array_get_size(result); i++) {
        plist_t app = plist_array_get_item(result, i);
        if (!app || plist_get_node_type(app) != PLIST_DICT) goto done;
        if (!sharing_enabled(app)) continue;
        const char *bundle = plist_text(plist_dict_get_item(app, "CFBundleIdentifier"));
        if (!bundle || !valid_app_id(bundle) || plist_dict_get_item(seen, bundle)) goto done;
        plist_t name_node = plist_dict_get_item(app, "CFBundleDisplayName");
        if (!name_node) name_node = plist_dict_get_item(app, "CFBundleName");
        const char *name = plist_text(name_node);
        if (!name) goto done;
        if (plist_array_get_size(items) == MAX_APPS) { rc = LIMIT; goto done; }
        plist_t node = plist_new_dict();
        if (!node) goto done;
        plist_dict_set_item(node, "id", plist_new_string(bundle));
        plist_dict_set_item(node, "name", plist_new_string(name));
        plist_array_append_item(items, node);
        plist_dict_set_item(seen, bundle, plist_new_bool(1));
    }
    rc = json_line(root);
 done:
    if (options) plist_free(options);
    if (seen) plist_free(seen);
    if (root) plist_free(root);
    if (result) plist_free(result);
    if (client) instproxy_client_free(client);
    if (service) lockdownd_service_descriptor_free(service);
    return rc;
}

static int list_documents(afc_client_t afc, const char *path)
{
    char **names = NULL;
    struct metadata before, entry;
    struct item *items = NULL;
    size_t count = 0, entries = 0;
    plist_t root = NULL;
    int rc = checked_info(afc, path, &before);
    if (rc) return rc;
    if (before.kind != DIRECTORY) return NOT_FOUND;
    afc_error_t e = afc_read_directory(afc, path, &names);
    if (e != AFC_E_SUCCESS) { rc = afc_status(e); goto done; }
    rc = READ_ERROR;
    if (!names) goto done;
    items = calloc(MAX_APP_ENTRIES, sizeof(*items));
    if (!items) goto done;
    for (size_t i = 0; names[i]; i++) {
        const char *name = names[i];
        if (!strcmp(name, ".") || !strcmp(name, "..")) continue;
        if (++entries > MAX_APP_ENTRIES) { rc = LIMIT; goto done; }
        if (!*name || strchr(name, '/') || !safe_text(name)) { rc = READ_ERROR; goto done; }
        char child[MAX_PATH_BYTES + DOCUMENTS_PREFIX + 1];
        int n = snprintf(child, sizeof(child), "%s/%s", path, name);
        if (n < 0) { rc = READ_ERROR; goto done; }
        if ((size_t)n >= sizeof(child) || !documents_path(child)) { rc = LIMIT; goto done; }
        rc = checked_info(afc, child, &entry);
        if (rc) goto done;
        if (entry.kind != REGULAR && entry.kind != DIRECTORY) continue;
        rc = unchanged(afc, child, &entry);
        if (rc) goto done;
        items[count].path = strdup(child + DOCUMENTS_PREFIX);
        if (!items[count].path) { rc = READ_ERROR; goto done; }
        items[count++].meta = entry;
    }
    rc = unchanged(afc, path, &before);
    if (rc) goto done;
    rc = READ_ERROR;
    qsort(items, count, sizeof(*items), compare_item);
    root = plist_new_dict();
    if (!root) goto done;
    plist_t array = plist_new_array();
    if (!array) goto done;
    plist_dict_set_item(root, "items", array);
    for (size_t i = 0; i < count; i++) {
        const struct item *item = &items[i];
        if (i && !strcmp(item->path, items[i-1].path)) goto done;
        time_t seconds = (time_t)(item->meta.mtime / UINT64_C(1000000000));
        struct tm utc;
        char date[20], modified[32];
        if (!gmtime_r(&seconds, &utc) || !strftime(date, sizeof(date), "%Y-%m-%dT%H:%M:%S", &utc)) goto done;
        int n = snprintf(modified, sizeof(modified), "%s.%09" PRIu64 "Z",
                         date, item->meta.mtime % UINT64_C(1000000000));
        if (n < 0 || (size_t)n >= sizeof(modified)) goto done;
        plist_t node = plist_new_dict();
        if (!node) goto done;
        const char *base = strrchr(item->path, '/');
        plist_dict_set_item(node, "path", plist_new_string(item->path));
        plist_dict_set_item(node, "name", plist_new_string(base ? base + 1 : item->path));
        plist_dict_set_item(node, "kind", plist_new_string(item->meta.kind == DIRECTORY ? "directory" : "file"));
        plist_dict_set_item(node, "size", plist_new_uint(item->meta.size));
        plist_dict_set_item(node, "modified", plist_new_string(modified));
        plist_array_append_item(array, node);
    }
    rc = json_line(root);
 done:
    if (root) plist_free(root);
    for (size_t i = 0; i < count; i++) free(items[i].path);
    free(items);
    if (names) afc_dictionary_free(names);
    return rc;
}

static int app_documents(idevice_t device, lockdownd_client_t lockdown, const struct request *r)
{
    lockdownd_service_descriptor_t service = NULL;
    house_arrest_client_t house = NULL;
    afc_client_t afc = NULL;
    plist_t result = NULL;
    int rc = start_service(lockdown, HOUSE_ARREST_SERVICE_NAME, &service);
    if (rc) goto done;
    if (house_arrest_client_new(device, service, &house) != HOUSE_ARREST_E_SUCCESS) {
        rc = CONNECTION; goto done;
    }
    rc = READ_ERROR;
    if (house_arrest_send_command(house, "VendDocuments", r->app) != HOUSE_ARREST_E_SUCCESS ||
        house_arrest_get_result(house, &result) != HOUSE_ARREST_E_SUCCESS ||
        !result || plist_get_node_type(result) != PLIST_DICT ||
        plist_dict_get_item(result, "Error")) goto done;
    const char *status = plist_text(plist_dict_get_item(result, "Status"));
    if (!status || strcmp(status, "Complete")) goto done;
    if (afc_client_new_from_house_arrest_client(house, &afc) != AFC_E_SUCCESS) {
        rc = CONNECTION; goto done;
    }
    char path[MAX_PATH_BYTES + DOCUMENTS_PREFIX + 1];
    int n = snprintf(path, sizeof(path), "Documents%s%s", *r->path ? "/" : "", r->path);
    if (n < 0 || (size_t)n >= sizeof(path) || !documents_path(path)) { rc = INVALID; goto done; }
    struct request relative = *r;
    relative.path = path;
    rc = !strcmp(r->operation, "app-list") ? list_documents(afc, path) : read_or_stat(afc, &relative);
 done:
    if (afc) afc_client_free(afc);
    if (result) plist_free(result);
    if (house) house_arrest_client_free(house);
    if (service) lockdownd_service_descriptor_free(service);
    return rc;
}

static int app_icon(idevice_t device, lockdownd_client_t lockdown, const char *id)
{
    lockdownd_service_descriptor_t service = NULL;
    sbservices_client_t client = NULL;
    char *png = NULL;
    uint64_t size = 0;
    int rc = start_service(lockdown, SBSERVICES_SERVICE_NAME, &service);
    if (rc) goto done;
    if (sbservices_client_new(device, service, &client) != SBSERVICES_E_SUCCESS) {
        rc = CONNECTION; goto done;
    }
    rc = READ_ERROR;
    if (sbservices_get_icon_pngdata(client, id, &png, &size) != SBSERVICES_E_SUCCESS ||
        !png || size < 8 || size > MAX_ICON_BYTES || memcmp(png, "\x89PNG\r\n\x1a\n", 8)) goto done;
    if (fwrite(png, 1, (size_t)size, stdout) == size && fflush(stdout) == 0) rc = OK;
 done:
    free(png);
    if (client) sbservices_client_free(client);
    if (service) lockdownd_service_descriptor_free(service);
    return rc;
}

/* Match live_home.go's JSON depth/node limits, explicit pages->rows->cells,
 * widget filtering and first-folder-page miniature. Keep the original state,
 * including unknown cells and holes; never flatten or manufacture icons.
 * These bounds apply after the library receives/parses the service reply. */
enum { HOME_WALLPAPER_BYTES = 8 * 1024 * 1024, HOME_JSON_BYTES = 32 * 1024 * 1024,
       HOME_ICONS = 80, HOME_DEPTH = 24, HOME_NODES = 20000 };
struct home_ids { const char *id[HOME_ICONS]; unsigned count; };

/* JSON strings may contain escaped controls. The installed libplist JSON writer
 * does not escape literal backslashes: fail closed rather than alter state or
 * emit invalid/misinterpreted JSON. Also reject embedded NUL and invalid UTF-8. */
static int home_utf8(const char *s, size_t length)
{
    if (!s) return 0;
    for (size_t i = 0; i < length; ) {
        unsigned char c = (unsigned char)s[i++];
        if (!c || c == '\\') return 0;
        if (c < 0x80) continue;
        uint32_t cp, minimum;
        unsigned extra;
        if (c >= 0xc2 && c <= 0xdf) { cp = c & 31; minimum = 0x80; extra = 1; }
        else if (c >= 0xe0 && c <= 0xef) { cp = c & 15; minimum = 0x800; extra = 2; }
        else if (c >= 0xf0 && c <= 0xf4) { cp = c & 7; minimum = 0x10000; extra = 3; }
        else return 0;
        if (extra > length - i) return 0;
        while (extra--) {
            c = (unsigned char)s[i++];
            if ((c & 0xc0) != 0x80) return 0;
            cp = (cp << 6) | (c & 63);
        }
        if (cp < minimum || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return 0;
    }
    return 1;
}

static int home_budget(size_t *bytes, size_t more)
{
    if (more > HOME_JSON_BYTES - *bytes) return LIMIT;
    *bytes += more;
    return OK;
}

/* Conservative pre-serialization byte budget; exact serialized size is also
 * checked before any stdout. Keys do not count as nodes in Go's token parser. */
static int home_validate(plist_t node, unsigned depth, unsigned *nodes, size_t *bytes)
{
    if (!node) return READ_ERROR;
    if (depth > HOME_DEPTH || ++*nodes > HOME_NODES) return LIMIT;
    int rc = home_budget(bytes, 32);
    if (rc) return rc;
    switch (plist_get_node_type(node)) {
    case PLIST_ARRAY: {
        uint32_t count = plist_array_get_size(node);
        if (count > 1024) return LIMIT;
        for (uint32_t i = 0; i < count; i++) {
            rc = home_validate(plist_array_get_item(node, i), depth + 1, nodes, bytes);
            if (rc) return rc;
        }
        return OK;
    }
    case PLIST_DICT: {
        if (plist_dict_get_size(node) > 128) return LIMIT;
        plist_dict_iter iter = NULL;
        plist_dict_new_iter(node, &iter);
        if (!iter) return READ_ERROR;
        for (;;) {
            char *key = NULL;
            plist_t child = NULL;
            plist_dict_next_item(node, iter, &key, &child);
            if (!child) { free(key); break; }
            size_t n = key ? strlen(key) : 0;
            if (n > 1024) rc = LIMIT;
            else if (!home_utf8(key, n) || plist_dict_get_item(node, key) != child) rc = READ_ERROR;
            else rc = home_budget(bytes, 6 * n + 3);
            free(key);
            if (!rc) rc = home_validate(child, depth + 1, nodes, bytes);
            if (rc) break;
        }
        free(iter);
        return rc;
    }
    case PLIST_STRING: {
        uint64_t length = 0;
        const char *s = plist_get_string_ptr(node, &length);
        if (length > HOME_JSON_BYTES / 6) return LIMIT;
        rc = home_budget(bytes, 6 * (size_t)length);
        if (rc) return rc;
        return home_utf8(s, (size_t)length) ? OK : READ_ERROR;
    }
    case PLIST_REAL: {
        double value = 0;
        plist_get_real_val(node, &value);
        return isfinite(value) ? OK : READ_ERROR;
    }
    case PLIST_DATE: /* Converted to an explicit Apple-epoch tag after validation. */
    case PLIST_BOOLEAN: case PLIST_INT: case PLIST_NULL: return OK;
    default: return READ_ERROR; /* No lossy coercion of data/UID nodes. */
    }
}

static int home_rows(plist_t page)
{
    if (plist_get_node_type(page) != PLIST_ARRAY || plist_array_get_size(page) > 16) return 0;
    for (uint32_t y = 0; y < plist_array_get_size(page); y++) {
        plist_t row = plist_array_get_item(page, y);
        if (plist_get_node_type(row) != PLIST_ARRAY || plist_array_get_size(row) > 16) return 0;
        for (uint32_t x = 0; x < plist_array_get_size(row); x++)
            if (plist_get_node_type(plist_array_get_item(row, x)) == PLIST_ARRAY) return 0;
    }
    return 1;
}

static int home_widget_key(const char *key)
{
    for (; *key; key++) {
        unsigned i = 0;
        const unsigned char *p = (const unsigned char *)key;
        while (i < 6 && *p) {
            unsigned char c = *p++;
            /* Go's strings.ToLower also maps U+0130 to ASCII i; no other
             * non-ASCII simple lowercase mapping can spell "widget". */
            if (c == 0xc4 && *p == 0xb0) { c = 'i'; p++; }
            if (c >= 'A' && c <= 'Z') c += 'a' - 'A';
            if (c != (unsigned char)"widget"[i]) break;
            i++;
        }
        if (i == 6) return 1;
    }
    return 0;
}

static int home_cell(plist_t cell, int folder_child, struct home_ids *ids)
{
    if (plist_get_node_type(cell) != PLIST_DICT) return OK;
    plist_dict_iter iter = NULL;
    plist_dict_new_iter(cell, &iter);
    if (!iter) return READ_ERROR;
    int widget = 0;
    for (;;) {
        char *key = NULL;
        plist_t value = NULL;
        plist_dict_next_item(cell, iter, &key, &value);
        if (!value) { free(key); break; }
        if (!key) { free(iter); return READ_ERROR; }
        widget = home_widget_key(key);
        free(key);
        if (widget) break;
    }
    free(iter);
    if (widget) return OK;
    int folder = 0;
    static const char *const types[] = {"iconType", "type"};
    for (unsigned i = 0; i < 2; i++) {
        plist_t type = plist_dict_get_item(cell, types[i]);
        if (!type) continue;
        const char *s = plist_text(type);
        if (!s || (strcmp(s, "application") && strcmp(s, "app") && strcmp(s, "folder"))) return OK;
        if (!strcmp(s, "folder")) folder = 1;
    }
    plist_t lists = plist_dict_get_item(cell, "iconLists");
    if (lists) {
        if (folder_child || plist_get_node_type(lists) != PLIST_ARRAY ||
            !plist_array_get_size(lists) || plist_array_get_size(lists) > 64) return OK;
        plist_t first = plist_array_get_item(lists, 0);
        if (plist_get_node_type(first) != PLIST_ARRAY || plist_array_get_size(first) > 256) return OK;
        int rows = home_rows(first);
        uint32_t count = plist_array_get_size(first);
        if (!rows) {
            if (count > 9) count = 9;
            /* A mixed row/flat first group is blank as a whole in Go. */
            for (uint32_t i = 0; i < count; i++)
                if (plist_get_node_type(plist_array_get_item(first, i)) == PLIST_ARRAY) return OK;
        } else if (count > 3) count = 3;
        for (uint32_t i = 0; i < count; i++) {
            plist_t row = rows ? plist_array_get_item(first, i) : first;
            uint32_t width = rows ? plist_array_get_size(row) : 1;
            if (width > 3) width = 3;
            for (uint32_t x = 0; x < width; x++) {
                int rc = home_cell(plist_array_get_item(row, rows ? x : i), 1, ids);
                if (rc) return rc;
            }
        }
        return OK;
    }
    if (folder) return OK;
    const char *id = plist_text(plist_dict_get_item(cell, "displayIdentifier"));
    if (!id || !valid_app_id(id)) return OK;
    for (unsigned i = 0; i < ids->count; i++) if (!strcmp(ids->id[i], id)) return OK;
    if (ids->count == HOME_ICONS) return LIMIT;
    ids->id[ids->count++] = id; /* Borrowed from the unmodified state. */
    return OK;
}

static int home_collect(plist_t state, struct home_ids *ids)
{
    if (plist_get_node_type(state) != PLIST_ARRAY || plist_array_get_size(state) < 2 ||
        plist_array_get_size(state) > 64) return READ_ERROR;
    for (uint32_t p = 0; p < plist_array_get_size(state); p++)
        if (!home_rows(plist_array_get_item(state, p))) return READ_ERROR;
    for (uint32_t p = 0; p < 2; p++) {
        plist_t page = plist_array_get_item(state, p);
        for (uint32_t y = 0; y < plist_array_get_size(page); y++) {
            plist_t row = plist_array_get_item(page, y);
            for (uint32_t x = 0; x < plist_array_get_size(row); x++) {
                int rc = home_cell(plist_array_get_item(row, x), 0, ids);
                if (rc) return rc;
            }
        }
    }
    return OK;
}

static plist_t home_base64(const char *data, size_t size)
{
    static const char table[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    if (size > HOME_WALLPAPER_BYTES) return NULL;
    size_t length = ((size + 2) / 3) * 4;
    char *encoded = malloc(length + 1);
    if (!encoded) return NULL;
    for (size_t i = 0, j = 0; i < size; i += 3) {
        size_t left = size - i;
        uint32_t v = (uint32_t)(unsigned char)data[i] << 16;
        if (left > 1) v |= (uint32_t)(unsigned char)data[i+1] << 8;
        if (left > 2) v |= (unsigned char)data[i+2];
        encoded[j++] = table[v >> 18];
        encoded[j++] = table[(v >> 12) & 63];
        encoded[j++] = left > 1 ? table[(v >> 6) & 63] : '=';
        encoded[j++] = left > 2 ? table[v & 63] : '=';
    }
    encoded[length] = 0;
    plist_t node = plist_new_string(encoded);
    free(encoded);
    return node;
}

/* Consume child on both success and failure. */
static int home_set(plist_t dict, const char *key, plist_t child)
{
    if (!child) return READ_ERROR;
    if (plist_dict_set_item(dict, key, child) == PLIST_ERR_SUCCESS) return OK;
    plist_free(child);
    return READ_ERROR;
}

/* Preserve Apple-epoch seconds and microseconds via the deprecated public API. */
static plist_t home_date_tag(plist_t date)
{
    int32_t seconds = 0, microseconds = 0;
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wdeprecated-declarations"
    plist_get_date_val(date, &seconds, &microseconds);
#pragma GCC diagnostic pop
    plist_t tag = plist_new_dict(), parts = plist_new_array();
    if (!tag || !parts) {
        if (tag) plist_free(tag);
        if (parts) plist_free(parts);
        return NULL;
    }
    if (home_set(tag, "$appleDate", parts)) { plist_free(tag); return NULL; }
    int32_t values[] = {seconds, microseconds};
    for (unsigned i = 0; i < 2; i++) {
        plist_t value = plist_new_int(values[i]);
        if (!value || plist_array_append_item(parts, value) != PLIST_ERR_SUCCESS) {
            if (value) plist_free(value);
            plist_free(tag);
            return NULL;
        }
    }
    return tag;
}

/* Replace only DATE children in an already validated tree, preserving every slot. */
static int home_dates(plist_t node)
{
    if (plist_get_node_type(node) == PLIST_ARRAY) {
        for (uint32_t i = 0; i < plist_array_get_size(node); i++) {
            plist_t child = plist_array_get_item(node, i);
            if (plist_get_node_type(child) == PLIST_DATE) {
                plist_t tag = home_date_tag(child);
                if (!tag) return READ_ERROR;
                if (plist_array_set_item(node, tag, i) != PLIST_ERR_SUCCESS) {
                    plist_free(tag);
                    return READ_ERROR;
                }
            } else {
                int rc = home_dates(child);
                if (rc) return rc;
            }
        }
    } else if (plist_get_node_type(node) == PLIST_DICT) {
        plist_dict_iter iter = NULL;
        plist_dict_new_iter(node, &iter);
        if (!iter) return READ_ERROR;
        int rc = OK;
        for (;;) {
            char *key = NULL;
            plist_t child = NULL;
            plist_dict_next_item(node, iter, &key, &child);
            if (!child) { free(key); break; }
            if (!key) { rc = READ_ERROR; break; }
            rc = plist_get_node_type(child) == PLIST_DATE ?
                home_set(node, key, home_date_tag(child)) : home_dates(child);
            free(key);
            if (rc) break;
        }
        free(iter);
        return rc;
    }
    return OK;
}

/* Every optional command owns a fresh connection and a short receive timeout. */
static int home_query(idevice_t device, lockdownd_client_t lockdown,
                      const char *command, plist_t *reply)
{
    lockdownd_service_descriptor_t service = NULL;
    property_list_service_client_t client = NULL;
    plist_t request = NULL;
    *reply = NULL;
    int rc = start_service(lockdown, SBSERVICES_SERVICE_NAME, &service);
    if (rc) goto done;
    rc = READ_ERROR;
    if (property_list_service_client_new(device, service, &client) != PROPERTY_LIST_SERVICE_E_SUCCESS ||
        !client) goto done;
    request = plist_new_dict();
    if (!request || home_set(request, "command", plist_new_string(command))) goto done;
    if (!strcmp(command, "getWallpaperPreviewImage") &&
        home_set(request, "wallpaperName", plist_new_string("homescreen"))) goto done;
    if (property_list_service_send_binary_plist(client, request) != PROPERTY_LIST_SERVICE_E_SUCCESS ||
        property_list_service_receive_plist_with_timeout(client, reply, 3000) != PROPERTY_LIST_SERVICE_E_SUCCESS ||
        plist_get_node_type(*reply) != PLIST_DICT) goto done;
    static const char *const error_keys[] = {"Error", "error"};
    for (unsigned i = 0; i < 2; i++) {
        plist_t error = plist_dict_get_item(*reply, error_keys[i]);
        if (!error) continue;
        const char *name = plist_text(error);
        static const char *const trust[] = {"InvalidConf", "PairingFailed", "PasswordProtected",
            "UserDeniedPairing", "PairingDialogResponsePending", "MissingHostID", "InvalidHostID",
            "MissingPairRecord", "InvalidPairRecord", "ServiceProhibited", "EscrowLocked"};
        for (unsigned j = 0; name && j < sizeof(trust)/sizeof(trust[0]); j++)
            if (!strcmp(name, trust[j])) rc = TRUST;
        goto done;
    }
    rc = OK;
 done:
    if (request) plist_free(request);
    if (client) property_list_service_client_free(client);
    if (service) lockdownd_service_descriptor_free(service);
    if (rc && *reply) { plist_free(*reply); *reply = NULL; }
    return rc;
}

static int home_wallpaper(idevice_t device, lockdownd_client_t lockdown,
                          plist_t root, size_t *bytes)
{
    static const char *const commands[] = {"getWallpaperPreviewImage", "getHomeScreenWallpaperPNGData"};
    for (unsigned i = 0; i < 2; i++) {
        plist_t reply = NULL;
        int rc = home_query(device, lockdown, commands[i], &reply);
        if (rc == TRUST) return rc;
        if (rc) continue;
        plist_t data = plist_dict_get_item(reply, "pngData");
        uint64_t size = 0;
        const char *png = plist_get_node_type(data) == PLIST_DATA ? plist_get_data_ptr(data, &size) : NULL;
        if (!png || size < 8 || size > HOME_WALLPAPER_BYTES || memcmp(png, "\x89PNG\r\n\x1a\n", 8)) {
            plist_free(reply);
            continue;
        }
        rc = home_budget(bytes, ((size_t)size + 2) / 3 * 4);
        if (!rc) rc = home_set(root, "wallpaper", home_base64(png, (size_t)size));
        plist_free(reply);
        return rc;
    }
    return OK;
}

static int home_dimension(plist_t node, uint64_t *value)
{
    if (plist_get_node_type(node) == PLIST_INT) {
        plist_get_uint_val(node, value);
        return *value > 0 && *value <= 16384;
    }
    if (plist_get_node_type(node) == PLIST_REAL) {
        double real = 0;
        plist_get_real_val(node, &real);
        if (!isfinite(real) || real <= 0 || real > 16384) return 0;
        *value = (uint64_t)real;
        return real == (double)*value;
    }
    return 0;
}

static int home_screen(idevice_t device, lockdownd_client_t lockdown,
                       plist_t root, unsigned *nodes, size_t *bytes)
{
    plist_t reply = NULL, screen = NULL;
    int rc = home_query(device, lockdown, "getHomeScreenIconMetrics", &reply);
    if (rc) return rc == TRUST ? TRUST : OK;
    rc = home_validate(reply, 1, nodes, bytes); /* Include the entire raw metrics reply. */
    if (rc) { if (rc != LIMIT) rc = OK; goto done; }
    uint64_t width = 0, height = 0;
    if (!home_dimension(plist_dict_get_item(reply, "homeScreenWidth"), &width) ||
        !home_dimension(plist_dict_get_item(reply, "homeScreenHeight"), &height)) goto done;
    rc = READ_ERROR;
    screen = plist_new_dict();
    if (!screen || home_set(screen, "width", plist_new_uint(width)) ||
        home_set(screen, "height", plist_new_uint(height))) goto done;
    --*nodes; /* Replace the already reserved screen=null node. */
    rc = home_validate(screen, 1, nodes, bytes);
    if (!rc) { rc = home_set(root, "screen", screen); screen = NULL; }
 done:
    if (screen) plist_free(screen);
    plist_free(reply);
    return rc;
}

static int home_preview(idevice_t device, lockdownd_client_t lockdown)
{
    lockdownd_service_descriptor_t service = NULL;
    sbservices_client_t client = NULL;
    plist_t state = NULL, root = NULL, entry = NULL;
    char *png = NULL, *json = NULL;
    uint64_t size = 0;
    uint32_t json_size = 0;
    struct home_ids ids = {0};
    unsigned nodes = 4; /* Envelope, wallpaper, screen=null and icons array. */
    size_t bytes = 128;
    int rc = start_service(lockdown, SBSERVICES_SERVICE_NAME, &service);
    if (rc) goto done;
    if (sbservices_client_new(device, service, &client) != SBSERVICES_E_SUCCESS || !client) {
        rc = CONNECTION; goto done;
    }
    rc = READ_ERROR;
    /* Version 1 supplies actual rows. Version 2 can be flat: never guess columns. */
    if (sbservices_get_icon_state(client, &state, "1") != SBSERVICES_E_SUCCESS || !state) goto done;
    rc = home_validate(state, 1, &nodes, &bytes);
    if (!rc) rc = home_dates(state);
    if (rc) goto done;
    /* Recheck the whole state after DATE tags add three nodes and two levels. */
    nodes = 4; bytes = 128;
    rc = home_validate(state, 1, &nodes, &bytes);
    if (!rc) rc = home_collect(state, &ids);
    if (rc) goto done;
    if (nodes + 3 * ids.count > HOME_NODES) { rc = LIMIT; goto done; }
    nodes += 3 * ids.count;
    rc = READ_ERROR;
    if (!ids.count) goto done;
    root = plist_new_dict();
    /* Leave optional fields null unless their own service replies validate. */
    if (!root || home_set(root, "wallpaper", plist_new_null()) ||
        home_set(root, "screen", plist_new_null())) goto done;
    int attached = home_set(root, "state", state);
    state = NULL;
    if (attached) goto done;
    plist_t icons = plist_new_array();
    if (home_set(root, "icons", icons)) goto done;
    for (unsigned i = 0; i < ids.count; i++) {
        size = 0;
        sbservices_error_t e = sbservices_get_icon_pngdata(client, ids.id[i], &png, &size);
        if (e != SBSERVICES_E_SUCCESS) {
            free(png); png = NULL;
            break; /* Transport may be dead: never issue another request on it. */
        }
        if (!png || size < 8 || size > MAX_ICON_BYTES || memcmp(png, "\x89PNG\r\n\x1a\n", 8)) {
            free(png); png = NULL;
            continue; /* Do not replace a missing image or collapse its slot. */
        }
        rc = home_budget(&bytes, ((size_t)size + 2) / 3 * 4 + strlen(ids.id[i]) + 64);
        if (rc) goto done;
        rc = READ_ERROR;
        entry = plist_new_dict();
        if (!entry || home_set(entry, "id", plist_new_string(ids.id[i])) ||
            home_set(entry, "png", home_base64(png, (size_t)size))) goto done;
        free(png); png = NULL;
        if (plist_array_append_item(icons, entry) != PLIST_ERR_SUCCESS) goto done;
        entry = NULL;
    }
    if (!plist_array_get_size(icons)) goto done;
    sbservices_client_free(client); client = NULL;
    lockdownd_service_descriptor_free(service); service = NULL;
    rc = home_wallpaper(device, lockdown, root, &bytes);
    if (!rc) rc = home_screen(device, lockdown, root, &nodes, &bytes);
    if (rc) goto done;
    rc = READ_ERROR;
    if (plist_to_json(root, &json, &json_size, 0) != PLIST_ERR_SUCCESS || !json) goto done;
    while (json_size && (json[json_size-1] == '\n' || json[json_size-1] == '\r')) json_size--;
    if (json_size >= HOME_JSON_BYTES) { rc = LIMIT; goto done; } /* Include newline. */
    if (fwrite(json, 1, json_size, stdout) == json_size && fputc('\n', stdout) != EOF &&
        fflush(stdout) == 0) rc = OK;
 done:
    if (json) plist_mem_free(json);
    free(png);
    if (entry) plist_free(entry);
    if (root) plist_free(root);
    if (state) plist_free(state);
    if (client) sbservices_client_free(client);
    if (service) lockdownd_service_descriptor_free(service);
    return rc;
}

int main(int argc, char **argv)
{
    if (signal(SIGPIPE, SIG_IGN) == SIG_ERR) return fail(READ_ERROR);
    if (argc == 2 && strcmp(argv[1], "--help") == 0) {
        if (puts("Usage: idevicemedia -u UDID [-n] list | stat path | read path offset length\n"
                 "       idevicemedia -u UDID [-n] apps | app-icon APP | home-preview\n"
                 "       idevicemedia -u UDID [-n] app-list APP PATH | app-stat APP PATH | app-read APP PATH OFFSET LENGTH\n"
                 "Read-only DCIM (not Photos) and shared app Documents; app-list accepts empty PATH.\n"
                 "Existing trust required; no pairing. No writes or container vending.\n"
                 "No atomic NOFOLLOW/snapshot. Accept output only on exit 0; parent sets deadline.") < 0 ||
            fflush(stdout) != 0) return fail(READ_ERROR);
        return OK;
    }
    struct request r;
    int rc = parse_request(argc, argv, &r);
    if (rc) return fail(rc);
    idevice_t device = NULL;
    lockdownd_client_t lockdown = NULL;
    lockdownd_service_descriptor_t service = NULL;
    afc_client_t afc = NULL;
    int saved_stderr = silence_library_stderr();
    if (saved_stderr < 0) return fail(READ_ERROR);
    /* Disable diagnostics as well as suppressing unconditional library output. */
    plist_set_debug(0);
    idevice_set_debug_level(0);
    libusbmuxd_set_debug_level(-1);
    if (idevice_new_with_options(&device, r.udid, r.options) != IDEVICE_E_SUCCESS) {
        rc = CONNECTION;
        goto done;
    }
    rc = existing_session(device, r.udid, &lockdown);
    if (rc) goto done;
    if (!strcmp(r.operation, "home-preview")) {
        rc = home_preview(device, lockdown);
        goto done;
    }
    if (r.app || !strcmp(r.operation, "apps")) {
        rc = app_catalog(device, lockdown, r.app);
        if (!rc && r.app)
            rc = !strcmp(r.operation, "app-icon") ? app_icon(device, lockdown, r.app) :
                app_documents(device, lockdown, &r);
        goto done;
    }
    lockdownd_error_t e = lockdownd_start_service(lockdown, AFC_SERVICE_NAME, &service);
    if (e != LOCKDOWN_E_SUCCESS) { rc = lockdown_status(e); goto done; }
    if (!service || !service->port || afc_client_new(device, service, &afc) != AFC_E_SUCCESS) {
        rc = CONNECTION;
        goto done;
    }
    rc = strcmp(r.operation, "list") == 0 ? list_media(afc) : read_or_stat(afc, &r);
 done:
    if (afc) afc_client_free(afc);
    if (service) lockdownd_service_descriptor_free(service);
    if (lockdown) lockdownd_client_free(lockdown);
    if (device) idevice_free(device);
    fflush(stderr);
    if (dup2(saved_stderr, STDERR_FILENO) < 0) rc = READ_ERROR;
    close(saved_stderr);
    clearerr(stderr);
    return rc ? fail(rc) : OK;
}
