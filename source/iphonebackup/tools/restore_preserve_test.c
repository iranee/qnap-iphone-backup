/* Include the REAL pinned, patched CLI. No device/NAS/network is involved.
 * Run via tools/build-native.sh --restore-preserve-only in the musl build root. */
#include <stdio.h>
#include <unistd.h>
static int test_remove(const char *);
static ssize_t test_write(int, const void *, size_t);
static int test_fsync(int);
#define main upstream_backup_main
#define mobilebackup2_send_status_response test_status
#define mobilebackup2_send_raw test_send_raw
#define mobilebackup2_receive_raw test_receive_raw
#define idevice_new_with_options test_new_device
#define idevice_free test_device_free
#define idevice_get_device_version test_device_version
#define lockdownd_client_new_with_handshake test_handshake
#define lockdownd_start_service test_start_service
#define lockdownd_start_service_with_escrow_bag test_start_service_escrow
#define np_client_new test_np_new
#define afc_client_new test_afc_new
#define mobilebackup2_client_new test_mb_new
#define mobilebackup2_version_exchange test_exchange
#define mobilebackup2_send_request test_request
#define mobilebackup2_receive_message test_message
#define lockdownd_get_value test_value
#define lockdownd_client_free test_lockdown_free
#define np_client_free test_np_free
#define np_observe_notifications test_np_observe
#define np_set_notify_callback test_np_callback
#define np_post_notification test_np_post
#define afc_client_free test_afc_free
#define afc_file_open test_afc_open
#define afc_get_file_info_plist test_afc_info
#define afc_remove_path test_afc_remove
#define mobilebackup2_client_free test_mb_free
#define remove test_remove
#define write test_write
#define fsync test_fsync
#include "idevicebackup2.c"
#undef main
#undef mobilebackup2_send_status_response
#undef mobilebackup2_send_raw
#undef mobilebackup2_receive_raw
#undef idevice_new_with_options
#undef idevice_free
#undef idevice_get_device_version
#undef lockdownd_client_new_with_handshake
#undef lockdownd_start_service
#undef lockdownd_start_service_with_escrow_bag
#undef np_client_new
#undef afc_client_new
#undef mobilebackup2_client_new
#undef mobilebackup2_version_exchange
#undef mobilebackup2_send_request
#undef mobilebackup2_receive_message
#undef lockdownd_get_value
#undef lockdownd_client_free
#undef np_client_free
#undef np_observe_notifications
#undef np_set_notify_callback
#undef np_post_notification
#undef afc_client_free
#undef afc_file_open
#undef afc_get_file_info_plist
#undef afc_remove_path
#undef mobilebackup2_client_free
#undef remove
#undef write
#undef fsync
#include <assert.h>
#include <sys/resource.h>

static unsigned statuses, device_calls, deletes, checks;
static int last_status, fail_write, fail_sync, fail_status, short_send;
static int cli_mode, cli_step, request_count;
static unsigned char wire[65536], sent_wire[65536];
static size_t wire_size, wire_pos, sent_size;
static plist_t last_response;
#define CHECK(expr) do { checks++; if (!(expr)) { fprintf(stderr,"FAIL line %d: %s (errno=%d)\n",__LINE__,#expr,errno); abort(); } } while (0)

/* Real EMFILE without allocating thousands of descriptors; restore after each test. */
static struct rlimit saved_nofile;
static void exhaust_descriptors(void)
{
    CHECK(getrlimit(RLIMIT_NOFILE,&saved_nofile)==0);
    struct rlimit limit=saved_nofile; limit.rlim_cur=0;
    CHECK(setrlimit(RLIMIT_NOFILE,&limit)==0);
}
static void restore_descriptors(void)
{ CHECK(setrlimit(RLIMIT_NOFILE,&saved_nofile)==0); }

