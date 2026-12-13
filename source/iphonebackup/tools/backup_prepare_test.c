#define _GNU_SOURCE 1
#include <unistd.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <stdarg.h>
static int test_info_openat(int, const char *, int, ...);
static int test_info_unlinkat(int, const char *, int);
static ssize_t test_info_write(int, const void *, size_t);
static int test_info_close(int);
#define openat test_info_openat
#define unlinkat test_info_unlinkat
#define write test_info_write
#define close test_info_close
/* Real patched CLI + real AF_UNIX SOCK_SEQPACKET/SCM_RIGHTS, offline only.
 * Device/library boundaries below are fakes; filesystem and gate are real.
 * Build after the full sorted patch chain, with the CLI's normal libraries. */
#define main upstream_backup_main
#define idevice_new_with_options test_device_new
#define idevice_free test_device_free
#define idevice_get_device_version test_device_version
#define lockdownd_client_new_with_handshake test_handshake
#define lockdownd_client_free test_lockdown_free
#define lockdownd_get_value test_value
#define lockdownd_start_service test_service
#define lockdownd_start_service_with_escrow_bag test_service_escrow
#define np_client_new test_np_new
#define np_client_free test_np_free
#define np_set_notify_callback test_np_callback
#define np_observe_notifications test_np_observe
#define np_post_notification test_np_post
#define afc_client_new test_afc_new
#define afc_client_free test_afc_free
#define afc_file_open test_afc_open
#define afc_file_close test_afc_close
#define afc_file_lock test_afc_lock
#define afc_get_file_info_plist test_afc_info
#define mobilebackup2_client_new test_mb_new
#define mobilebackup2_client_free test_mb_free
#define mobilebackup2_version_exchange test_exchange
#define mobilebackup2_send_request test_request
#define mobilebackup2_receive_message test_message
#define mobilebackup2_send_raw test_send_raw
#define mobilebackup2_receive_raw test_receive_raw
#define mobilebackup2_send_status_response test_status
#define instproxy_client_start_service test_instproxy
#include "idevicebackup2.c"
#undef main
#undef idevice_new_with_options
#undef idevice_free
#undef idevice_get_device_version
#undef lockdownd_client_new_with_handshake
#undef lockdownd_client_free
#undef lockdownd_get_value
#undef lockdownd_start_service
#undef lockdownd_start_service_with_escrow_bag
#undef np_client_new
#undef np_client_free
#undef np_set_notify_callback
#undef np_observe_notifications
#undef np_post_notification
#undef afc_client_new
#undef afc_client_free
#undef afc_file_open
#undef afc_file_close
#undef afc_file_lock
#undef afc_get_file_info_plist
#undef mobilebackup2_client_new
#undef mobilebackup2_client_free
#undef mobilebackup2_version_exchange
#undef mobilebackup2_send_request
#undef mobilebackup2_receive_message
#undef mobilebackup2_send_raw
#undef mobilebackup2_receive_raw
#undef mobilebackup2_send_status_response
#undef instproxy_client_start_service
#undef openat
#undef unlinkat
#undef write
#undef close
#include <assert.h>
#include <pthread.h>
#include <sys/file.h>
#include <sys/wait.h>

#define CHECK(e) do { if (!(e)) { fprintf(stderr,"FAIL %d: %s errno=%d\n",__LINE__,#e,errno); abort(); } } while (0)
static unsigned cases;
static int device_calls, request_calls, message_calls, raw_calls, status_calls;
static int main_error_first, sync_locked, mb_alive, afc_alive, np_alive;
static np_client_t observed_np;
static char bootstrap[PATH_MAX], target[PATH_MAX], info_file[PATH_MAX], saved_info[PATH_MAX];
static unsigned char sent[32768];
static size_t sent_size;

enum info_kind {
    INFO_IDLE, UDID_SYMLINK, UDID_SYMLINK_NO_WRITER, INFO_SYMLINK,
    INFO_DANGLING_SYMLINK, INFO_INSERT_SYMLINK, UDID_SWAP_AFTER_OPEN,
    INFO_HARDLINK, NEW_UDID, NEW_UDID_NO_WRITER, INFO_SHORT_EINTR,
    INFO_WRITE_ERROR, INFO_ZERO_WRITE, INFO_CLOSE_ERROR
};
static enum info_kind info_kind;
static int info_fd = -1, info_opens, info_writes, info_closes, info_swaps;
static char device_dir[PATH_MAX], pinned_dir[PATH_MAX], saved_old_dir[PATH_MAX], saved_old_info[PATH_MAX];

/* Interpose only the tested CLI syscalls. Races mutate REAL directory entries;
 * all opens/unlinks/writes/closes still use the real filesystem. */
static int test_info_openat(int dir, const char *name, int flags, ...)
{
    mode_t mode = 0;
    if (flags & O_CREAT) { va_list ap; va_start(ap,flags); mode=va_arg(ap,int); va_end(ap); }
    int fd = openat(dir,name,flags,mode);
    if (info_kind!=INFO_IDLE && !strcmp(name,"u") && fd>=0) {
        CHECK((flags & (O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC))==(O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC));
        if (info_kind==UDID_SWAP_AFTER_OPEN && !info_swaps++) {
            CHECK(rename(device_dir,pinned_dir)==0);
            CHECK(symlink(saved_old_dir,device_dir)==0);
        }
    }
    if (info_kind!=INFO_IDLE && !strcmp(name,"Info.plist") && (flags & O_CREAT)) {
        info_opens++;
        CHECK((flags & (O_EXCL|O_NOFOLLOW|O_CLOEXEC))==(O_EXCL|O_NOFOLLOW|O_CLOEXEC));
        CHECK(mode==0666 && !(flags & O_TRUNC));
        if (fd>=0) { info_fd=fd; CHECK(fcntl(fd,F_GETFD)&FD_CLOEXEC); }
    }
    return fd;
}
static int test_info_unlinkat(int dir, const char *name, int flags)
{
    int result=unlinkat(dir,name,flags);
    if (info_kind==INFO_INSERT_SYMLINK && !strcmp(name,"Info.plist")) {
        CHECK(result==0 && flags==0);
        CHECK(symlinkat(saved_old_info,dir,name)==0); /* exactly between unlink and open */
        info_swaps++;
    }
    return result;
}
static ssize_t test_info_write(int fd, const void *data, size_t n)
{
    if (fd==info_fd) {
        info_writes++;
        if (info_kind==INFO_SHORT_EINTR && (info_writes==1 || info_writes==3)) { errno=EINTR; return -1; }
        if (info_kind==INFO_WRITE_ERROR && info_writes==2) { errno=ENOSPC; return -1; }
        if (info_kind==INFO_ZERO_WRITE) return 0;
        if ((info_kind==INFO_SHORT_EINTR || info_kind==INFO_WRITE_ERROR) && n>7) n=7;
    }
    return write(fd,data,n);
}
static int test_info_close(int fd)
{
    int tracked=info_fd>=0 && fd==info_fd;
    int result=close(fd);
    if (tracked) {
        info_fd=-1; info_closes++;
        if (info_kind==INFO_CLOSE_ERROR) { CHECK(result==0); errno=EIO; return -1; }
    }
    return result;
}

