/* Include the real locked CLI after the complete, sorted patch chain.
 * Offline musl entry: tools/build-native.sh --backup-transfer-test-only.
 * All device creation and mobilebackup2 I/O are mocks; never use a device. */
#include <stdio.h>
#include <time.h>
#include <unistd.h>
#include <assert.h>
static int test_clock(clockid_t, struct timespec *);
static FILE *test_fopen(const char *, const char *);
static size_t test_fread(void *, size_t, size_t, FILE *);
static size_t test_fwrite(const void *, size_t, size_t, FILE *);
static int test_fclose(FILE *);
static int test_ferror(FILE *);
#define main upstream_backup_main
#define clock_gettime test_clock
#define fopen test_fopen
#define fread test_fread
#define fwrite test_fwrite
#define fclose test_fclose
#define ferror test_ferror
#define mobilebackup2_send_raw test_send_raw
#define mobilebackup2_receive_raw test_receive_raw
#define mobilebackup2_send_status_response test_status
#define mobilebackup2_receive_message test_message
#define mobilebackup2_send_request test_request
#define idevice_new_with_options test_new_device
#define idevice_free test_free_device
#define idevice_get_device_version test_device_version
#define lockdownd_client_new_with_handshake test_handshake
#define lockdownd_get_value test_value
#define lockdownd_start_service test_service
#define lockdownd_start_service_with_escrow_bag test_service_escrow
#define np_client_new test_np_new
#define afc_client_new test_afc_new
#define mobilebackup2_client_new test_mb_new
#define mobilebackup2_version_exchange test_exchange
#define instproxy_client_start_service test_instproxy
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
#include "idevicebackup2.c"
#undef main
#undef clock_gettime
#undef fopen
#undef fread
#undef fwrite
#undef fclose
#undef ferror
#undef mobilebackup2_send_raw
#undef mobilebackup2_receive_raw
#undef mobilebackup2_send_status_response
#undef mobilebackup2_receive_message
#undef mobilebackup2_send_request
#undef idevice_new_with_options
#undef idevice_free
#undef idevice_get_device_version
#undef lockdownd_client_new_with_handshake
#undef lockdownd_get_value
#undef lockdownd_start_service
#undef lockdownd_start_service_with_escrow_bag
#undef np_client_new
#undef afc_client_new
#undef mobilebackup2_client_new
#undef mobilebackup2_version_exchange
#undef instproxy_client_start_service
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

static unsigned checks;
#define CHECK(e) do { checks++; if (!(e)) { fprintf(stdout,"FAIL line %d: %s errno=%d\n",__LINE__,#e,errno); fflush(stdout); abort(); } } while (0)
static struct timespec now = {10, 900000000};
static int clock_failure, write_failure, close_failure, stream_failure;
static int open_failure, truncate_read, io_errno = EAGAIN;
static int read_failure, pending_file_errno;
static int send_calls, send_fault_call, send_quit_call, send_short;
static mobilebackup2_error_t send_error = MOBILEBACKUP2_E_SUCCESS;
static unsigned char wire[131072];
static size_t wire_size, wire_pos, payload_start, payload_end, receive_limit;
static size_t receive_fault_at = (size_t)-1;
static int receive_quit, receive_fault_short;
static mobilebackup2_error_t receive_error = MOBILEBACKUP2_E_SUCCESS;
static unsigned status_calls, device_calls;
static int last_status, cli_mode, cli_step, handshake_failure;
static char sandbox[PATH_MAX];
static FILE *capture;
static int saved_stderr;