mobilebackup2_error_t test_status(mobilebackup2_client_t c, int code, const char *desc, plist_t data)
{
    (void)c; (void)desc; statuses++; last_status=code;
    plist_free(last_response); last_response=data?plist_copy(data):NULL;
    return fail_status ? MOBILEBACKUP2_E_MUX_ERROR : MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_send_raw(mobilebackup2_client_t c, const char *p, uint32_t n, uint32_t *done)
{
    (void)c; CHECK(sent_size+n<=sizeof(sent_wire));
    memcpy(sent_wire+sent_size,p,n); sent_size+=n; *done=short_send?0:n;
    return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_receive_raw(mobilebackup2_client_t c, char *p, uint32_t n, uint32_t *done)
{
    (void)c;
    if (n>wire_size-wire_pos) n=wire_size-wire_pos;
    /* Force partial transport reads, including split length prefixes. */
    if (n>7) n=7;
    memcpy(p,wire+wire_pos,n); wire_pos+=n; *done=n;
    return n?MOBILEBACKUP2_E_SUCCESS:MOBILEBACKUP2_E_MUX_ERROR;
}
idevice_error_t test_new_device(idevice_t *d, const char *id, enum idevice_options opts)
{ (void)id; (void)opts; device_calls++; *d=cli_mode?(idevice_t)(uintptr_t)1:NULL; return cli_mode?IDEVICE_E_SUCCESS:IDEVICE_E_NO_DEVICE; }
idevice_error_t test_device_free(idevice_t d) { (void)d; return IDEVICE_E_SUCCESS; }
unsigned int test_device_version(idevice_t d) { (void)d; return 0x120000; }
lockdownd_error_t test_handshake(idevice_t d, lockdownd_client_t *c, const char *label)
{ (void)d; (void)label; *c=(lockdownd_client_t)(uintptr_t)1; return LOCKDOWN_E_SUCCESS; }
/* 不提供设备属性，结果与原先空句柄时相同 */
lockdownd_error_t test_value(lockdownd_client_t c, const char *domain, const char *key, plist_t *p)
{ (void)c; (void)domain; (void)key; (void)p; return LOCKDOWN_E_INVALID_ARG; }
lockdownd_error_t test_start_service(lockdownd_client_t c, const char *id, lockdownd_service_descriptor_t *s)
{ (void)c; (void)id; *s=calloc(1,sizeof(**s)); CHECK(*s); (*s)->port=1; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t test_start_service_escrow(lockdownd_client_t c, const char *id, lockdownd_service_descriptor_t *s)
{ return test_start_service(c,id,s); }
np_error_t test_np_new(idevice_t d, lockdownd_service_descriptor_t s, np_client_t *c)
{ (void)d; (void)s; *c=(np_client_t)(uintptr_t)1; return NP_E_SUCCESS; }
afc_error_t test_afc_new(idevice_t d, lockdownd_service_descriptor_t s, afc_client_t *c)
{ (void)d; (void)s; *c=(afc_client_t)(uintptr_t)1; return AFC_E_SUCCESS; }
mobilebackup2_error_t test_mb_new(idevice_t d, lockdownd_service_descriptor_t s, mobilebackup2_client_t *c)
{ (void)d; (void)s; *c=(mobilebackup2_client_t)(uintptr_t)1; return MOBILEBACKUP2_E_SUCCESS; }
/* 上游初始化要求各句柄非空，这里给占位值，并替换会用到它们的调用 */
lockdownd_error_t test_lockdown_free(lockdownd_client_t c) { (void)c; return LOCKDOWN_E_SUCCESS; }
np_error_t test_np_free(np_client_t c) { (void)c; return NP_E_SUCCESS; }
np_error_t test_np_observe(np_client_t c, const char **names) { (void)c; (void)names; return NP_E_SUCCESS; }
np_error_t test_np_callback(np_client_t c, np_notify_cb_t cb, void *data) { (void)c; (void)cb; (void)data; return NP_E_SUCCESS; }
np_error_t test_np_post(np_client_t c, const char *name) { (void)c; (void)name; return NP_E_SUCCESS; }
afc_error_t test_afc_free(afc_client_t c) { (void)c; return AFC_E_SUCCESS; }
/* 不模拟设备上的文件，同步锁句柄保持 0，主流程仍走原来的无锁路径 */
afc_error_t test_afc_open(afc_client_t c, const char *name, afc_file_mode_t mode, uint64_t *handle)
{ (void)c; (void)name; (void)mode; (void)handle; return AFC_E_OBJECT_NOT_FOUND; }
afc_error_t test_afc_info(afc_client_t c, const char *path, plist_t *p) { (void)c; (void)path; *p=NULL; return AFC_E_OBJECT_NOT_FOUND; }
afc_error_t test_afc_remove(afc_client_t c, const char *path) { (void)c; (void)path; return AFC_E_OBJECT_NOT_FOUND; }
mobilebackup2_error_t test_mb_free(mobilebackup2_client_t c) { (void)c; return MOBILEBACKUP2_E_SUCCESS; }
mobilebackup2_error_t test_exchange(mobilebackup2_client_t c, double versions[], char count, double *version)
{ (void)c; (void)versions; (void)count; *version=2.1; return MOBILEBACKUP2_E_SUCCESS; }
mobilebackup2_error_t test_request(mobilebackup2_client_t c, const char *req, const char *target, const char *source, plist_t options)
{ (void)c; (void)target; (void)source; (void)options; CHECK(!strcmp(req,"Restore")); request_count++; return MOBILEBACKUP2_E_SUCCESS; }
mobilebackup2_error_t test_message(mobilebackup2_client_t c, plist_t *m, char **id)
{
    (void)c; *m=plist_new_array();
    if (cli_mode==2 && cli_step++==0) {
        /* Force actual quarantine rename failure in the real main dispatch. */
        CHECK(close(iosbk_preserve_quarantine_fd)==0); iosbk_preserve_quarantine_fd=-1;
        *id=strdup("DLMessageRemoveItems");
        plist_array_append_item(*m,plist_new_string(*id));
        plist_t names=plist_new_array(); plist_array_append_item(names,plist_new_string("sourceUDID/to"));
        plist_array_append_item(*m,names);
    } else if (cli_mode==3 && cli_step++==0) {
        *id=strdup("DLContentsOfDirectory");
        plist_array_append_item(*m,plist_new_string(*id));
        plist_array_append_item(*m,plist_new_string(""));
        exhaust_descriptors();
    } else {
        *id=strdup("DLMessageProcessMessage");
        plist_array_append_item(*m,plist_new_string(*id));
        plist_t data=plist_new_dict(); plist_dict_set_item(data,"ErrorCode",plist_new_uint(0));
        plist_array_append_item(*m,data);
    }
    return MOBILEBACKUP2_E_SUCCESS;
}
int test_remove(const char *path)
{
    deletes++;
    int ret=syscall(SYS_unlinkat,AT_FDCWD,path,0);
    if (ret<0 && errno==EISDIR) ret=syscall(SYS_unlinkat,AT_FDCWD,path,AT_REMOVEDIR);
    return ret;
}
ssize_t test_write(int fd, const void *p, size_t n)
{
    if (fail_write) { errno=ENOSPC; return -1; }
    return syscall(SYS_write,fd,p,n);
}
int test_fsync(int fd)
{
    if (fail_sync) { errno=EIO; return -1; }
    return syscall(SYS_fsync,fd);
}

static char sandbox[PATH_MAX], root[PATH_MAX], outside[PATH_MAX];
static void reset_failure(void)
{
    iosbk_preserve_error=0; quit_flag=0; statuses=0; last_status=123;
    fail_write=fail_sync=fail_status=short_send=0;
    wire_pos=wire_size=sent_size=0;
}
static void put_at(int dir, const char *path, const char *text, mode_t mode)
{
    int fd=openat(dir,path,O_WRONLY|O_CREAT|O_EXCL,mode);
    CHECK(fd>=0); CHECK(syscall(SYS_write,fd,text,strlen(text))==(ssize_t)strlen(text)); CHECK(close(fd)==0);
}
static int exists_at(int fd, const char *name)
{ struct stat st; return fstatat(fd,name,&st,AT_SYMLINK_NOFOLLOW)==0; }
static void content_at(int dir, const char *path, const char *text)
{
    char buf[256]={0}; int fd=openat(dir,path,O_RDONLY|O_NOFOLLOW);
    CHECK(fd>=0); ssize_t n=read(fd,buf,sizeof(buf)); CHECK(n==(ssize_t)strlen(text)); CHECK(!memcmp(buf,text,n)); close(fd);
}
static void mode_at(int dir, const char *path, mode_t mode)
{ struct stat st; CHECK(fstatat(dir,path,&st,AT_SYMLINK_NOFOLLOW)==0); CHECK((st.st_mode&0777)==mode); }
static void saved(uint64_t sequence, const char *suffix, const char *text)
{
    char name[256]; snprintf(name,sizeof(name),"%020llu%s",(unsigned long long)sequence,suffix);
    content_at(iosbk_preserve_quarantine_fd,name,text);
}
static plist_t message(const char *id, plist_t a, plist_t b)
{
    plist_t m=plist_new_array(); plist_array_append_item(m,plist_new_string(id));
    if (a) plist_array_append_item(m,a);
    if (b) plist_array_append_item(m,b);
    return m;
}
static int dispatch(plist_t m)
{
    int count=0;
    CHECK(iosbk_preserve_dispatch(NULL,m,plist_get_string_ptr(plist_array_get_item(m,0),NULL),&count)==1);
    plist_free(m); return count;
}
static void remove_message(const char *name)
{
    plist_t a=plist_new_array(); plist_array_append_item(a,plist_new_string(name));
    dispatch(message("DLMessageRemoveItems",a,NULL));
}
static void move_message(const char *a, const char *b)
{
    plist_t d=plist_new_dict(); plist_dict_set_item(d,a,plist_new_string(b));
    dispatch(message("DLMessageMoveFiles",d,NULL));
}
static void wire_bytes(const void *p, size_t n)
{ CHECK(wire_size+n<=sizeof(wire)); memcpy(wire+wire_size,p,n); wire_size+=n; }
static void wire_u32(uint32_t v)
{ v=htobe32(v); wire_bytes(&v,4); }
static void wire_name(const char *s)
{ wire_u32(strlen(s)); wire_bytes(s,strlen(s)); }
static void wire_frame(unsigned char code, const char *data)
{ wire_u32(strlen(data)+1); wire_bytes(&code,1); wire_bytes(data,strlen(data)); }
static void upload_wire(const char *path, const char *data, int complete)
{
    wire_name("/private/device/display/path"); wire_name(path);
    wire_frame(CODE_FILE_DATA,data);
    if (complete) { wire_frame(CODE_ERROR_REMOTE,""); wire_u32(0); }
}

int main(void)
{
    umask(0);
    char tmp[]="/tmp/restore-preserve-test-XXXXXX";
    CHECK(mkdtemp(tmp)!=NULL); snprintf(sandbox,sizeof(sandbox),"%s",tmp);
    snprintf(root,sizeof(root),"%s/rst-id",tmp); snprintf(outside,sizeof(outside),"%s/outside",tmp);
    CHECK(mkdir(root,0755)==0); CHECK(mkdir(outside,0755)==0);
    int out=open(outside,O_RDONLY|O_DIRECTORY); CHECK(out>=0);
    put_at(out,"sentinel","outside-original",0640);
    unsetenv("IOSBACKUP_RESTORE_PRESERVE"); CHECK(!iosbk_preserve_requested(CMD_RESTORE));
    setenv("IOSBACKUP_RESTORE_PRESERVE","true",1); CHECK(!iosbk_preserve_requested(CMD_RESTORE));
    setenv("IOSBACKUP_RESTORE_PRESERVE","1",1); CHECK(iosbk_preserve_requested(CMD_RESTORE));
    CHECK(!iosbk_preserve_requested(CMD_BACKUP)); CHECK(!iosbk_preserve_requested(CMD_UNBACK));
    iosbk_preserve_enabled=1;
    /* A hostile umask must not change the required mode of NEW objects. */
    umask(0077); CHECK(iosbk_preserve_init(root)==0); umask(0);
    struct stat st, parentst;
    CHECK(fstat(iosbk_preserve_quarantine_fd,&st)==0 && (st.st_mode&0777)==0755);
    CHECK(fstatat(iosbk_preserve_quarantine_fd,"..",&st,0)==0);
    CHECK(stat(root,&parentst)==0 && st.st_ino==parentst.st_ino);
    CHECK(mkdirat(iosbk_preserve_root_fd,"sourceUDID",0755)==0);
    int r=iosbk_preserve_root_fd;
    put_at(r,"sourceUDID/remove","keep-file",0640);
    uint64_t seq=iosbk_preserve_sequence;
    remove_message("sourceUDID/remove"); CHECK(last_status==0 && statuses==1 && plist_get_node_type(last_response)==PLIST_DICT);
    CHECK(!exists_at(r,"sourceUDID/remove")); saved(++seq,"","keep-file");
    char slot[32]; snprintf(slot,sizeof(slot),"%020llu",(unsigned long long)seq); mode_at(iosbk_preserve_quarantine_fd,slot,0640);
    CHECK(mkdirat(r,"sourceUDID/tree",0750)==0); CHECK(mkdirat(r,"sourceUDID/tree/sub",0700)==0);
    put_at(r,"sourceUDID/tree/sub/file","keep-tree",0600);
    CHECK(symlinkat(outside,r,"sourceUDID/tree/outside-link")==0);
    reset_failure(); remove_message("sourceUDID/tree"); CHECK(last_status==0); saved(++seq,"/sub/file","keep-tree");
    content_at(out,"sentinel","outside-original");
    reset_failure(); remove_message("sourceUDID/nonexistent"); CHECK(last_status==0);
    reset_failure(); remove_message("sourceUDID/tree/sub/file"); CHECK(last_status==0 && !iosbk_preserve_error);

    put_at(r,"sourceUDID/from","new",0600); put_at(r,"sourceUDID/to","old",0640);
    reset_failure(); move_message("sourceUDID/from","sourceUDID/to"); CHECK(last_status==0);
    saved(++seq,"","old"); content_at(r,"sourceUDID/to","new"); mode_at(r,"sourceUDID/to",0600);
    CHECK(!exists_at(r,"sourceUDID/from"));
    CHECK(mkdirat(r,"sourceUDID/fromdir",0755)==0); put_at(r,"sourceUDID/fromdir/a","move-tree",0600);
    CHECK(mkdirat(r,"sourceUDID/todir",0755)==0); put_at(r,"sourceUDID/todir/b","old-tree",0640);
    reset_failure(); move_message("sourceUDID/fromdir","sourceUDID/todir"); CHECK(last_status==0);
    saved(++seq,"/b","old-tree"); content_at(r,"sourceUDID/todir/a","move-tree");
    reset_failure(); move_message("sourceUDID/missing","sourceUDID/to"); CHECK(last_status!=0 && iosbk_preserve_error);
    content_at(r,"sourceUDID/to","new"); CHECK(iosbk_preserve_sequence==seq);

    put_at(r,"sourceUDID/upload","upload-old",0644);
    reset_failure(); upload_wire("sourceUDID/upload","upload-new",1);
    CHECK(dispatch(message("DLMessageUploadFiles",NULL,NULL))==1); CHECK(last_status==0 && wire_pos==wire_size && plist_get_node_type(last_response)==PLIST_DICT);
    saved(++seq,"","upload-old"); content_at(r,"sourceUDID/upload","upload-new"); mode_at(r,"sourceUDID/upload",0755);
    reset_failure(); wire_name("display"); wire_name("sourceUDID/empty"); wire_frame(CODE_SUCCESS,""); wire_u32(0);
    CHECK(dispatch(message("DLMessageUploadFiles",NULL,NULL))==1 && last_status==0); content_at(r,"sourceUDID/empty","");
    reset_failure(); upload_wire("sourceUDID/upload","partial",0);
    CHECK(dispatch(message("DLMessageUploadFiles",NULL,NULL))==0 && last_status!=0); saved(++seq,"","upload-new"); content_at(r,"sourceUDID/upload","partial");
    reset_failure(); upload_wire("sourceUDID/upload","disk-full",1); fail_write=1;
    CHECK(dispatch(message("DLMessageUploadFiles",NULL,NULL))==0 && last_status!=0 && iosbk_preserve_error==ENOSPC);
    fail_write=0; saved(++seq,"","partial"); content_at(r,"sourceUDID/upload","");
    reset_failure(); upload_wire("sourceUDID/upload","flush-error",1); fail_sync=1;
    CHECK(dispatch(message("DLMessageUploadFiles",NULL,NULL))==0 && last_status!=0); fail_sync=0;
    saved(++seq,"",""); content_at(r,"sourceUDID/upload","flush-error");

    put_at(r,"sourceUDID/copy-src","copy-new",0600); put_at(r,"sourceUDID/copy-dst","copy-old",0600);
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-src"),plist_new_string("sourceUDID/copy-dst")));
    CHECK(last_status==0); saved(++seq,"","copy-old"); content_at(r,"sourceUDID/copy-dst","copy-new"); mode_at(r,"sourceUDID/copy-dst",0755);
    CHECK(mkdirat(r,"sourceUDID/copy-tree",0755)==0); CHECK(mkdirat(r,"sourceUDID/copy-tree/sub",0755)==0);
    put_at(r,"sourceUDID/copy-tree/sub/a","nested",0600);
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string("sourceUDID/todir")));
    CHECK(last_status==0); content_at(r,"sourceUDID/todir/a","move-tree"); content_at(r,"sourceUDID/todir/sub/a","nested");
    CHECK(iosbk_preserve_sequence==seq);

    /* Nested merges keep target-only entries and the SAME existing directories/modes.
     * Only the conflicting regular file is quarantined, not either directory. */
    CHECK(mkdirat(r,"sourceUDID/merge-tree",0710)==0);
    CHECK(mkdirat(r,"sourceUDID/merge-tree/sub",0700)==0);
    CHECK(mkdirat(r,"sourceUDID/merge-tree/only-dir",0750)==0);
    put_at(r,"sourceUDID/merge-tree/only-dir/keep","target-only-tree",0640);
    put_at(r,"sourceUDID/merge-tree/only","target-only-root",0640);
    put_at(r,"sourceUDID/merge-tree/sub/only","target-only-nested",0600);
    put_at(r,"sourceUDID/merge-tree/sub/a","nested-old",0620);
    struct stat merge_root, merge_sub, merged;
    CHECK(fstatat(r,"sourceUDID/merge-tree",&merge_root,AT_SYMLINK_NOFOLLOW)==0);
    CHECK(fstatat(r,"sourceUDID/merge-tree/sub",&merge_sub,AT_SYMLINK_NOFOLLOW)==0);
    CHECK(mkdirat(r,"sourceUDID/copy-tree/sub/deep",0700)==0);
    put_at(r,"sourceUDID/copy-tree/sub/deep/new","deep-new",0600);
    reset_failure(); umask(0077);
    dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string("sourceUDID/merge-tree")));
    umask(0);
    CHECK(last_status==0 && statuses==1 && !iosbk_preserve_error);
    saved(++seq,"","nested-old"); CHECK(iosbk_preserve_sequence==seq);
    snprintf(slot,sizeof(slot),"%020llu",(unsigned long long)seq); mode_at(iosbk_preserve_quarantine_fd,slot,0620);
    content_at(r,"sourceUDID/merge-tree/only","target-only-root");
    content_at(r,"sourceUDID/merge-tree/only-dir/keep","target-only-tree");
    content_at(r,"sourceUDID/merge-tree/sub/only","target-only-nested");
    content_at(r,"sourceUDID/merge-tree/sub/a","nested");
    content_at(r,"sourceUDID/merge-tree/sub/deep/new","deep-new");
    content_at(r,"sourceUDID/copy-tree/sub/a","nested"); mode_at(r,"sourceUDID/copy-tree/sub/a",0600);
    mode_at(r,"sourceUDID/merge-tree",0710); mode_at(r,"sourceUDID/merge-tree/sub",0700);
    mode_at(r,"sourceUDID/merge-tree/only-dir",0750); mode_at(r,"sourceUDID/merge-tree/sub/only",0600);
    mode_at(r,"sourceUDID/merge-tree/sub/a",0755); mode_at(r,"sourceUDID/merge-tree/sub/deep",0755);
    CHECK(fstatat(r,"sourceUDID/merge-tree",&merged,AT_SYMLINK_NOFOLLOW)==0 && merged.st_ino==merge_root.st_ino && merged.st_dev==merge_root.st_dev);
    CHECK(fstatat(r,"sourceUDID/merge-tree/sub",&merged,AT_SYMLINK_NOFOLLOW)==0 && merged.st_ino==merge_sub.st_ino && merged.st_dev==merge_sub.st_dev);

    /* Directory copy creates all missing ancestors, but ordinary file copy does not. */
    reset_failure(); umask(0077);
    dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string("sourceUDID/copy-parents/one/two/dest")));
    umask(0);
    CHECK(last_status==0 && !iosbk_preserve_error && iosbk_preserve_sequence==seq);
    mode_at(r,"sourceUDID/copy-parents",0755); mode_at(r,"sourceUDID/copy-parents/one",0755);
    mode_at(r,"sourceUDID/copy-parents/one/two",0755); mode_at(r,"sourceUDID/copy-parents/one/two/dest",0755);
    content_at(r,"sourceUDID/copy-parents/one/two/dest/sub/a","nested");
    content_at(r,"sourceUDID/copy-parents/one/two/dest/sub/deep/new","deep-new");
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-src"),plist_new_string("sourceUDID/file-parents/one/dest")));
    CHECK(last_status!=0 && iosbk_preserve_error==ENOENT && !exists_at(r,"sourceUDID/file-parents"));
    content_at(r,"sourceUDID/copy-src","copy-new"); CHECK(iosbk_preserve_sequence==seq);
    CHECK(symlinkat(outside,r,"sourceUDID/copy-parents/one/link")==0);
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string("sourceUDID/copy-parents/one/link/missing/dest")));
    CHECK(last_status!=0 && iosbk_preserve_error && !exists_at(out,"missing"));
    CHECK(iosbk_preserve_sequence==seq); content_at(out,"sentinel","outside-original");
    /* A directory destination must itself be a real directory, not a link/special/file. */
    CHECK(symlinkat(outside,r,"sourceUDID/copy-dir-link")==0);
    CHECK(mkfifoat(r,"sourceUDID/copy-dir-fifo",0640)==0);
    const char *notdirs[]={"sourceUDID/copy-dir-link","sourceUDID/copy-dir-fifo","sourceUDID/copy-dst"};
    for (size_t i=0;i<3;i++) {
        reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string(notdirs[i])));
        CHECK(last_status!=0 && iosbk_preserve_error && iosbk_preserve_sequence==seq);
        CHECK(exists_at(r,notdirs[i]));
    }
    content_at(out,"sentinel","outside-original"); content_at(r,"sourceUDID/copy-dst","copy-new");
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-dir-link"),plist_new_string("sourceUDID/link-parents/one/dest")));
    CHECK(last_status!=0 && iosbk_preserve_error && !exists_at(r,"sourceUDID/link-parents"));
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/missing"),plist_new_string("sourceUDID/copy-dst")));
    CHECK(last_status!=0); content_at(r,"sourceUDID/copy-dst","copy-new"); CHECK(iosbk_preserve_sequence==seq);

    reset_failure(); fail_write=1;
    dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-src"),plist_new_string("sourceUDID/copy-dst")));
    CHECK(last_status!=0 && iosbk_preserve_error==ENOSPC); fail_write=0;
    saved(++seq,"","copy-new"); content_at(r,"sourceUDID/copy-dst","");
    CHECK(symlinkat(outside,r,"sourceUDID/copy-tree/sub/link")==0);
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string("sourceUDID/copy-links")));
    CHECK(last_status!=0 && iosbk_preserve_error); content_at(out,"sentinel","outside-original");

    /* Hardlinked originals are isolated, not truncated through another name. */
    CHECK(linkat(out,"sentinel",r,"sourceUDID/hardlink",0)==0);
    reset_failure(); upload_wire("sourceUDID/hardlink","replacement",1);
    CHECK(dispatch(message("DLMessageUploadFiles",NULL,NULL))==1 && last_status==0);
    saved(++seq,"","outside-original"); content_at(out,"sentinel","outside-original"); mode_at(out,"sentinel",0640);

    /* Quarantine failure must preserve target AND source and send error. */
    int q=iosbk_preserve_quarantine_fd; iosbk_preserve_quarantine_fd=-1;
    reset_failure(); remove_message("sourceUDID/to"); CHECK(last_status!=0); content_at(r,"sourceUDID/to","new");
    reset_failure(); move_message("sourceUDID/copy-src","sourceUDID/to"); CHECK(last_status!=0);
    content_at(r,"sourceUDID/copy-src","copy-new"); content_at(r,"sourceUDID/to","new");
    reset_failure(); upload_wire("sourceUDID/to","not-written",1); dispatch(message("DLMessageUploadFiles",NULL,NULL));
    CHECK(last_status!=0); content_at(r,"sourceUDID/to","new");
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-src"),plist_new_string("sourceUDID/to")));
    CHECK(last_status!=0); content_at(r,"sourceUDID/to","new");
    iosbk_preserve_quarantine_fd=q; seq=iosbk_preserve_sequence;

    const char *bad[]={"../outside/sentinel","sourceUDID/../../outside/sentinel","/etc/passwd","sourceUDID/../to","sourceUDID//to","sourceUDID/./to","sourceUDID/","C:\\outside\\sentinel",".iosbackup-preserve-other/0001","",NULL};
    for (size_t i=0; bad[i]; i++) {
        reset_failure(); remove_message(bad[i]); CHECK(last_status!=0 && iosbk_preserve_error);
        reset_failure(); move_message("sourceUDID/to",bad[i]); CHECK(last_status!=0); content_at(r,"sourceUDID/to","new");
        reset_failure(); upload_wire(bad[i],"not-written",1); dispatch(message("DLMessageUploadFiles",NULL,NULL)); CHECK(last_status!=0);
        reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string(bad[i]),plist_new_string("sourceUDID/to"))); CHECK(last_status!=0);
        reset_failure(); dispatch(message("DLMessageCreateDirectory",plist_new_string(bad[i]),NULL)); CHECK(last_status!=0);
    }
    CHECK(symlinkat(outside,r,"sourceUDID/link")==0);
    CHECK(symlinkat("to",r,"sourceUDID/leaflink")==0);
    const char *links[]={"sourceUDID/link/sentinel","sourceUDID/leaflink"};
    for (size_t i=0;i<2;i++) {
        reset_failure(); remove_message(links[i]); CHECK(last_status!=0);
        reset_failure(); upload_wire(links[i],"bad",1); dispatch(message("DLMessageUploadFiles",NULL,NULL)); CHECK(last_status!=0);
        reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string(links[i]),plist_new_string("sourceUDID/to"))); CHECK(last_status!=0);
        reset_failure(); move_message(links[i],"sourceUDID/to"); CHECK(last_status!=0);
    }
    content_at(out,"sentinel","outside-original"); content_at(r,"sourceUDID/to","new");
    reset_failure(); dispatch(message("DLMessageCopyItem",plist_new_string("sourceUDID/copy-tree"),plist_new_string("sourceUDID/copy-tree/sub/nested"))); CHECK(last_status!=0);
    reset_failure(); move_message("sourceUDID/to","sourceUDID/to"); CHECK(last_status!=0); content_at(r,"sourceUDID/to","new");

    reset_failure(); dispatch(message("DLMessageCreateDirectory",plist_new_string("sourceUDID/new/sub"),NULL)); CHECK(last_status==0 && !last_response); mode_at(r,"sourceUDID/new/sub",0755);
    CHECK(mkdirat(r,"sourceUDID/existing-mode",0700)==0);
    reset_failure(); dispatch(message("DLMessageCreateDirectory",plist_new_string("sourceUDID/existing-mode"),NULL)); CHECK(last_status==0); mode_at(r,"sourceUDID/existing-mode",0700);
    reset_failure(); dispatch(message("DLContentsOfDirectory",plist_new_string(""),NULL)); CHECK(last_status==0 && plist_dict_get_size(last_response)==1);
    /* Root dup failure must latch immediately AND be a protocol error, never empty success. */
    reset_failure(); exhaust_descriptors();
    CHECK(iosbk_preserve_directory("",0)<0 && errno==EMFILE && iosbk_preserve_error==EMFILE);
    restore_descriptors();
    reset_failure(); exhaust_descriptors();
    dispatch(message("DLContentsOfDirectory",plist_new_string(""),NULL));
    restore_descriptors();
    CHECK(statuses==1 && last_status==errno_to_device_error(EMFILE) && last_status!=0 && iosbk_preserve_error==EMFILE);
    int list_ok=1; CHECK(iosbk_preserve_result(0,&list_ok)!=0 && list_ok==0);
    CHECK(iosbk_preserve_fail(EIO)<0 && iosbk_preserve_error==EMFILE);
    dispatch(message("DLContentsOfDirectory",plist_new_string("sourceUDID/new"),NULL));
    CHECK(statuses==2 && last_status!=0 && iosbk_preserve_error==EMFILE);
    /* The non-root parent walk and missing leaf must also report opening failures. */
    reset_failure(); exhaust_descriptors();
    dispatch(message("DLContentsOfDirectory",plist_new_string("sourceUDID/new"),NULL));
    restore_descriptors();
    CHECK(statuses==1 && last_status!=0 && iosbk_preserve_error==EMFILE);
    reset_failure(); dispatch(message("DLContentsOfDirectory",plist_new_string("sourceUDID/absent-list"),NULL));
    CHECK(statuses==1 && last_status!=0 && iosbk_preserve_error==ENOENT);
    reset_failure(); wire_name("display"); wire_u32(5); wire_bytes("a\0bad",5);
    dispatch(message("DLMessageUploadFiles",NULL,NULL)); CHECK(last_status!=0);
    reset_failure(); dispatch(message("DLContentsOfDirectory",plist_new_string("sourceUDID/new"),NULL)); CHECK(last_status==0 && plist_dict_get_item(last_response,"sub"));
    reset_failure(); dispatch(message("DLContentsOfDirectory",plist_new_string("sourceUDID/link"),NULL)); CHECK(last_status!=0);
    reset_failure(); plist_t files=plist_new_array(); plist_array_append_item(files,plist_new_string("sourceUDID/to"));
    dispatch(message("DLMessageDownloadFiles",files,NULL)); CHECK(last_status==0 && sent_size>3);
    CHECK(iosbk_sent_bytes==0 && iosbk_sent_files==0);
    /* Restore progress counts file payload only, and a file only once it went out whole. */
    reset_failure(); iosbk_transfer_enabled=1; files=plist_new_array(); plist_array_append_item(files,plist_new_string("sourceUDID/to"));
    plist_array_append_item(files,plist_new_string("sourceUDID/copy-src"));
    dispatch(message("DLMessageDownloadFiles",files,NULL)); CHECK(last_status==0 && iosbk_sent_bytes==11 && iosbk_sent_files==2);
    reset_failure(); files=plist_new_array(); plist_array_append_item(files,plist_new_string("../outside/sentinel"));
    dispatch(message("DLMessageDownloadFiles",files,NULL)); CHECK(last_status!=0 && iosbk_preserve_error);
    reset_failure(); files=plist_new_array(); plist_array_append_item(files,plist_new_string("sourceUDID/link/sentinel"));
    dispatch(message("DLMessageDownloadFiles",files,NULL)); CHECK(last_status!=0);
    reset_failure(); fail_status=1; remove_message("sourceUDID/nonexistent"); CHECK(iosbk_preserve_error);
    reset_failure(); short_send=1; files=plist_new_array(); plist_array_append_item(files,plist_new_string("sourceUDID/to"));
    dispatch(message("DLMessageDownloadFiles",files,NULL)); CHECK(iosbk_preserve_error);
    CHECK(iosbk_sent_bytes==11 && iosbk_sent_files==2); iosbk_transfer_enabled=0;

    /* Rename-NOREPLACE itself must never discard an existing destination. */
    reset_failure(); CHECK(iosbk_preserve_rename(r,"sourceUDID/to",r,"sourceUDID/copy-src")<0 && errno==EEXIST);
    content_at(r,"sourceUDID/to","new"); content_at(r,"sourceUDID/copy-src","copy-new");
    CHECK(deletes==0);
    iosbk_preserve_close();
    /* Separate invocation => distinct quarantine directory, without cleanup. */
    reset_failure(); CHECK(iosbk_preserve_init(root)==0);
    CHECK(fstat(iosbk_preserve_quarantine_fd,&st)==0); ino_t fresh=st.st_ino;
    iosbk_preserve_close(); CHECK(iosbk_preserve_init(root)==0); CHECK(fstat(iosbk_preserve_quarantine_fd,&st)==0 && fresh!=st.st_ino);
    iosbk_preserve_close();
    char linkroot[PATH_MAX]; snprintf(linkroot,sizeof(linkroot),"%s/root-link",tmp); CHECK(symlink(root,linkroot)==0);
    reset_failure(); CHECK(iosbk_preserve_init(linkroot)<0); iosbk_preserve_close();

    /* CLI init must fail before even attempting device discovery. */
    char *args[]={"idevicebackup2","restore",linkroot,NULL}; optind=0;
    reset_failure(); CHECK(upstream_backup_main(3,args)!=0); CHECK(device_calls==0); iosbk_preserve_close();
    /* Capability probe works before init/device access, even with env enabled. */
    char *version[]={"idevicebackup2","--version",NULL}; optind=0;
    CHECK(upstream_backup_main(2,version)==0 && device_calls==0);

    /* End-to-end upstream main: synthetic successful device vs local failure.
     * All service creation and message transport are mocked above. */
    int fixture=open(root,O_RDONLY|O_DIRECTORY); CHECK(fixture>=0);
    put_at(fixture,"sourceUDID/Info.plist","<?xml version=\"1.0\"?><plist version=\"1.0\"><dict/></plist>",0644);
    put_at(fixture,"sourceUDID/Manifest.plist","<?xml version=\"1.0\"?><plist version=\"1.0\"><dict><key>IsEncrypted</key><false/></dict></plist>",0644);
    put_at(fixture,"sourceUDID/Status.plist","<?xml version=\"1.0\"?><plist version=\"1.0\"><dict><key>SnapshotState</key><string>finished</string></dict></plist>",0644);
    char *restore[]={"idevicebackup2","-u","targetUDID","-s","sourceUDID","--skip-apps","--no-reboot","restore",root,NULL};
    reset_failure(); optind=0; cli_mode=1; cli_step=0; request_count=0;
    CHECK(upstream_backup_main(9,restore)==0 && request_count==1);
    reset_failure(); optind=0; cli_mode=2; cli_step=0; request_count=0;
    CHECK(upstream_backup_main(9,restore)!=0 && request_count==1 && last_status!=0 && iosbk_preserve_error);
    content_at(fixture,"sourceUDID/to","new");
    int ok=1; CHECK(iosbk_preserve_result(0,&ok)!=0 && ok==0);
    /* Exhaust only after CLI initialization: root list failure reaches final main return. */
    reset_failure(); optind=0; cli_mode=3; cli_step=0; request_count=0;
    int list_result=upstream_backup_main(9,restore);
    restore_descriptors();
    CHECK(list_result!=0 && request_count==1 && statuses==1 && last_status!=0 && iosbk_preserve_error==EMFILE);
    CHECK(cli_step==1 && quit_flag==1);
    content_at(fixture,"sourceUDID/to","new");
    CHECK(deletes==0); close(fixture); cli_mode=0;

    /* Mode OFF retains upstream destructive semantics (only local fixtures). */
    iosbk_preserve_enabled=0; reset_failure();
    char legacy[PATH_MAX]; snprintf(legacy,sizeof(legacy),"%s/legacy",tmp);
    put_at(AT_FDCWD,legacy,"default",0644); CHECK(remove_file(legacy)==0 && !exists_at(AT_FDCWD,legacy));
    CHECK(mkdir(legacy,0755)==0); char child[PATH_MAX]; snprintf(child,sizeof(child),"%s/child",legacy);
    put_at(AT_FDCWD,child,"legacy-tree",0644); CHECK(rmdir_recursive(legacy)==0 && !exists_at(AT_FDCWD,legacy));
    CHECK(deletes==3);
    put_at(AT_FDCWD,legacy,"legacy-source",0600);
    char legacy_dst[PATH_MAX]; snprintf(legacy_dst,sizeof(legacy_dst),"%s/legacy-dst",tmp);
    put_at(AT_FDCWD,legacy_dst,"legacy-old",0640);
    mb2_copy_file_by_path(legacy,legacy_dst);
    content_at(AT_FDCWD,legacy_dst,"legacy-source"); mode_at(AT_FDCWD,legacy_dst,0640);
    CHECK(deletes==3);
    close(out); plist_free(last_response);
    printf("PASS: %u assertions; real patched CLI restore preserve, protocol status, failure latching, zero deletion, paths, modes and default compatibility. Fixtures: %s\n",checks,tmp);
    return 0;
}
