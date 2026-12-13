/* Exercise the patched CLI against fake mobilebackup2 I/O, without a device.
 * Compile in the pinned libimobiledevice build tree with its normal libraries. */
#define main upstream_backup_main
#define mobilebackup2_send_raw test_send_raw
#define mobilebackup2_receive_raw test_receive_raw
#define mobilebackup2_receive_message test_receive_message
#define idevice_new_with_options test_new_device
#define idevice_free test_free_device
#define mobilebackup2_client_new test_backup_connect
#define lockdownd_client_new_with_handshake test_lockdown_connect
#define lockdownd_client_free test_lockdown_free
#define lockdownd_start_service test_notification_service
#define np_client_new test_notification_connect
#define np_client_free test_notification_free
#define np_post_notification test_notification_post
#define lockdownd_get_value test_info_value
#define instproxy_client_start_service test_app_service
#define instproxy_browse test_app_list
#define instproxy_client_free test_app_free
#define sbservices_client_start_service test_icon_service
#define sbservices_get_icon_pngdata test_icon_read
#define sbservices_client_free test_icon_free
#define afc_get_file_info test_afc_info
#include "idevicebackup2.c"
#undef main
#undef mobilebackup2_send_raw
#undef mobilebackup2_receive_raw
#undef mobilebackup2_receive_message
#undef idevice_new_with_options
#undef idevice_free
#undef mobilebackup2_client_new
#undef lockdownd_client_new_with_handshake
#undef lockdownd_client_free
#undef lockdownd_start_service
#undef np_client_new
#undef np_client_free
#undef np_post_notification
#undef lockdownd_get_value
#undef instproxy_client_start_service
#undef instproxy_browse
#undef instproxy_client_free
#undef sbservices_client_start_service
#undef sbservices_get_icon_pngdata
#undef sbservices_client_free
#undef afc_get_file_info
#include <assert.h>