int test_clock(clockid_t id, struct timespec *out)
{
    CHECK(id == CLOCK_MONOTONIC);
    if (clock_failure) { errno = EINVAL; return -1; }
    *out = now; errno = EINTR; return 0;
}
FILE *test_fopen(const char *path, const char *mode)
{
    if (open_failure) { errno = ENOSPC; return NULL; }
    if (truncate_read && !strcmp(mode,"rb")) CHECK(truncate(path,5)==0);
    return fopen(path,mode);
}
size_t test_fread(void *data, size_t size, size_t count, FILE *f)
{
    if (read_failure) { pending_file_errno = errno = EIO; return 0; }
    return fread(data,size,count,f);
}
size_t test_fwrite(const void *data, size_t size, size_t count, FILE *f)
{
    if (write_failure) {
        size_t n = count ? count-1 : 0;
        size_t r = fwrite(data,size,n,f); errno = ENOSPC;
        if (iosbk_activity_enabled) pending_file_errno = errno;
        return r;
    }
    return fwrite(data,size,count,f);
}
int test_fclose(FILE *f)
{
    int result = fclose(f);
    if (close_failure) { errno = EIO; return EOF; }
    return result;
}
int test_ferror(FILE *f)
{
    int result = stream_failure ? 1 : ferror(f);
    errno = EBUSY; /* the observer must preserve the caller's errno */
    return result;
}
static void check_pending_file_errno(void)
{
    /* Observe the filesystem error before the next real protocol call can replace it. */
    if (pending_file_errno) {
        CHECK(errno == pending_file_errno);
        pending_file_errno = 0;
    }
}
mobilebackup2_error_t test_send_raw(mobilebackup2_client_t c, const char *data, uint32_t n, uint32_t *done)
{
    (void)c; (void)data; send_calls++;
    check_pending_file_errno();
    *done = n;
    if (send_calls == send_quit_call) quit_flag = 1;
    if (send_calls == send_fault_call) {
        if (send_short) *done = n > 2 ? 2 : 0;
        errno = io_errno; return send_error;
    }
    errno = io_errno; return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_receive_raw(mobilebackup2_client_t c, char *data, uint32_t n, uint32_t *done)
{
    (void)c;
    check_pending_file_errno();
    if (!n) { *done=0; return MOBILEBACKUP2_E_INVALID_ARG; }
    size_t pos = wire_pos;
    if (n > wire_size-wire_pos) n = wire_size-wire_pos;
    if (receive_limit && pos >= payload_start && pos < payload_end && n > receive_limit) n = receive_limit;
    if (pos == receive_fault_at && receive_fault_short && n > 2) n = 2;
    memcpy(data,wire+wire_pos,n); wire_pos+=n; *done=n;
    if (receive_quit && pos >= payload_start && pos < payload_end) quit_flag=1;
    errno=io_errno;
    return pos == receive_fault_at ? receive_error : MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_status(mobilebackup2_client_t c, int status, const char *desc, plist_t p)
{
    (void)c; (void)desc; (void)p; status_calls++; last_status=status;
    return MOBILEBACKUP2_E_SUCCESS;
}
idevice_error_t test_new_device(idevice_t *d, const char *id, enum idevice_options opts)
{
    (void)id; (void)opts; device_calls++; *d=cli_mode ? (idevice_t)(uintptr_t)1 : NULL;
    return cli_mode ? IDEVICE_E_SUCCESS : IDEVICE_E_NO_DEVICE;
}
idevice_error_t test_free_device(idevice_t d) { (void)d; return IDEVICE_E_SUCCESS; }
unsigned int test_device_version(idevice_t d) { (void)d; return 0x120000; }
lockdownd_error_t test_handshake(idevice_t d, lockdownd_client_t *c, const char *label)
{
    (void)d; (void)label; *c=handshake_failure ? NULL : (lockdownd_client_t)(uintptr_t)1;
    return handshake_failure ? LOCKDOWN_E_INVALID_ARG : LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t test_value(lockdownd_client_t c, const char *domain, const char *key, plist_t *p)
{
    (void)c;
    if (!domain && !key) {
        *p=plist_new_dict();
        const char *fields[]={"BuildVersion","DeviceName","ProductType","ProductVersion","SerialNumber",NULL};
        for (int i=0;fields[i];i++) plist_dict_set_item(*p,fields[i],plist_new_string("offline"));
    } else *p=NULL;
    return LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t test_service(lockdownd_client_t c, const char *id, lockdownd_service_descriptor_t *s)
{
    (void)c; (void)id; *s=calloc(1,sizeof(**s)); CHECK(*s); (*s)->port=1; return LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t test_service_escrow(lockdownd_client_t c, const char *id, lockdownd_service_descriptor_t *s)
{ return test_service(c,id,s); }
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
instproxy_error_t test_instproxy(idevice_t d, instproxy_client_t *c, const char *label)
{ (void)d; (void)label; *c=NULL; return INSTPROXY_E_INVALID_ARG; }
mobilebackup2_error_t test_request(mobilebackup2_client_t c, const char *req, const char *target, const char *source, plist_t opts)
{ (void)c; (void)target; (void)source; (void)opts; CHECK(!strcmp(req,"Backup") || !strcmp(req,"Restore")); return MOBILEBACKUP2_E_SUCCESS; }

static plist_t upload_message(void)
{
    plist_t m=plist_new_array();
    plist_array_append_item(m,plist_new_string("DLMessageUploadFiles"));
    plist_array_append_item(m,plist_new_array());
    plist_array_append_item(m,plist_new_uint(0));
    plist_array_append_item(m,plist_new_uint(0));
    return m;
}
static plist_t download_message(void)
{
    plist_t m=plist_new_array(), files=plist_new_array();
    plist_array_append_item(m,plist_new_string("DLMessageDownloadFiles"));
    plist_array_append_item(files,plist_new_string("send"));
    plist_array_append_item(m,files);
    return m;
}
mobilebackup2_error_t test_message(mobilebackup2_client_t c, plist_t *m, char **id)
{
    (void)c;
    if (cli_step==0) { *id=strdup("DLMessageUploadFiles"); *m=upload_message(); }
    else if (cli_step==1) { *id=strdup("DLMessageDownloadFiles"); *m=download_message(); }
    else {
        *id=strdup("DLMessageProcessMessage"); *m=plist_new_array();
        plist_array_append_item(*m,plist_new_string(*id));
        plist_t p=plist_new_dict(); plist_dict_set_item(p,"ErrorCode",plist_new_uint(0));
        plist_array_append_item(*m,p);
    }
    cli_step++; return MOBILEBACKUP2_E_SUCCESS;
}
static void bytes(const void *p, size_t n)
{ CHECK(wire_size+n<=sizeof(wire)); memcpy(wire+wire_size,p,n); wire_size+=n; }
static void u32(uint32_t n) { n=htobe32(n); bytes(&n,4); }
static void name(const char *s) { u32(strlen(s)); bytes(s,strlen(s)); }
static void frame(unsigned char code, const char *p)
{ u32(strlen(p)+1); bytes(&code,1); bytes(p,strlen(p)); }
static void upload(const char *text, unsigned char terminal, const char *remote)
{
    name("domain/control-name-not-payload"); name("recv");
    if (text) {
        unsigned char code=CODE_FILE_DATA; u32(strlen(text)+1); bytes(&code,1);
        payload_start=wire_size; bytes(text,strlen(text)); payload_end=wire_size;
    }
    frame(terminal,remote); u32(0);
}
static void put(const char *path, const char *text)
{
    char *p=string_build_path(sandbox,path,NULL); FILE *f=fopen(p,"wb"); CHECK(f);
    CHECK(fwrite(text,1,strlen(text),f)==strlen(text)); CHECK(fclose(f)==0); free(p);
}
static unsigned records(uint64_t *rb, uint64_t *sb, uint64_t *rf, uint64_t *sf)
{
    fflush(stderr); CHECK(fseek(capture,0,SEEK_SET)==0);
    char line[1024]; unsigned count=0;
    while (fgets(line,sizeof(line),capture)) {
        if (!strncmp(line,"IOSBK_TRANSFER ",15)) {
            unsigned long long a,b,c,d; int end=0;
            CHECK(sscanf(line,"IOSBK_TRANSFER 1 %llu %llu %llu %llu%n",&a,&b,&c,&d,&end)==4);
            CHECK(line[end]=='\n' && line[end+1]==0);
            if (rb) { *rb=a; *sb=b; *rf=c; *sf=d; }
            count++;
        }
    }
    CHECK(fseek(capture,0,SEEK_END)==0); return count;
}
static void counters(uint64_t rb, uint64_t sb, uint64_t rf, uint64_t sf)
{
    CHECK(iosbk_received_bytes==rb); CHECK(iosbk_sent_bytes==sb);
    CHECK(iosbk_received_files==rf); CHECK(iosbk_sent_files==sf);
}
static void reset(void)
{
    iosbk_transfer_enabled=0; iosbk_activity_enabled=0; quit_flag=0;
    iosbk_preserve_enabled=0; iosbk_preserve_error=0;
    clock_failure=write_failure=close_failure=stream_failure=open_failure=truncate_read=0;
    read_failure=pending_file_errno=0;
    io_errno=EAGAIN;
    send_calls=send_fault_call=send_quit_call=send_short=0; send_error=MOBILEBACKUP2_E_SUCCESS;
    wire_size=wire_pos=payload_start=payload_end=receive_limit=0;
    receive_fault_at=(size_t)-1; receive_error=MOBILEBACKUP2_E_SUCCESS;
    receive_quit=receive_fault_short=0; status_calls=device_calls=0; last_status=123;
    cli_mode=cli_step=handshake_failure=0; now.tv_sec=10; now.tv_nsec=900000000;
    CHECK(setenv("IOSBK_BACKUP_TRANSFER","1",1)==0);
    CHECK(unsetenv("IOSBK_BACKUP_ACTIVITY")==0); CHECK(unsetenv("IOSBK_RESTORE_PRESERVE")==0);
    iosbk_transfer_start(CMD_BACKUP);
}
static int receive_file(void)
{
    unsigned before=status_calls;
    plist_t m=upload_message(); int r=mb2_handle_receive_files(NULL,m,sandbox); plist_free(m);
    CHECK(status_calls==before+1); return r;
}
static int send_file(const char *path)
{
    plist_t errors=NULL; int r=mb2_handle_send_file(NULL,sandbox,path,&errors); plist_free(errors); return r;
}
static void completion_tests(void)
{
    reset(); upload("1234567890",CODE_SUCCESS,""); CHECK(receive_file()==1); counters(10,0,1,0);
    put("send","abcdef"); CHECK(send_file("send")==0); counters(10,6,1,1);
    /* Per-call counters must accumulate, never reset at the next file. */
    wire_pos=wire_size=0; upload("abcd",CODE_ERROR_REMOTE,""); CHECK(receive_file()==1);
    counters(14,6,2,1);
    reset(); upload(NULL,CODE_SUCCESS,""); CHECK(receive_file()==1); counters(0,0,1,0);
    put("empty",""); CHECK(send_file("empty")==0); counters(0,0,1,1);
    reset(); upload("",CODE_ERROR_REMOTE,""); CHECK(receive_file()==1); counters(0,0,1,0);
    reset(); upload("1234567890",CODE_ERROR_REMOTE,""); receive_limit=2;
    CHECK(receive_file()==1); counters(10,0,1,0);
    reset(); upload(NULL,CODE_ERROR_REMOTE,"remote failure text"); CHECK(receive_file()==1); counters(0,0,0,0);
    reset(); upload("abc",CODE_ERROR_REMOTE,"remote failure after data"); CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload(NULL,0x42,""); CHECK(receive_file()==1); counters(0,0,0,0);
    reset(); upload("1234567890",CODE_SUCCESS,""); wire_size=payload_start+5;
    CHECK(receive_file()==1); counters(5,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); wire_size=payload_end; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); wire_size=payload_end+4; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); wire_size=payload_end+2; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); receive_fault_at=payload_start; receive_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("1234567890",CODE_SUCCESS,""); receive_fault_at=payload_start;
    receive_error=MOBILEBACKUP2_E_MUX_ERROR; receive_fault_short=1;
    CHECK(receive_file()==1); counters(10,0,0,0); /* bytes after the error remain real bytes */
    reset(); upload("abc",CODE_SUCCESS,""); receive_fault_at=0; receive_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); write_failure=1; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); stream_failure=1; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); close_failure=1; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); open_failure=1; CHECK(receive_file()==0); counters(3,0,0,0);
    CHECK(last_status!=0);
    reset(); upload("abc",CODE_SUCCESS,""); receive_quit=1; CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); quit_flag=1; CHECK(receive_file()==0); counters(0,0,0,0);
    reset(); put("send","1234567890"); send_fault_call=4; send_short=1;
    CHECK(send_file("send")==-1); counters(0,2,0,0);
    reset(); send_fault_call=4; send_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(send_file("send")==-1); counters(0,10,0,0);
    reset(); send_fault_call=4; send_short=1; send_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(send_file("send")==-1); counters(0,2,0,0);
    reset(); send_fault_call=3; send_short=1; CHECK(send_file("send")==-1); counters(0,0,0,0);
    reset(); send_fault_call=5; send_short=1; CHECK(send_file("send")==0); counters(0,10,0,0);
    reset(); send_fault_call=5; send_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(send_file("send")==0); counters(0,10,0,0); /* original return policy retained */
    reset(); close_failure=1; CHECK(send_file("send")==0); counters(0,10,0,0);
    reset(); stream_failure=1; CHECK(send_file("send")==0); counters(0,10,0,0);
    reset(); send_quit_call=4; CHECK(send_file("send")==0); counters(0,10,0,0);
    reset(); truncate_read=1; CHECK(send_file("send")==-1); counters(0,5,0,0);
    reset(); CHECK(send_file("missing")==-1); counters(0,0,0,0);
    reset(); send_fault_call=3; send_short=1; CHECK(send_file("empty")==0); counters(0,0,0,0);
    reset(); put("send","abc"); plist_t m=download_message(); mb2_handle_send_files(NULL,m,sandbox); plist_free(m);
    counters(0,3,0,1); CHECK(send_calls==6 && status_calls==1); /* includes final control dword */
    reset(); upload("abc",CODE_SUCCESS,""); receive_fault_at=payload_end; receive_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_SUCCESS,""); receive_fault_at=payload_end+4; receive_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(receive_file()==1); counters(3,0,0,0);
    reset(); upload("abc",CODE_ERROR_REMOTE,""); wire_size-=4; upload(NULL,CODE_ERROR_REMOTE,"");
    CHECK(receive_file()==2); counters(3,0,1,0); /* last_code from the prior file must not authorize a remote error */
    reset(); put("send","1234567890"); truncate_read=1; io_errno=0;
    CHECK(send_file("send")==0); counters(0,5,0,0); /* preserve upstream's EOF/errno==0 success policy */
    char large[70001]; memset(large,'x',sizeof(large)-1); large[sizeof(large)-1]=0;
    reset(); put("send",large); CHECK(send_file("send")==0); counters(0,70000,0,1);
    reset(); send_fault_call=6; send_short=1; CHECK(send_file("send")==-1); counters(0,32770,0,0);
    reset(); upload(large,CODE_SUCCESS,""); CHECK(receive_file()==1); counters(70000,0,1,0);
    reset(); upload(large,CODE_SUCCESS,""); wire_size=payload_start+40000;
    CHECK(receive_file()==1); counters(40000,0,0,0);
    put("send","abc");
}
static void enable_both(void)
{
    reset();
    CHECK(setenv("IOSBK_BACKUP_ACTIVITY","1",1)==0);
    iosbk_activity_enabled=!strcmp(getenv("IOSBK_BACKUP_ACTIVITY"),"1");
    iosbk_activity_sequence=0;
    iosbk_activity("preparing",0,1);
    CHECK(iosbk_activity_enabled && iosbk_transfer_enabled);
}
static void combined_io_tests(void)
{
    enable_both(); put("send","1234567890"); read_failure=1;
    plist_t errors=NULL;
    CHECK(mb2_handle_send_file(NULL,sandbox,"send",&errors)==-1);
    CHECK(pending_file_errno==0 && send_calls==4);
    CHECK(errors);
    plist_t file_error=plist_dict_get_item(errors,"send");
    CHECK(file_error);
    uint64_t code=0;
    plist_get_uint_val(plist_dict_get_item(file_error,"DLFileErrorCode"),&code);
    CHECK(code==(uint64_t)errno_to_device_error(EIO));
    plist_free(errors); counters(0,0,0,0);

    enable_both(); upload("1234567890",CODE_SUCCESS,""); receive_limit=2; write_failure=1;
    CHECK(receive_file()==1 && last_status==0);
    CHECK(pending_file_errno==0 && wire_pos==wire_size);
    counters(10,0,0,0); /* short local writes do not erase received payload */

    enable_both(); upload("1234567890",CODE_SUCCESS,""); receive_limit=2;
    CHECK(receive_file()==1 && last_status==0 && wire_pos==wire_size); counters(10,0,1,0);
    enable_both(); upload("1234567890",CODE_SUCCESS,""); receive_fault_at=payload_start;
    receive_error=MOBILEBACKUP2_E_MUX_ERROR; receive_fault_short=1;
    CHECK(receive_file()==1 && last_status==0 && wire_pos==wire_size); counters(10,0,0,0);
    enable_both(); send_fault_call=4; send_short=1;
    CHECK(send_file("send")==-1 && send_calls==4 && errno==io_errno); counters(0,2,0,0);
    enable_both(); send_fault_call=4; send_short=1; send_error=MOBILEBACKUP2_E_MUX_ERROR;
    CHECK(send_file("send")==-1 && send_calls==4 && errno==io_errno); counters(0,2,0,0);

    /* Exercise activity's fprintf/fflush failure independently of the mock clock. */
    int fd=dup(STDERR_FILENO); CHECK(fd>=0 && close(STDERR_FILENO)==0);
    errno=ENOSPC; iosbk_activity("receiving",0,1); CHECK(errno==ENOSPC && ferror(stderr));
    CHECK(dup2(fd,STDERR_FILENO)>=0); close(fd); clearerr(stderr);
    clock_failure=1; errno=EIO; iosbk_activity("sending",1,1); CHECK(errno==EIO);
    reset(); put("send","abc");
}
static void env_and_timing_tests(void)
{
    reset(); unsigned initial=records(NULL,NULL,NULL,NULL);
    const char *disabled[]={NULL,"0","true","01","1 ","",NULL};
    for (unsigned i=0;i<6;i++) {
        if (disabled[i]) CHECK(setenv("IOSBK_BACKUP_TRANSFER",disabled[i],1)==0);
        else CHECK(unsetenv("IOSBK_BACKUP_TRANSFER")==0);
        errno=EDOM; iosbk_transfer_start(CMD_BACKUP); CHECK(errno==EDOM);
        CHECK(send_file("send")==0); upload("abc",CODE_SUCCESS,""); CHECK(receive_file()>=1);
        wire_size=wire_pos=0; status_calls=0;
        counters(0,0,0,0); iosbk_transfer_stop();
    }
    CHECK(records(NULL,NULL,NULL,NULL)==initial);
    CHECK(setenv("IOSBK_BACKUP_TRANSFER","1",1)==0);
    for (int cmd=CMD_RESTORE;cmd<=CMD_CLOUD;cmd++) {
        iosbk_transfer_start(cmd); iosbk_transfer_add(7,8,1,1); iosbk_transfer_stop(); counters(0,0,0,0);
    }
    CHECK(records(NULL,NULL,NULL,NULL)==initial);
    reset(); unsigned baseline=records(NULL,NULL,NULL,NULL);
    now.tv_sec=11; now.tv_nsec=0; errno=EDOM; iosbk_transfer_add(2,3,0,0); CHECK(errno==EDOM);
    CHECK(records(NULL,NULL,NULL,NULL)==baseline);
    now.tv_nsec=899999999; iosbk_transfer_emit(0); CHECK(records(NULL,NULL,NULL,NULL)==baseline);
    now.tv_nsec=900000000; iosbk_transfer_emit(0); CHECK(records(NULL,NULL,NULL,NULL)==baseline+1);
    now.tv_sec=12; now.tv_nsec=0; iosbk_transfer_emit(0); CHECK(records(NULL,NULL,NULL,NULL)==baseline+1);
    now.tv_nsec=900000000; iosbk_transfer_emit(0); CHECK(records(NULL,NULL,NULL,NULL)==baseline+2);
    clock_failure=1; errno=ERANGE; iosbk_transfer_add(4,5,1,1); CHECK(errno==ERANGE);
    CHECK(records(NULL,NULL,NULL,NULL)==baseline+2); counters(6,8,1,1);
    errno=ERANGE; iosbk_transfer_stop(); CHECK(errno==ERANGE);
    uint64_t a,b,c,d; CHECK(records(&a,&b,&c,&d)==baseline+3); CHECK(a==6 && b==8 && c==1 && d==1);
    reset(); baseline=records(NULL,NULL,NULL,NULL); iosbk_transfer_add(1,2,0,0);
    errno=EDOM; iosbk_transfer_stop(); CHECK(errno==EDOM); CHECK(records(NULL,NULL,NULL,NULL)==baseline+1);
    /* An output failure must not leak EBADF from fprintf/fflush. */
    iosbk_transfer_start(CMD_BACKUP); int fd=dup(STDERR_FILENO); CHECK(fd>=0); CHECK(close(STDERR_FILENO)==0);
    errno=ERANGE; iosbk_transfer_emit(1); CHECK(errno==ERANGE);
    CHECK(dup2(fd,STDERR_FILENO)>=0); close(fd); clearerr(stderr);
    FILE *f=tmpfile(); CHECK(f); errno=EDOM; CHECK(iosbk_transfer_stream_ok(f)); CHECK(errno==EDOM); fclose(f);
    reset(); io_errno=ENOSPC; CHECK(send_file("send")==0); CHECK(errno==ENOSPC);
}
static void samples_since(long offset, const char *initial, const char *final)
{
    fflush(stderr); CHECK(fseek(capture,offset,SEEK_SET)==0);
    char line[1024]; unsigned count=0;
    while (fgets(line,sizeof(line),capture)) {
        if (!strncmp(line,"IOSBK_TRANSFER ",15)) {
            CHECK(!strcmp(line,count==0 ? initial : final)); count++;
        }
    }
    CHECK(count==2); CHECK(fseek(capture,0,SEEK_END)==0);
}
static void fixture_plist(const char *name, plist_t p)
{
    char *path=string_build_path(sandbox,"offlineUDID",name,NULL);
    CHECK(plist_write_to_file(p,path,PLIST_FORMAT_XML,0)==PLIST_ERR_SUCCESS);
    free(path); plist_free(p);
}
static void main_tests(void)
{
    reset(); put("send","abc"); upload("12345",CODE_SUCCESS,""); cli_mode=1;
    char *args[]={"idevicebackup2","-u","offlineUDID","backup",sandbox,NULL}; optind=0;
    unsigned before=records(NULL,NULL,NULL,NULL); long offset=ftell(capture); CHECK(offset>=0);
    CHECK(upstream_backup_main(5,args)==0); CHECK(cli_step==3 && device_calls==1);
    counters(5,3,1,1); CHECK(!iosbk_transfer_enabled);
    uint64_t a,b,c,d; CHECK(records(&a,&b,&c,&d)==before+2); CHECK(a==5 && b==3 && c==1 && d==1);
    samples_since(offset,"IOSBK_TRANSFER 1 0 0 0 0\n","IOSBK_TRANSFER 1 5 3 1 1\n");
    reset(); cli_mode=1; upload("xyz",CODE_SUCCESS,"");
    plist_t p=plist_new_dict(); plist_dict_set_item(p,"IsEncrypted",plist_new_bool(0)); fixture_plist("Manifest.plist",p);
    p=plist_new_dict(); plist_dict_set_item(p,"SnapshotState",plist_new_string("finished")); fixture_plist("Status.plist",p);
    char *full_restore[]={"idevicebackup2","-u","offlineUDID","--skip-apps","--no-reboot","restore",sandbox,NULL};
    optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(7,full_restore)==0); CHECK(cli_step==3 && device_calls==1);
    CHECK(records(NULL,NULL,NULL,NULL)==before); counters(0,0,0,0);
    reset(); cli_mode=1; handshake_failure=1; optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(5,args)==-1); CHECK(records(NULL,NULL,NULL,NULL)==before+2);
    reset(); optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(5,args)==-1); CHECK(device_calls==1); CHECK(records(NULL,NULL,NULL,NULL)==before+2);
    reset(); char *missing[]={"idevicebackup2","backup",NULL}; optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(2,missing)==2); CHECK(device_calls==0); CHECK(records(NULL,NULL,NULL,NULL)==before+2);
    reset(); char *invalid[]={"idevicebackup2","backup","/missing-offline-backup-dir",NULL}; optind=0;
    before=records(NULL,NULL,NULL,NULL); CHECK(upstream_backup_main(3,invalid)==-1);
    CHECK(device_calls==0 && records(NULL,NULL,NULL,NULL)==before+2);
    reset(); CHECK(unsetenv("IOSBK_BACKUP_TRANSFER")==0); optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(5,args)==-1); CHECK(records(NULL,NULL,NULL,NULL)==before);
    reset(); char *restore[]={"idevicebackup2","restore",sandbox,NULL}; optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(3,restore)==-1); CHECK(records(NULL,NULL,NULL,NULL)==before);
    reset(); char *version[]={"idevicebackup2","--version",NULL}; optind=0; before=records(NULL,NULL,NULL,NULL);
    CHECK(upstream_backup_main(2,version)==0); CHECK(device_calls==0 && records(NULL,NULL,NULL,NULL)==before);
}
int main(void)
{
    strcpy(sandbox,"/tmp/iosbk-transfer-XXXXXX"); CHECK(mkdtemp(sandbox));
    capture=tmpfile(); CHECK(capture); saved_stderr=dup(STDERR_FILENO);
    CHECK(saved_stderr>=0 && dup2(fileno(capture),STDERR_FILENO)>=0);
    completion_tests(); env_and_timing_tests(); main_tests(); combined_io_tests();
    iosbk_transfer_stop(); CHECK(dup2(saved_stderr,STDERR_FILENO)>=0); close(saved_stderr); fclose(capture);
    char *path=string_build_path(sandbox,"offlineUDID",NULL); rmdir_recursive(path); free(path);
    const char *files[]={"send","empty","recv",NULL};
    for (int i=0;files[i];i++) { path=string_build_path(sandbox,files[i],NULL); CHECK(unlink(path)==0 || errno==ENOENT); free(path); }
    CHECK(rmdir(sandbox)==0);
    printf("backup transfer: %u checks passed; real main upload/download, payload-only totals, complete files, failures, quit, monotonic windows, errno, forced snapshots\n",checks);
    return 0;
}