static void reset_gate(void)
{
    iosbk_prepare_cleanup();
    if (iosbk_prepare_writer >= 0) close(iosbk_prepare_writer);
    iosbk_prepare_writer = -1;
    iosbk_prepare_state = iosbk_prepare_enabled = iosbk_prepare_disconnected = iosbk_prepare_teardown = 0;
    quit_flag = passcode_requested = 0;
    iosbk_activity_enabled = iosbk_transfer_enabled = iosbk_steps_enabled = 0;
    iosbk_preserve_enabled = iosbk_preserve_error = 0;
    device_calls = request_calls = message_calls = raw_calls = status_calls = 0;
    main_error_first = sync_locked = mb_alive = afc_alive = np_alive = 0;
    observed_np = NULL; sent_size = 0; optind = 0; verbose = 1;
    info_kind=INFO_IDLE; info_fd=-1;
    info_opens=info_writes=info_closes=info_swaps=0;
    CHECK(unsetenv("IOSBK_BACKUP_ACTIVITY") == 0);
    CHECK(unsetenv("IOSBK_BACKUP_TRANSFER") == 0);
    CHECK(unsetenv("IOSBK_BACKUP_STEPS") == 0);
    CHECK(unsetenv("IOSBK_BACKUP_PREPARE_FD") == 0);
}

static void put_info(const char *path, const char *key, const char *value)
{
    plist_t p = plist_new_dict(); CHECK(p);
    plist_dict_set_item(p,key,plist_new_string(value));
    CHECK(plist_write_to_file(p,path,PLIST_FORMAT_XML,0) == PLIST_ERR_SUCCESS);
    plist_free(p);
}
static void check_info(const char *path, const char *key, const char *value)
{
    plist_t p = NULL;
    CHECK(plist_read_from_file(path,&p,NULL) == PLIST_ERR_SUCCESS && p);
    char *s = NULL; plist_get_string_val(plist_dict_get_item(p,key),&s);
    CHECK(s && !strcmp(s,value)); free(s); plist_free(p);
}
static void put_data(const char *path, const char *data)
{
    FILE *f = fopen(path,"wb"); CHECK(f);
    CHECK(fwrite(data,1,strlen(data),f) == strlen(data)); CHECK(fclose(f) == 0);
}
static int empty_dir(const char *path)
{
    DIR *d = opendir(path); CHECK(d); int empty = 1;
    for (struct dirent *e; (e=readdir(d));)
        if (strcmp(e->d_name,".") && strcmp(e->d_name,"..")) empty=0;
    CHECK(closedir(d) == 0); return empty;
}
static int fd_count(void)
{
    DIR *d = opendir("/proc/self/fd"); CHECK(d); int n = 0;
    while (readdir(d)) n++;
    CHECK(closedir(d) == 0); return n;
}
static void wait_ok(pid_t pid)
{
    int status; CHECK(waitpid(pid,&status,0) == pid);
    CHECK(WIFEXITED(status) && WEXITSTATUS(status) == 0);
}
static void socket_pair(int pair[2])
{
    int original[2]; CHECK(socketpair(AF_UNIX,SOCK_SEQPACKET|SOCK_CLOEXEC,0,original) == 0);
    for (int i=0;i<2;i++) {
        pair[i]=fcntl(original[i],F_DUPFD_CLOEXEC,10); CHECK(pair[i]>=10); close(original[i]);
    }
}
static ssize_t timed_recv(int fd, void *buf, size_t size)
{
    struct pollfd p={fd,POLLIN,0}; CHECK(poll(&p,1,3000)>0);
    return recv(fd,buf,size,0);
}
static void ready_packet(int fd)
{
    unsigned char byte[2]; CHECK(timed_recv(fd,byte,sizeof(byte))==1 && byte[0]=='R');
}
static void send_packet(int fd, const void *payload, size_t n, const int *fds, size_t count)
{
    union { struct cmsghdr align; unsigned char bytes[CMSG_SPACE(32*sizeof(int))]; } control;
    struct iovec iov={(void *)payload,n}; struct msghdr msg={0};
    msg.msg_iov=&iov; msg.msg_iovlen=1;
    if (count) {
        CHECK(count<=32); msg.msg_control=control.bytes; msg.msg_controllen=CMSG_SPACE(count*sizeof(int));
        memset(control.bytes,0,msg.msg_controllen);
        struct cmsghdr *c=CMSG_FIRSTHDR(&msg); c->cmsg_level=SOL_SOCKET; c->cmsg_type=SCM_RIGHTS;
        c->cmsg_len=CMSG_LEN(count*sizeof(int)); memcpy(CMSG_DATA(c),fds,count*sizeof(int));
    }
    CHECK(sendmsg(fd,&msg,MSG_NOSIGNAL)==(ssize_t)n);
}