static mobilebackup2_error_t message_result = MOBILEBACKUP2_E_RECEIVE_TIMEOUT;
mobilebackup2_error_t test_send_raw(mobilebackup2_client_t c, const char *p, uint32_t n, uint32_t *sent)
{
    (void)c; (void)p; *sent=n; return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_receive_raw(mobilebackup2_client_t c, char *p, uint32_t n, uint32_t *received)
{
    (void)c; (void)p; *received=n; return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_receive_message(mobilebackup2_client_t c, plist_t *p, char **id)
{
    (void)c; (void)p; (void)id; return message_result;
}

/* Real instrumented functions, fake API boundaries: no device, daemon or NAS. */
static mobilebackup2_error_t connect_result;
static int connect_has_client;
static int notification_failure, post_calls;
static int info_failure, app_failure, browse_failure, icon_service_failure;
static int icon_failure, icon_calls, app_count = 3;

idevice_error_t test_new_device(idevice_t *d, const char *id, enum idevice_options opts)
{ (void)id; (void)opts; *d=NULL; return IDEVICE_E_SUCCESS; }
idevice_error_t test_free_device(idevice_t d)
{ (void)d; return IDEVICE_E_SUCCESS; }
mobilebackup2_error_t test_backup_connect(idevice_t d, lockdownd_service_descriptor_t s, mobilebackup2_client_t *c)
{
    (void)d; (void)s;
    *c = connect_has_client ? (mobilebackup2_client_t)(uintptr_t)1 : NULL;
    errno = EAGAIN;
    return connect_result;
}
lockdownd_error_t test_lockdown_connect(idevice_t d, lockdownd_client_t *c, const char *label)
{
    (void)d; (void)label; *c = NULL;
    return notification_failure == 1 ? LOCKDOWN_E_INVALID_ARG : LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t test_lockdown_free(lockdownd_client_t c)
{ (void)c; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t test_notification_service(lockdownd_client_t c, const char *id, lockdownd_service_descriptor_t *s)
{
    (void)c; (void)id; *s = NULL;
    if (notification_failure == 2) return LOCKDOWN_E_INVALID_ARG;
    *s = calloc(1, sizeof(**s)); assert(*s); (*s)->port = 1;
    return LOCKDOWN_E_SUCCESS;
}
np_error_t test_notification_connect(idevice_t d, lockdownd_service_descriptor_t s, np_client_t *c)
{
    (void)d; (void)s;
    *c = notification_failure == 5 ? NULL : (np_client_t)(uintptr_t)1;
    return notification_failure == 3 ? NP_E_INVALID_ARG : NP_E_SUCCESS;
}
np_error_t test_notification_free(np_client_t c)
{ (void)c; return NP_E_SUCCESS; }
np_error_t test_notification_post(np_client_t c, const char *name)
{
    (void)c; (void)name; post_calls++;
    return notification_failure == 4 ? NP_E_INVALID_ARG : NP_E_SUCCESS;
}
lockdownd_error_t test_info_value(lockdownd_client_t c, const char *domain, const char *key, plist_t *p)
{
    (void)c; (void)key; *p = plist_new_dict();
    if (!domain) {
        const char *fields[] = {"BuildVersion", "DeviceName", "ProductType", "ProductVersion", "SerialNumber", NULL};
        for (int i=0; fields[i]; i++) plist_dict_set_item(*p, fields[i], plist_new_string("private-device-name"));
    }
    return info_failure ? LOCKDOWN_E_INVALID_ARG : LOCKDOWN_E_SUCCESS;
}
instproxy_error_t test_app_service(idevice_t d, instproxy_client_t *c, const char *label)
{
    (void)d; (void)label; *c = (instproxy_client_t)(uintptr_t)1;
    return app_failure ? INSTPROXY_E_INVALID_ARG : INSTPROXY_E_SUCCESS;
}
instproxy_error_t test_app_list(instproxy_client_t c, plist_t opts, plist_t *apps)
{
    (void)c; (void)opts; *apps = plist_new_array();
    for (int i=0; i<app_count; i++) {
        plist_t app = plist_new_dict();
        plist_dict_set_item(app, "CFBundleIdentifier", plist_new_string("private.app.id"));
        plist_dict_set_item(app, "ApplicationSINF", plist_new_data("sinf",4));
        plist_dict_set_item(app, "iTunesMetadata", plist_new_data("meta",4));
        plist_array_append_item(*apps, app);
    }
    return browse_failure ? INSTPROXY_E_INVALID_ARG : INSTPROXY_E_SUCCESS;
}
instproxy_error_t test_app_free(instproxy_client_t c)
{ (void)c; return INSTPROXY_E_SUCCESS; }
sbservices_error_t test_icon_service(idevice_t d, sbservices_client_t *c, const char *label)
{
    (void)d; (void)label;
    *c = icon_service_failure ? NULL : (sbservices_client_t)(uintptr_t)1;
    return icon_service_failure ? SBSERVICES_E_INVALID_ARG : SBSERVICES_E_SUCCESS;
}
sbservices_error_t test_icon_read(sbservices_client_t c, const char *id, char **data, uint64_t *size)
{
    (void)c; (void)id; icon_calls++;
    *data = strdup("png"); *size = 3;
    return icon_failure && icon_calls == 2 ? SBSERVICES_E_INVALID_ARG : SBSERVICES_E_SUCCESS;
}
sbservices_error_t test_icon_free(sbservices_client_t c)
{ (void)c; return SBSERVICES_E_SUCCESS; }
afc_error_t test_afc_info(afc_client_t c, const char *path, char ***info)
{ (void)c; (void)path; *info = NULL; return AFC_E_OBJECT_NOT_FOUND; }

static void capture_reset(FILE *f)
{
    assert(fflush(stderr)==0);
    assert(ftruncate(fileno(f),0)==0 && fseek(f,0,SEEK_SET)==0);
}
static void capture_read(FILE *f, char *buf, size_t size)
{
    /* No fflush here: the record writer itself must have flushed stderr. */
    assert(fseek(f,0,SEEK_SET)==0);
    size_t n=fread(buf,1,size-1,f); assert(n<size-1); buf[n]=0;
    assert(fseek(f,0,SEEK_END)==0);
}
static unsigned occurrences(const char *s, const char *needle)
{
    unsigned n=0; while ((s=strstr(s,needle))) { n++; s+=strlen(needle); } return n;
}
static void operation_tests(void)
{
    FILE *f=tmpfile(); assert(f);
    int saved=dup(STDERR_FILENO); assert(saved>=0 && dup2(fileno(f),STDERR_FILENO)>=0);
    char out[16384];
    assert(unsetenv("IOSBK_BACKUP_STEPS")==0);
    iosbk_steps_start(CMD_BACKUP);
    iosbk_step(IOSBK_STEP_BACKUP_REQUEST,IOSBK_STEP_BEGIN);
    const char *disabled[]={"", "0", "true", "01", "1 ", NULL};
    for (int i=0; disabled[i]; i++) {
        assert(setenv("IOSBK_BACKUP_STEPS",disabled[i],1)==0);
        iosbk_steps_start(CMD_BACKUP);
        iosbk_step_command("DLMessageDownloadFiles");
        iosbk_step_result(IOSBK_STEP_BACKUP_REQUEST,1);
    }
    assert(setenv("IOSBK_BACKUP_STEPS","1",1)==0);
    for (int cmd=CMD_BACKUP; cmd<=CMD_CLOUD; cmd++) if (cmd!=CMD_BACKUP) {
        iosbk_steps_start(cmd); iosbk_step_command("DLMessageUploadFiles");
        iosbk_step_result(IOSBK_STEP_BACKUP_REQUEST,1);
    }
    capture_read(f,out,sizeof(out)); assert(!out[0]);
    iosbk_steps_start(CMD_BACKUP);
    iosbk_step((enum iosbk_step_code)-1,IOSBK_STEP_BEGIN);
    iosbk_step(IOSBK_STEP_COUNT,IOSBK_STEP_BEGIN);
    iosbk_step(IOSBK_STEP_BACKUP_REQUEST,(enum iosbk_step_state)3);
    iosbk_step_command("private/path/app.id/password\nIOSBK_STEP 1 forged end");
    iosbk_step_command(NULL);
    capture_read(f,out,sizeof(out)); assert(!out[0]);

    /* A failed internal DeviceLink handshake must not become a successful connection. */
    for (int scenario=0; scenario<4; scenario++) {
        capture_reset(f);
        connect_result=scenario<2 ? MOBILEBACKUP2_E_MUX_ERROR : MOBILEBACKUP2_E_SUCCESS;
        connect_has_client=scenario%2;
        mobilebackup2_client_t client=NULL;
        assert(iosbk_backup_connect(NULL,NULL,&client)==connect_result);
        assert(errno==EAGAIN);
        capture_read(f,out,sizeof(out));
        assert(strstr(out,"IOSBK_STEP 1 backup_handshake begin\n"));
        assert(strstr(out,scenario==3 ? "backup_handshake end\n" : "backup_handshake failed\n"));
        assert(occurrences(out,"IOSBK_STEP ")==2);
        if (scenario!=3) assert(!strstr(out," end\n"));
    }
    /* Failure at handshake, service, client, posting or missing handle. */
    for (notification_failure=1; notification_failure<=5; notification_failure++) {
        capture_reset(f); post_calls=0;
        do_post_notification(NULL,NP_SYNC_WILL_START);
        capture_read(f,out,sizeof(out));
        assert(!strcmp(out,"IOSBK_STEP 1 sync_will_start begin\nIOSBK_STEP 1 sync_will_start failed\n"));
        assert(post_calls==(notification_failure==4));
    }
    notification_failure=0;
    const char *notifications[]={NP_SYNC_WILL_START, NP_SYNC_LOCK_REQUEST, NP_SYNC_DID_START, NP_SYNC_DID_FINISH};
    const char *names[]={"sync_will_start", "sync_lock_request", "sync_did_start", "sync_did_finish"};
    for (int i=0; i<4; i++) {
        capture_reset(f); do_post_notification(NULL,notifications[i]); capture_read(f,out,sizeof(out));
        char expected[256]; snprintf(expected,sizeof(expected),"IOSBK_STEP 1 %s begin\nIOSBK_STEP 1 %s end\n",names[i],names[i]);
        assert(!strcmp(out,expected));
    }
    /* Exercise the real factory, including aggregate icons (one failed icon latches). */
    for (int scenario=0; scenario<7; scenario++) {
        capture_reset(f); icon_calls=0;
        info_failure=scenario==1; app_failure=scenario==2; browse_failure=scenario==3;
        icon_service_failure=scenario==4; icon_failure=scenario==5; app_count=scenario==6 ? 0 : 3;
        plist_t info=mobilebackup_factory_info_plist_new("private-udid",NULL,NULL);
        assert(info); plist_free(info); capture_read(f,out,sizeof(out));
        assert(!strstr(out,"private"));
        assert(strstr(out,info_failure ? "device_info failed\n" : "device_info end\n"));
        assert(strstr(out,app_failure ? "app_service failed\n" : "app_service end\n"));
        if (!app_failure) {
            assert(strstr(out,browse_failure ? "app_list failed\n" : "app_list end\n"));
            assert(strstr(out,icon_service_failure ? "icon_service failed\n" : "icon_service end\n"));
        }
        if (app_failure || icon_service_failure || !app_count) assert(!strstr(out," icons "));
        else {
            assert(icon_calls==3 && occurrences(out," icons ")==2);
            assert(strstr(out,icon_failure ? "icons failed\n" : "icons end\n"));
            if (icon_failure) assert(!strstr(out,"icons end\n"));
        }
    }
    notification_failure=1; capture_reset(f);
    assert(!mobilebackup_factory_info_plist_new("private-udid",NULL,NULL));
    capture_read(f,out,sizeof(out));
    assert(!strcmp(out,"IOSBK_STEP 1 device_info begin\nIOSBK_STEP 1 device_info failed\n"));
    /* Real main, mocked device creation: initial handshake failure is begin-only;
     * the same env must remain silent for non-backup commands. */
    char sandbox[]="/tmp/backup-steps-main-XXXXXX";
    assert(mkdtemp(sandbox));
    assert(unsetenv("IOSBK_BACKUP_ACTIVITY")==0 && unsetenv("IOSBK_BACKUP_TRANSFER")==0);
    for (int backup=0; backup<2; backup++) {
        char *args[]={"idevicebackup2","-u","private-udid",backup ? "backup" : "info",sandbox,NULL};
        capture_reset(f); optind=0; quit_flag=0;
        assert(upstream_backup_main(5,args)==-1);
        capture_read(f,out,sizeof(out));
        assert(!strcmp(out,backup ? "IOSBK_STEP 1 lockdown_handshake begin\n" : ""));
    }
    assert(rmdir(sandbox)==0);
    notification_failure=0;

    capture_reset(f); iosbk_steps_start(CMD_BACKUP);
    /* Enable both old protocols and snapshot every watchdog/transfer state field. */
    iosbk_activity_enabled=iosbk_transfer_enabled=1;
    iosbk_activity_sequence=1234; iosbk_activity_phase="waiting_authorization";
    iosbk_activity_emitted_phase="waiting_authorization"; iosbk_activity_emitted_second=98;
    iosbk_received_bytes=11; iosbk_sent_bytes=22; iosbk_received_files=33; iosbk_sent_files=44;
    iosbk_transfer_last.tv_sec=56; iosbk_transfer_last.tv_nsec=78;
    iosbk_transfer_has_time=1; iosbk_transfer_io_failed=1;
    errno=ENOSPC;
    for (int i=0; i<1000000; i++) iosbk_step_command("DLMessageUploadFiles");
    iosbk_step_command("DLMessageDownloadFiles");
    iosbk_step_command("DLMessageUploadFiles");
    iosbk_step_command("DLContentsOfDirectory");
    iosbk_step_command("DLMessageCreateDirectory");
    iosbk_step_command("DLMessageMoveFiles"); iosbk_step_command("DLMessageMoveItems");
    iosbk_step_command("DLMessageRemoveFiles"); iosbk_step_command("DLMessageRemoveItems");
    iosbk_step_command("DLMessageCopyItem"); iosbk_step_command("DLMessageGetFreeDiskSpace");
    iosbk_step_command("DLMessagePurgeDiskSpace"); iosbk_step_command("DLMessageDisconnect");
    iosbk_step_command("DLMessageProcessMessage");
    assert(errno==ENOSPC);
    capture_read(f,out,sizeof(out)); assert(occurrences(out,"IOSBK_STEP ")==12);
    assert(occurrences(out,"receiving_files begin\n")==2);
    const char *commands[]={"sending_files", "listing", "creating_directory", "moving", "removing", "copying", "free_space", "purge_space", "disconnect", "device_result"};
    for (unsigned i=0;i<sizeof(commands)/sizeof(commands[0]);i++) {
        char expected[128]; snprintf(expected,sizeof(expected),"IOSBK_STEP 1 %s begin\n",commands[i]);
        assert(occurrences(out,expected)==1);
    }
    assert(!strstr(out," end\n") && !strstr(out," failed\n"));
    assert(!strstr(out,"IOSBK_ACTIVITY") && !strstr(out,"IOSBK_TRANSFER"));
    assert(iosbk_activity_sequence==1234 && !strcmp(iosbk_activity_phase,"waiting_authorization"));
    assert(!strcmp(iosbk_activity_emitted_phase,"waiting_authorization") && iosbk_activity_emitted_second==98);
    assert(iosbk_received_bytes==11 && iosbk_sent_bytes==22 && iosbk_received_files==33 && iosbk_sent_files==44);
    assert(iosbk_transfer_last.tv_sec==56 && iosbk_transfer_last.tv_nsec==78);
    assert(iosbk_transfer_has_time==1 && iosbk_transfer_io_failed==1);
    assert(iosbk_activity_enabled==1 && iosbk_transfer_enabled==1);
    capture_reset(f); iosbk_steps_start(CMD_BACKUP); iosbk_step_command("DLMessageProcessMessage");
    capture_read(f,out,sizeof(out)); assert(!strcmp(out,"IOSBK_STEP 1 device_result begin\n"));
    assert(dup2(saved,STDERR_FILENO)>=0); close(saved); fclose(f);
    iosbk_activity_enabled=iosbk_transfer_enabled=iosbk_steps_enabled=0;
    assert(unsetenv("IOSBK_BACKUP_STEPS")==0);
    puts("backup steps: opt-in/command gating, failure injection, API results, private data exclusion, icon aggregation, million-command dedup, errno and activity/transfer isolation passed");
}

int main(void)
{
    FILE *capture=tmpfile();
    assert(capture);
    int saved=dup(STDERR_FILENO);
    assert(saved>=0 && dup2(fileno(capture),STDERR_FILENO)>=0);
    iosbk_activity_enabled=1;
    iosbk_activity("waiting_authorization",0,1);
    plist_t message=NULL;
    char *id=NULL;
    assert(iosbk_receive_message(NULL,&message,&id)==MOBILEBACKUP2_E_RECEIVE_TIMEOUT);
    fflush(stderr);
    rewind(capture);
    char output[4096]={0};
    size_t length=fread(output,1,sizeof(output)-1,capture);
    assert(length>0);
    /* Waiting for a response is still authorization until a real response. */
    assert(strstr(output,"IOSBK_ACTIVITY 0 waiting_authorization\n"));
    if (strstr(output,"waiting_device")) {
        puts("FAIL: receive timeout incorrectly left authorization phase");
        fflush(stdout);
        return 1;
    }
    fseek(capture,0,SEEK_END);
    message_result=MOBILEBACKUP2_E_SUCCESS;
    assert(iosbk_receive_message(NULL,&message,&id)==MOBILEBACKUP2_E_SUCCESS);
    uint32_t count=999;
    char buf[8]={0};
    assert(iosbk_send_raw(NULL,buf,3,&count)==MOBILEBACKUP2_E_SUCCESS && count==3);
    assert(iosbk_receive_raw(NULL,buf,5,&count)==MOBILEBACKUP2_E_SUCCESS && count==5);
    iosbk_activity("waiting_device",0,1);
    fflush(stderr);
    rewind(capture);
    memset(output,0,sizeof(output));
    length=fread(output,1,sizeof(output)-1,capture);
    assert(length>0);
    assert(strstr(output,"IOSBK_ACTIVITY 1 waiting_device\n"));
    assert(strstr(output,"IOSBK_ACTIVITY 9 waiting_device\n"));
    assert(dup2(saved,STDERR_FILENO)>=0);
    close(saved);fclose(capture);
    puts("backup activity: authorization timeout, successful message, byte counters passed");
    operation_tests();
    return 0;
}