enum response_kind {
    VALID_LOCK, VALID_NO_LOCK, VALID_FULL, VALID_FORCE_FULL, VALID_DISMISS,
    BAD_VERSION, BAD_WRITER, NO_NUL, EXTRA_NUL, EMPTY_PATH, RELATIVE_PATH,
    MISSING_PATH, FILE_PATH, DOT_PATH, BAD_UTF8, EXTRA_RIGHTS, MISSING_RIGHTS,
    UNEXPECTED_RIGHTS, FILE_RIGHT, WRONG_DIRECTORY, TRUNCATED_DATA, TRUNCATED_RIGHTS,
    PARENT_EOF, CANCEL_WAIT, NP_EMPTY_WAIT, NP_NULL_WAIT
};
static int success_kind(enum response_kind kind) { return kind<=VALID_DISMISS; }
static void responder(int fd, enum response_kind kind)
{
    ready_packet(fd);
    if (kind==PARENT_EOF) { close(fd); _exit(0); }
    if (kind>=CANCEL_WAIT) { char b; CHECK(timed_recv(fd,&b,1)==0); close(fd); _exit(0); }
    unsigned char payload[PATH_MAX+1024];
    payload[0]=1; payload[1]=kind==VALID_NO_LOCK ? 0 : 1;
    strcpy((char *)payload+2,target); size_t n=strlen(target)+3;
    int dir=open(target,O_RDONLY|O_DIRECTORY|O_CLOEXEC); CHECK(dir>=0);
    CHECK(flock(dir,LOCK_EX|LOCK_NB)==0);
    int fds[32]; for (int i=0;i<32;i++) fds[i]=dir;
    size_t count=payload[1]; int extra=-1;
    switch (kind) {
    case BAD_VERSION: payload[0]=2; break;
    case BAD_WRITER: payload[1]=2; break;
    case NO_NUL: n--; break;
    case EXTRA_NUL: payload[n++]=0; break;
    case EMPTY_PATH: payload[2]=0; n=3; break;
    case RELATIVE_PATH: strcpy((char *)payload+2,"relative"); n=11; break;
    case MISSING_PATH: strcpy((char *)payload+2,"/this-path-does-not-exist-iosbk"); n=strlen((char *)payload+2)+3; break;
    case FILE_PATH: strcpy((char *)payload+2,info_file); n=strlen(info_file)+3; break;
    case DOT_PATH: strcat((char *)payload+2,"/../"); n=strlen((char *)payload+2)+3; break;
    case BAD_UTF8: payload[2]='/'; payload[3]=0xc0; payload[4]=0xaf; payload[5]=0; n=6; break;
    case EXTRA_RIGHTS: count=2; break;
    case MISSING_RIGHTS: count=0; break;
    case UNEXPECTED_RIGHTS: payload[1]=0; count=1; break;
    case FILE_RIGHT: extra=open(info_file,O_RDONLY|O_CLOEXEC); CHECK(extra>=0); fds[0]=extra; break;
    case WRONG_DIRECTORY: extra=open(bootstrap,O_RDONLY|O_DIRECTORY|O_CLOEXEC); CHECK(extra>=0); fds[0]=extra; break;
    case TRUNCATED_DATA: memset(payload+2,'x',sizeof(payload)-3); payload[2]='/'; payload[sizeof(payload)-1]=0; n=sizeof(payload); break;
    case TRUNCATED_RIGHTS: count=32; break;
    default: break;
    }
    if (success_kind(kind)) {
        /* This represents the parent's slow baseline preparation AFTER R. */
        CHECK(empty_dir(bootstrap));
        if (kind!=VALID_FULL) put_info(info_file,"Marker","old-baseline");
        else CHECK(unlink(info_file)==0);
        if (kind==VALID_DISMISS) usleep(300000);
    }
    send_packet(fd,payload,n,fds,count);
    close(dir); if (extra>=0) close(extra);
    char b; CHECK(timed_recv(fd,&b,1)==0); /* sole event, then child closes */
    close(fd); _exit(0);
}
static void *notify_later(void *arg)
{
    enum response_kind kind=(enum response_kind)(intptr_t)arg;
    usleep(100000);
    if (kind==CANCEL_WAIT) notify_cb(NP_SYNC_CANCEL_REQUEST,NULL);
    else if (kind==NP_EMPTY_WAIT) notify_cb("",NULL);
    else if (kind==NP_NULL_WAIT) notify_cb(NULL,NULL);
    else notify_cb("com.apple.LocalAuthentication.ui.dismissed",NULL);
    return NULL;
}
static char *capture_text(FILE *f)
{
    CHECK(fflush(NULL)==0 && fseek(f,0,SEEK_END)==0);
    long n=ftell(f); CHECK(n>=0);
    char *s=calloc(1,(size_t)n+1); CHECK(s);
    CHECK(fseek(f,0,SEEK_SET)==0 && fread(s,1,(size_t)n,f)==(size_t)n);
    return s;
}
static void gate_case(enum response_kind kind)
{
    reset_gate(); CHECK(setenv("IOSBK_BACKUP_PREPARE_FD","3",1)==0);
    put_info(info_file,"Marker","untouched");
    CHECK(unlink(saved_info)==0 || errno==ENOENT); CHECK(link(info_file,saved_info)==0);
    int pair[2]; socket_pair(pair); pid_t pid=fork(); CHECK(pid>=0);
    if (!pid) { close(pair[1]); responder(pair[0],kind); }
    close(pair[0]); CHECK(dup2(pair[1],3)==3); close(pair[1]);
    CHECK(iosbk_prepare_start(CMD_BACKUP)==0);
    char *directory=bootstrap, *path=NULL;
    plist_t fresh=plist_new_dict(); plist_dict_set_item(fresh,"Marker",plist_new_string("current-info"));
    plist_t m=plist_new_array(); plist_array_append_item(m,plist_new_string("DLMessageDownloadFiles"));
    plist_array_append_item(m,plist_new_array());
    FILE *out=tmpfile(), *err=tmpfile(); CHECK(out && err);
    int stdout_copy=dup(1), stderr_copy=dup(2); CHECK(stdout_copy>=0 && stderr_copy>=0);
    CHECK(dup2(fileno(out),1)==1 && dup2(fileno(err),2)==2);
    pthread_t thread; int threaded=kind>=CANCEL_WAIT || kind==VALID_DISMISS;
    if (threaded) CHECK(pthread_create(&thread,NULL,notify_later,(void *)(intptr_t)kind)==0);
    int before=fd_count(), full=-1;
    iosbk_activity_sequence=57; iosbk_activity_phase="waiting_authorization";
    iosbk_received_bytes=11; iosbk_sent_bytes=22;
    int result=iosbk_prepare_before_dispatch(m,"DLMessageDownloadFiles",&directory,&path,&fresh,"u",kind==VALID_FORCE_FULL,&full);
    if (threaded) CHECK(pthread_join(thread,NULL)==0);
    wait_ok(pid);
    CHECK(iosbk_activity_sequence==57 && !strcmp(iosbk_activity_phase,"waiting_authorization"));
    CHECK(iosbk_received_bytes==11 && iosbk_sent_bytes==22 && !raw_calls && !request_calls);
    if (success_kind(kind)) {
        CHECK(result==0 && iosbk_prepare_state==2 && !fresh && !strcmp(directory,target));
        CHECK(full==(kind==VALID_FULL || kind==VALID_FORCE_FULL));
        check_info(info_file,"Marker","current-info");
        if (kind!=VALID_FULL) check_info(saved_info,"Marker","old-baseline");
        CHECK(iosbk_prepare_before_dispatch(m,"DLMessageDownloadFiles",&directory,&path,&fresh,"u",0,&full)==0);
        CHECK(iosbk_prepare_before_dispatch(m,"DLMessageUploadFiles",&directory,&path,&fresh,"u",0,&full)==0);
        CHECK(fd_count()==before-1+(kind!=VALID_NO_LOCK));
        if (kind!=VALID_NO_LOCK) {
            struct stat a,b; CHECK(fstat(iosbk_prepare_writer,&a)==0 && stat(target,&b)==0);
            CHECK(S_ISDIR(a.st_mode) && a.st_dev==b.st_dev && a.st_ino==b.st_ino);
            CHECK(fcntl(iosbk_prepare_writer,F_GETFD)&FD_CLOEXEC);
            int competitor=open(target,O_RDONLY|O_DIRECTORY); CHECK(competitor>=0);
            CHECK(flock(competitor,LOCK_EX|LOCK_NB)<0 && (errno==EAGAIN || errno==EWOULDBLOCK));
            close(competitor); /* sender is dead; child's received OFD still holds lock */
        }
    } else {
        CHECK(result<0 && iosbk_prepare_state==-1 && directory==bootstrap && fresh && !path);
        CHECK(iosbk_prepare_writer==-1 && fd_count()==before-1);
        check_info(info_file,"Marker","untouched");
        CHECK(iosbk_prepare_before_dispatch(m,"DLMessageDownloadFiles",&directory,&path,&fresh,"u",0,&full)<0);
    }
    CHECK(empty_dir(bootstrap));
    char *log=capture_text(err), *text=capture_text(out);
    CHECK(strstr(log,"device ready;") && !strstr(log,target) && !strstr(log,"current-info"));
    CHECK(!strstr(log,"authorization succeeded") && !strstr(log,"IOSBK_ACTIVITY") && !strstr(log,"IOSBK_TRANSFER"));
    CHECK(success_kind(kind) ? strstr(text,full ? "Full backup mode." : "Incremental backup mode.")!=NULL : !strstr(text,"backup mode."));
    CHECK(dup2(stdout_copy,1)==1 && dup2(stderr_copy,2)==2); close(stdout_copy); close(stderr_copy);
    free(log); free(text); fclose(out); fclose(err); free(path); plist_free(fresh); plist_free(m);
    reset_gate(); cases++;
}

static void command_tests(void)
{
    reset_gate(); int pair[2]; socket_pair(pair);
    iosbk_prepare_enabled=1; iosbk_prepare_socket=pair[1];
    const char *ignored[]={"DLMessageProcessMessage","DLMessageDisconnect","DLMessageDeviceReady","DeviceReady","DLMessagePing","Ping","unknown",NULL};
    char *directory=bootstrap, *path=NULL; plist_t fresh=plist_new_dict(); int full=-1;
    for (int i=0;ignored[i];i++) {
        plist_t m=plist_new_array(); plist_array_append_item(m,plist_new_string(ignored[i]));
        CHECK(iosbk_prepare_command(m,ignored[i])==0);
        CHECK(iosbk_prepare_before_dispatch(m,ignored[i],&directory,&path,&fresh,"u",0,&full)==0);
        CHECK(iosbk_prepare_state==0); plist_free(m);
    }
    unsigned char byte; CHECK(recv(pair[0],&byte,1,MSG_DONTWAIT)<0 && errno==EAGAIN);
    int ok=1; CHECK(iosbk_prepare_result(0,&ok)==-1 && !ok);
    CHECK(iosbk_prepare_result(-17,NULL)==-17); /* retain device terminal explanation */
    plist_t malformed=plist_new_array(); plist_array_append_item(malformed,plist_new_string("DLMessageDownloadFiles"));
    CHECK(iosbk_prepare_before_dispatch(malformed,"DLMessageDownloadFiles",&directory,&path,&fresh,"u",0,&full)<0);
    CHECK(recv(pair[0],&byte,1,MSG_DONTWAIT)==0); close(pair[0]);
    CHECK(directory==bootstrap && fresh && !path); plist_free(malformed); plist_free(fresh);
    reset_gate(); CHECK(iosbk_prepare_before_dispatch(NULL,NULL,NULL,NULL,NULL,NULL,0,NULL)==0);
    CHECK(iosbk_prepare_result(0,NULL)==0);
    notify_cb("",NULL); CHECK(!quit_flag && !iosbk_prepare_disconnected);
    const char *off[]={"", "0", "1", "03", "3 ", NULL};
    for (int i=0;off[i];i++) {
        CHECK(setenv("IOSBK_BACKUP_PREPARE_FD",off[i],1)==0);
        CHECK(iosbk_prepare_start(CMD_BACKUP)==0 && !iosbk_prepare_enabled);
    }
    CHECK(setenv("IOSBK_BACKUP_PREPARE_FD","3",1)==0);
    for (int cmd=CMD_RESTORE;cmd<=CMD_CLOUD;cmd++) CHECK(iosbk_prepare_start(cmd)==0 && !iosbk_prepare_enabled);
    CHECK(iosbk_prepare_path("/tmp/旧备份"));
    CHECK(!iosbk_prepare_path("/tmp//bad") && !iosbk_prepare_path("/tmp/./bad") && !iosbk_prepare_path("/tmp/../bad"));
    /* All implemented file commands, including Upload's ignored arg 1. */
    const char *valid[]={"DLMessageDownloadFiles","DLMessageUploadFiles","DLContentsOfDirectory","DLMessageCreateDirectory","DLMessageMoveFiles","DLMessageMoveItems","DLMessageRemoveFiles","DLMessageRemoveItems","DLMessageCopyItem","DLMessageGetFreeDiskSpace","DLMessagePurgeDiskSpace",NULL};
    for (int i=0;valid[i];i++) {
        plist_t m=plist_new_array(); plist_array_append_item(m,plist_new_string(valid[i]));
        if (i==0 || i==1 || i==6 || i==7) plist_array_append_item(m,plist_new_array());
        else if (i==4 || i==5) plist_array_append_item(m,plist_new_dict());
        else if (i<9) plist_array_append_item(m,plist_new_string("u/file"));
        if (i==1) { plist_array_append_item(m,plist_new_real(0)); plist_array_append_item(m,plist_new_uint(0)); }
        if (i==8) plist_array_append_item(m,plist_new_string("u/copy"));
        CHECK(iosbk_prepare_command(m,valid[i])==1); plist_free(m);
    }
    int devnull=open("/dev/null",O_RDONLY); CHECK(devnull>=0); CHECK(dup2(devnull,3)==3); if (devnull!=3) close(devnull);
    iosbk_prepare_state=0; CHECK(iosbk_prepare_start(CMD_BACKUP)<0); CHECK(fcntl(3,F_GETFD)<0 && errno==EBADF);
    int stream[2]; CHECK(socketpair(AF_UNIX,SOCK_STREAM,0,stream)==0);
    int peer=fcntl(stream[1],F_DUPFD_CLOEXEC,10); CHECK(peer>=10); close(stream[1]);
    CHECK(dup2(stream[0],3)==3); if (stream[0]!=3) close(stream[0]); iosbk_prepare_state=0;
    CHECK(iosbk_prepare_start(CMD_BACKUP)<0); close(peer);
    reset_gate(); cases++;
}

/* Fakes allow actual main to request once, pause, then consume the original
 * pending DownloadFiles and continue into the terminal result. */
idevice_error_t test_device_new(idevice_t *d,const char *id,enum idevice_options opts)
{ (void)id; (void)opts; device_calls++; *d=(idevice_t)(uintptr_t)1; return IDEVICE_E_SUCCESS; }
idevice_error_t test_device_free(idevice_t d) { (void)d; return IDEVICE_E_SUCCESS; }
unsigned int test_device_version(idevice_t d) { (void)d; return 0x0f0000; }
lockdownd_error_t test_handshake(idevice_t d,lockdownd_client_t *c,const char *label)
{ (void)d; (void)label; *c=(lockdownd_client_t)(uintptr_t)1; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t test_lockdown_free(lockdownd_client_t c) { (void)c; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t test_value(lockdownd_client_t c,const char *domain,const char *key,plist_t *p)
{
    (void)c; *p=NULL;
    if (!domain && !key) {
        *p=plist_new_dict(); const char *fields[]={"BuildVersion","DeviceName","ProductType","ProductVersion","SerialNumber",NULL};
        for (int i=0;fields[i];i++) plist_dict_set_item(*p,fields[i],plist_new_string("current-device-info"));
    }
    return LOCKDOWN_E_SUCCESS;
}
lockdownd_error_t test_service(lockdownd_client_t c,const char *id,lockdownd_service_descriptor_t *s)
{ (void)c; (void)id; *s=calloc(1,sizeof(**s)); CHECK(*s); (*s)->port=1; return LOCKDOWN_E_SUCCESS; }
lockdownd_error_t test_service_escrow(lockdownd_client_t c,const char *id,lockdownd_service_descriptor_t *s)
{ return test_service(c,id,s); }
np_error_t test_np_new(idevice_t d,lockdownd_service_descriptor_t s,np_client_t *c)
{ (void)d; (void)s; *c=(np_client_t)malloc(1); CHECK(*c); return NP_E_SUCCESS; }
np_error_t test_np_free(np_client_t c)
{ if (c==observed_np) { notify_cb("",NULL); np_alive=0; } free(c); return NP_E_SUCCESS; }
np_error_t test_np_callback(np_client_t c,np_notify_cb_t cb,void *data)
{ (void)cb; (void)data; observed_np=c; np_alive=1; return NP_E_SUCCESS; }
np_error_t test_np_observe(np_client_t c,const char **names)
{ (void)c; (void)names; return NP_E_SUCCESS; }
np_error_t test_np_post(np_client_t c,const char *name)
{ (void)c; (void)name; return NP_E_SUCCESS; }
afc_error_t test_afc_new(idevice_t d,lockdownd_service_descriptor_t s,afc_client_t *c)
{ (void)d; (void)s; *c=(afc_client_t)(uintptr_t)1; afc_alive=1; return AFC_E_SUCCESS; }
afc_error_t test_afc_free(afc_client_t c) { (void)c; afc_alive=0; return AFC_E_SUCCESS; }
afc_error_t test_afc_open(afc_client_t c,const char *name,afc_file_mode_t mode,uint64_t *handle)
{ (void)c; (void)name; (void)mode; *handle=42; return AFC_E_SUCCESS; }
afc_error_t test_afc_close(afc_client_t c,uint64_t handle)
{ (void)c; CHECK(handle==42 && !sync_locked); return AFC_E_SUCCESS; }
afc_error_t test_afc_lock(afc_client_t c,uint64_t handle,afc_lock_op_t op)
{ (void)c; CHECK(handle==42); sync_locked=op!=AFC_LOCK_UN; return AFC_E_SUCCESS; }
afc_error_t test_afc_info(afc_client_t c,const char *path,plist_t *p)
{ (void)c; (void)path; *p=NULL; return AFC_E_OBJECT_NOT_FOUND; }
mobilebackup2_error_t test_mb_new(idevice_t d,lockdownd_service_descriptor_t s,mobilebackup2_client_t *c)
{ (void)d; (void)s; *c=(mobilebackup2_client_t)(uintptr_t)1; mb_alive=1; return MOBILEBACKUP2_E_SUCCESS; }
mobilebackup2_error_t test_mb_free(mobilebackup2_client_t c)
{ (void)c; mb_alive=0; return MOBILEBACKUP2_E_SUCCESS; }
mobilebackup2_error_t test_exchange(mobilebackup2_client_t c,double versions[],char count,double *remote)
{ (void)c; (void)versions; (void)count; *remote=2.1; return MOBILEBACKUP2_E_SUCCESS; }
instproxy_error_t test_instproxy(idevice_t d,instproxy_client_t *c,const char *label)
{ (void)d; (void)label; *c=NULL; return INSTPROXY_E_INVALID_ARG; }
mobilebackup2_error_t test_request(mobilebackup2_client_t c,const char *request,const char *u,const char *source,plist_t opts)
{
    (void)c; CHECK(!strcmp(request,"Backup") && !strcmp(u,"u") && !strcmp(source,"u"));
    CHECK(!opts || !plist_dict_get_item(opts,"Manifest")); CHECK(++request_calls==1);
    CHECK(mb_alive && afc_alive && np_alive && sync_locked);
    if (iosbk_prepare_enabled) { CHECK(empty_dir(bootstrap)); CHECK(iosbk_prepare_state==0); }
    else check_info(info_file,"Device Name","current-device-info");
    return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_message(mobilebackup2_client_t c,plist_t *m,char **id)
{
    (void)c; CHECK(request_calls==1); *m=plist_new_array();
    if (!main_error_first && message_calls<2) {
        *id=strdup("DLMessageDownloadFiles"); plist_array_append_item(*m,plist_new_string(*id));
        plist_t files=plist_new_array(); plist_array_append_item(files,plist_new_string("u/old-data")); plist_array_append_item(*m,files);
    } else {
        *id=strdup("DLMessageProcessMessage"); plist_array_append_item(*m,plist_new_string(*id));
        plist_t p=plist_new_dict(); plist_dict_set_item(p,"ErrorCode",plist_new_uint(main_error_first ? 17 : 0));
        plist_array_append_item(*m,p);
    }
    message_calls++; return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_send_raw(mobilebackup2_client_t c,const char *data,uint32_t n,uint32_t *done)
{
    (void)c; CHECK(mb_alive && afc_alive && np_alive && sync_locked);
    if (iosbk_prepare_enabled) CHECK(iosbk_prepare_state==2);
    CHECK(sent_size+n<sizeof(sent)); memcpy(sent+sent_size,data,n); sent_size+=n; raw_calls++; *done=n;
    return MOBILEBACKUP2_E_SUCCESS;
}
mobilebackup2_error_t test_receive_raw(mobilebackup2_client_t c,char *data,uint32_t n,uint32_t *done)
{ (void)c; (void)data; (void)n; *done=0; CHECK(0); return MOBILEBACKUP2_E_UNKNOWN_ERROR; }
mobilebackup2_error_t test_status(mobilebackup2_client_t c,int code,const char *description,plist_t p)
{ (void)c; (void)description; (void)p; CHECK(code==0); status_calls++; return MOBILEBACKUP2_E_SUCCESS; }

static void cli_case(int enabled,int error_first)
{
    reset_gate(); put_info(info_file,"Marker","old-baseline");
    char old_data[PATH_MAX], status[PATH_MAX];
    CHECK(snprintf(old_data,sizeof(old_data),"%s/u/old-data",target)>0);
    CHECK(snprintf(status,sizeof(status),"%s/u/Status.plist",target)>0);
    put_data(old_data,"baseline-data"); put_info(status,"SnapshotState","finished");
    int pair[2]; socket_pair(pair);
    pid_t pid=fork(); CHECK(pid>=0);
    if (!pid) {
        close(pair[0]); CHECK(dup2(pair[1],3)==3); close(pair[1]);
        main_error_first=error_first;
        if (enabled) CHECK(setenv("IOSBK_BACKUP_PREPARE_FD","3",1)==0);
        char *args[]={"idevicebackup2","-u","u","backup",enabled ? bootstrap : target,NULL};
        int result=upstream_backup_main(5,args);
        CHECK(request_calls==1 && device_calls==1 && !sync_locked && !mb_alive && !afc_alive && !np_alive);
        if (error_first) { CHECK(result==-17 && !raw_calls && !status_calls && message_calls==1); }
        else {
            CHECK(result==0 && message_calls==3 && raw_calls>0 && status_calls==2);
            CHECK(memmem(sent,sent_size,"baseline-data",13));
            check_info(info_file,"Device Name","current-device-info");
            if (enabled) CHECK(iosbk_prepare_writer>=0 && fcntl(iosbk_prepare_writer,F_GETFD)>=0);
        }
        fflush(NULL); _exit(0);
    }
    close(pair[1]);
    if (enabled && !error_first) {
        ready_packet(pair[0]); CHECK(empty_dir(bootstrap));
        /* Publish the complete baseline only now; keep parent socket alive. */
        put_info(info_file,"Marker","prepared-old-info");
        int lock=open(target,O_RDONLY|O_DIRECTORY); CHECK(lock>=0 && flock(lock,LOCK_EX|LOCK_NB)==0);
        unsigned char payload[PATH_MAX+3]={1,1}; strcpy((char *)payload+2,target);
        send_packet(pair[0],payload,strlen(target)+3,&lock,1); close(lock);
    }
    char byte[2]; CHECK(timed_recv(pair[0],byte,sizeof(byte))==0); close(pair[0]); wait_ok(pid);
    if (error_first && enabled) { check_info(info_file,"Marker","old-baseline"); CHECK(empty_dir(bootstrap)); }
    CHECK(unlink(old_data)==0 && unlink(status)==0); cases++;
}
static char *read_bytes(const char *path, size_t *size)
{
    int fd=open(path,O_RDONLY|O_NOFOLLOW|O_CLOEXEC); CHECK(fd>=0);
    struct stat st; CHECK(fstat(fd,&st)==0 && S_ISREG(st.st_mode) && st.st_size>=0);
    *size=(size_t)st.st_size; char *data=malloc(*size+1); CHECK(data);
    for (size_t offset=0;offset<*size;) {
        ssize_t n=read(fd,data+offset,*size-offset);
        if (n<0 && errno==EINTR) continue;
        CHECK(n>0); offset+=(size_t)n;
    }
    char extra; CHECK(read(fd,&extra,1)==0 && close(fd)==0); return data;
}
static void same_bytes(const char *path, const char *expected, size_t length)
{
    size_t n; char *data=read_bytes(path,&n);
    if (n!=length || memcmp(data,expected,n))
        fprintf(stderr,"Info-path kind %d byte mismatch: %s actual=%zu expected=%zu\n",info_kind,path,n,length);
    CHECK(n==length && !memcmp(data,expected,n)); free(data);
}
static void check_symlink(const char *path, const char *destination)
{
    struct stat st; CHECK(lstat(path,&st)==0 && S_ISLNK(st.st_mode));
    char link[PATH_MAX]; ssize_t n=readlink(path,link,sizeof(link));
    CHECK(n==(ssize_t)strlen(destination) && !memcmp(link,destination,(size_t)n));
}
static int info_success(enum info_kind kind)
{
    return kind!=UDID_SYMLINK && kind!=UDID_SYMLINK_NO_WRITER && kind!=INFO_INSERT_SYMLINK &&
        kind!=INFO_WRITE_ERROR && kind!=INFO_ZERO_WRITE && kind!=INFO_CLOSE_ERROR;
}
static int info_no_writer(enum info_kind kind)
{ return kind==UDID_SYMLINK_NO_WRITER || kind==NEW_UDID_NO_WRITER; }
static void path_responder(int fd, enum info_kind kind)
{
    ready_packet(fd); CHECK(empty_dir(bootstrap));
    /* Parent preparation precedes the response. The subdirectory can be replaced
     * even while its parent writer's dev/ino and flock are completely valid. */
    put_info(info_file,"Marker","prepared-old-info");
    if (kind==UDID_SYMLINK || kind==UDID_SYMLINK_NO_WRITER) {
        CHECK(rename(device_dir,pinned_dir)==0 && symlink(saved_old_dir,device_dir)==0);
    } else if (kind==NEW_UDID || kind==NEW_UDID_NO_WRITER) {
        CHECK(unlink(info_file)==0 && rmdir(device_dir)==0);
    } else if (kind==INFO_SYMLINK || kind==INFO_DANGLING_SYMLINK) {
        char destination[PATH_MAX]; CHECK(snprintf(destination,sizeof(destination),"%s%s",saved_old_info,
            kind==INFO_DANGLING_SYMLINK ? ".missing" : "")>0);
        CHECK(unlink(info_file)==0 && symlink(destination,info_file)==0);
    } else if (kind==INFO_HARDLINK || kind>=INFO_SHORT_EINTR) {
        CHECK(unlink(info_file)==0 && link(saved_old_info,info_file)==0);
    }
    int writer=open(target,O_RDONLY|O_DIRECTORY|O_CLOEXEC); CHECK(writer>=0);
    CHECK(flock(writer,LOCK_EX|LOCK_NB)==0);
    unsigned char payload[PATH_MAX+3]={1,info_no_writer(kind) ? 0 : 1};
    strcpy((char *)payload+2,target);
    send_packet(fd,payload,strlen(target)+3,&writer,payload[1]); close(writer);
    char b; CHECK(timed_recv(fd,&b,1)==0); close(fd); _exit(0);
}
static void info_path_case(enum info_kind kind)
{
    reset_gate(); CHECK(setenv("IOSBK_BACKUP_PREPARE_FD","3",1)==0);
    char saved_link[PATH_MAX]; CHECK(snprintf(saved_link,sizeof(saved_link),"%s/saved-link",saved_old_dir)>0);
    put_info(saved_old_info,"Marker","saved-history-must-not-change"); CHECK(link(saved_old_info,saved_link)==0);
    size_t saved_size; char *saved=read_bytes(saved_old_info,&saved_size);
    struct stat saved_st; CHECK(lstat(saved_old_info,&saved_st)==0);
    int pair[2]; socket_pair(pair); pid_t pid=fork(); CHECK(pid>=0);
    if (!pid) { close(pair[1]); path_responder(pair[0],kind); }
    close(pair[0]); CHECK(dup2(pair[1],3)==3); close(pair[1]);
    CHECK(iosbk_prepare_start(CMD_BACKUP)==0); info_kind=kind;
    char *directory=bootstrap, *path=NULL;
    plist_t fresh=plist_new_dict(); CHECK(fresh);
    plist_dict_set_item(fresh,"Marker",plist_new_string("current-info"));
    char *xml=NULL; uint32_t length=0; CHECK(plist_to_xml(fresh,&xml,&length)==PLIST_ERR_SUCCESS);
    plist_t m=plist_new_array(); plist_array_append_item(m,plist_new_string("DLMessageGetFreeDiskSpace"));
    int full=-1, before=fd_count();
    int result=iosbk_prepare_before_dispatch(m,"DLMessageGetFreeDiskSpace",&directory,&path,&fresh,"u",0,&full);
    wait_ok(pid);
    /* Byte-for-byte history, both saved names and their inode/link relationship. */
    same_bytes(saved_old_info,saved,saved_size); same_bytes(saved_link,saved,saved_size);
    struct stat a,b; CHECK(lstat(saved_old_info,&a)==0 && lstat(saved_link,&b)==0);
    CHECK(a.st_dev==saved_st.st_dev && a.st_ino==saved_st.st_ino && a.st_nlink==saved_st.st_nlink &&
        a.st_mode==saved_st.st_mode && a.st_dev==b.st_dev && a.st_ino==b.st_ino);
    if (info_success(kind)) {
        CHECK(result==0 && iosbk_prepare_state==2 && !fresh && !strcmp(directory,target));
        CHECK(full==(kind==NEW_UDID || kind==NEW_UDID_NO_WRITER));
        char pinned_info[PATH_MAX]; CHECK(snprintf(pinned_info,sizeof(pinned_info),"%s/Info.plist",pinned_dir)>0);
        const char *written=kind==UDID_SWAP_AFTER_OPEN ? pinned_info : info_file;
        same_bytes(written,xml,length); CHECK(lstat(written,&a)==0 && S_ISREG(a.st_mode));
        CHECK(a.st_dev!=saved_st.st_dev || a.st_ino!=saved_st.st_ino);
        /* Compare to the original plist writer under the existing umask; never change it. */
        char mode_file[PATH_MAX]; CHECK(snprintf(mode_file,sizeof(mode_file),"%s/mode-reference",saved_old_dir)>0);
        put_info(mode_file,"Marker","mode-only"); CHECK(stat(mode_file,&b)==0);
        CHECK((a.st_mode&0777)==(b.st_mode&0777)); CHECK(unlink(mode_file)==0);
        CHECK(info_opens==1 && info_writes>0 && info_closes==1 && info_fd==-1);
        CHECK(fd_count()==before-1+!info_no_writer(kind));
        if (info_no_writer(kind)) CHECK(iosbk_prepare_writer==-1);
        else {
            CHECK(iosbk_prepare_writer>=0 && (fcntl(iosbk_prepare_writer,F_GETFD)&FD_CLOEXEC));
            iosbk_prepare_cleanup(); /* even normal cleanup must retain the writer lock */
            int competitor=open(target,O_RDONLY|O_DIRECTORY|O_CLOEXEC); CHECK(competitor>=0);
            CHECK(flock(competitor,LOCK_EX|LOCK_NB)<0 && (errno==EAGAIN || errno==EWOULDBLOCK));
            CHECK(close(competitor)==0);
        }
        if (kind==INFO_SHORT_EINTR) CHECK(info_writes>3);
    } else {
        CHECK(result<0 && iosbk_prepare_state==-1 && directory==bootstrap && fresh && !path && full==-1);
        CHECK(iosbk_prepare_writer==-1 && fd_count()==before-1 && info_fd==-1);
        if (kind==UDID_SYMLINK || kind==UDID_SYMLINK_NO_WRITER) CHECK(!info_opens && !info_writes && !info_closes);
        else if (kind==INFO_INSERT_SYMLINK) {
            CHECK(info_swaps==1 && info_opens==1 && !info_writes && !info_closes);
            check_symlink(info_file,saved_old_info);
        } else CHECK(info_opens==1 && info_writes>0 && info_closes==1);
        CHECK(iosbk_prepare_result(0,NULL)<0);
    }
    if (kind==UDID_SYMLINK || kind==UDID_SYMLINK_NO_WRITER || kind==UDID_SWAP_AFTER_OPEN) {
        check_symlink(device_dir,saved_old_dir);
        if (kind!=UDID_SWAP_AFTER_OPEN) {
            char old_info[PATH_MAX]; CHECK(snprintf(old_info,sizeof(old_info),"%s/Info.plist",pinned_dir)>0);
            check_info(old_info,"Marker","prepared-old-info");
        }
        CHECK(unlink(device_dir)==0 && rename(pinned_dir,device_dir)==0);
    } else if (kind==INFO_INSERT_SYMLINK) {
        /* Do not let the next case's baseline setup follow this attack fixture. */
        CHECK(unlink(info_file)==0);
    }
    CHECK(empty_dir(bootstrap)); free(saved); plist_mem_free(xml); free(path); plist_free(fresh); plist_free(m);
    reset_gate(); CHECK(unlink(saved_link)==0 && unlink(saved_old_info)==0); cases++;
}
static void probe_tests(void)
{
    reset_gate(); CHECK(setenv("IOSBK_BACKUP_PREPARE_FD","3",1)==0);
    /* fd3 deliberately invalid: probes must not validate it or create a device. */
    close(3);
    for (int version=0;version<2;version++) {
        char *args[]={"idevicebackup2",version ? "--version" : "--help",NULL}; optind=0;
        CHECK(upstream_backup_main(2,args)==0); CHECK(!device_calls && !iosbk_prepare_enabled);
    }
    reset_gate(); cases++;
}
int main(void)
{
    char sandbox[]="/tmp/backup-prepare-test-XXXXXX"; CHECK(mkdtemp(sandbox));
    CHECK(snprintf(bootstrap,sizeof(bootstrap),"%s/bootstrap",sandbox)>0);
    CHECK(snprintf(target,sizeof(target),"%s/旧备份",sandbox)>0);
    CHECK(mkdir(bootstrap,0700)==0 && mkdir(target,0700)==0);
    CHECK(snprintf(device_dir,sizeof(device_dir),"%s/u",target)>0); CHECK(mkdir(device_dir,0700)==0);
    CHECK(snprintf(info_file,sizeof(info_file),"%s/Info.plist",device_dir)>0);
    CHECK(snprintf(pinned_dir,sizeof(pinned_dir),"%s/pinned-u",target)>0);
    CHECK(snprintf(saved_old_dir,sizeof(saved_old_dir),"%s/saved-old",sandbox)>0); CHECK(mkdir(saved_old_dir,0700)==0);
    CHECK(snprintf(saved_old_info,sizeof(saved_old_info),"%s/Info.plist",saved_old_dir)>0);
    CHECK(snprintf(saved_info,sizeof(saved_info),"%s/saved-info",sandbox)>0);
    for (int kind=VALID_LOCK;kind<=NP_NULL_WAIT;kind++) gate_case((enum response_kind)kind);
    command_tests(); cli_case(1,0); cli_case(1,1); cli_case(0,0); probe_tests();
    CHECK(cases==31); /* Retain every original scenario before the path regressions. */
    for (int kind=UDID_SYMLINK;kind<=INFO_CLOSE_ERROR;kind++) info_path_case((enum info_kind)kind);
    reset_gate(); CHECK(rmdir_recursive(sandbox)==0);
    printf("backup prepare: %u cases passed (31 original + 13 Info-path); real seqpacket/rights, pinned directory and symlink insertion races, saved bytes/inodes/links, hardlink replace, 0666/umask, EINTR/short/failed/zero writes and close failure, once-only gate/request, writer survives sender exit, malformed packets/fd leak checks, EOF/cancel/NP loss, terminal-first, legacy/probes, no heartbeat\n",cases);
    return 0;
}
