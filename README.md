# iPhone 备份（QNAP）

[![License](https://img.shields.io/badge/License-AGPL--3.0--only-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-QNAP%20QTS%205.2%2B-orange.svg)](#环境要求)
[![Arch](https://img.shields.io/badge/Arch-x86__64-green.svg)](#环境要求)

在 QNAP NAS 上备份 iPhone 和 iPad 的 QPKG 应用。安装后通过浏览器访问控制台，首次用数据线连接并在手机上点“信任”，之后手机连上同一局域网的 Wi-Fi 即可按计划自动备份。备份数据保存在 NAS 上指定的共享文件夹中。

## 功能

* **USB 和 Wi-Fi 备份**：首次配对需要数据线。在控制台开启无线访问后，手机与 NAS 在同一局域网即可备份。
* **手动和自动备份**：可随时点“立即备份”。自动备份可设置时间段和间隔（6、12、24、48 小时），并限制最低电量或仅在充电时备份。
* **增量备份与版本保留**：首次为完整备份，之后只备份变化的部分。可只保留当前版本，或保留 1 到 10 个历史版本，未变化的文件在版本间只存一份。重要版本可锁定，自动清理时不会删除。
* **备份加密**：支持苹果自带的备份加密，等同于在电脑上勾选“加密本地备份”。开关加密和修改密码需要连接 USB。
* **备份校验**：每次备份完成后自动检查，也可以按文件清单手动校验。
* **在线浏览**：可在浏览器中查看照片、视频、信息、备忘录、通话记录、日历、提醒事项、Safari、应用和文件。HEIC 照片无需转换，加密备份输入密码后也能查看。
* **设备信息**：手机在线时可直接查看系统版本、容量和电量，无需先备份。
* **下载备份**：可将某个版本的完整备份下载到电脑，解压后用访达或 Apple Devices 打开。
* **恢复到设备**：实验性功能，默认关闭。恢复会覆盖设备上的现有数据。
* **任务记录**：每次任务都有记录和日志，运行中的备份可随时停止。
* **通知**：备份成功或失败时可通过邮件（SMTP）、企业微信群机器人、Bark 或自定义 Webhook 通知。
* **备份位置**：在 QTS 共享文件夹中选择，每台设备单独存放。从控制台移除设备只会停止其任务并隐藏该设备，已有备份和配置不受影响。
* **界面语言**：简体中文和英文。

## 环境要求

* QNAP x86_64 机型，QTS 5.2.0 及以上。暂不支持 ARM 机型。
* iPhone、iPad 均可。未逐个验证 iOS / iPadOS 版本，因此不列出支持版本。
* 首次配对需要一根数据线。无线备份要求手机和 NAS 在同一局域网。
* 备份位置所在的共享文件夹需有足够空间，可按手机已用容量估算，保留历史版本会占用更多。

## 安装

1. 在 [Releases](https://github.com/iranee/qnap-iphone-backup/releases) 下载最新的 `.qpkg` 文件。
2. 登录 QTS，打开 App Center，点击右上角“手动安装”，选择下载的文件。
3. 如果提示应用没有数字签名，先在 App Center 设置中允许安装此类应用，再重新安装。
4. 安装完成后，在浏览器中打开 `http://NAS地址:18787/`。默认不需要用户名和密码。
5. 首次打开时选择存储位置。配置、配对记录和备份都保存在该目录。
6. 按“首次使用向导”操作：用数据线将手机接到 NAS 的 USB 口，在手机上点“信任”并输入锁屏密码，然后开始第一次备份。

受 iOS 安全机制限制，每次备份开始时都需要在手机上输入一次锁屏密码。自动备份时，手机上会弹出相应提示。

## 登录与用户

登录默认关闭，打开控制台即可使用。创建用户后，访问控制台需要先输入用户名和密码。应用只支持一个用户。

### 创建用户

1. 打开“系统设置”，在“通用”中点“用户”。未创建时，这一行显示“未开启登录”。
2. 填写用户名，输入两次密码，点“开启登录”。

用户名为 1 到 32 个字符，不能含空格，不区分大小写。密码为 8 到 128 位，以加盐摘要保存，不保存明文。

### 登录和退出

开启登录后，打开控制台会先进入登录页。“保持登录 30 天”默认勾选，勾选后该浏览器 30 天内无需重新登录。在公用电脑上请取消勾选，用完后到“系统设置”点“退出登录”。

### 修改密码、用户名和关闭登录

* **修改密码**：在“系统设置”的“用户”中输入两次新密码，点“保存”。
* **修改用户名**：先关闭登录，再重新创建用户。
* **关闭登录**：在“用户”中点“关闭登录”，输入当前密码确认。用户名和密码会被删除，备份和设置不受影响。

### 忘记密码

1. 在 QTS 的“控制台 → 网络 & 文件服务 → Telnet / SSH”中开启 SSH。
2. 用 NAS 管理员账户通过 SSH 登录，执行：

   ```
   sudo /etc/init.d/iphone-backup.sh reset-password
   ```

3. 刷新控制台页面，此时无需登录。需要重新开启时，在“系统设置”的“用户”中创建。

该命令只清除用户名和密码，备份和设置不受影响。

## 目录结构

```
qnap-iphone-backup/
├── source/iphonebackup/     # Go 主程序源码（含对上游的修改）
├── source/native/           # 原生组件的版本锁定文件
├── shared/                  # 随包安装的服务脚本、网页资源和许可证
├── tools/                   # 构建和检查脚本
├── icons/                   # 应用图标
├── docs/                    # 构建流程和更新清单说明
├── build.sh                 # 打包入口
├── qpkg.cfg                 # QPKG 元数据
└── version.json             # 最新版本信息
```

仓库只包含源码、补丁、版本锁定文件和构建流程，不含第三方依赖的源码包和编译环境。获取方式见 [docs/BUILD.md](docs/BUILD.md)。

## 数据存放

配置、配对记录和备份都存放在所选的共享文件夹中，不在应用安装目录里。更换存储位置只影响之后的备份，原目录中的数据不会被移动或删除。

应用不会对备份目录再做压缩或加密。如果没有开启苹果备份加密，任何能访问该共享文件夹的人都可以读取备份内容，需要在 QTS 中设置好文件夹权限。

## 端口

| 用途 | 端口 | 说明 |
| --- | --- | --- |
| 控制台 | 18787 | 浏览器访问入口 |

控制台使用局域网 HTTP，开启登录后密码也是明文传输，建议仅在可信网络中使用。

## 更新

新版本发布在 [Releases](https://github.com/iranee/qnap-iphone-backup/releases)，下载后在 App Center 中手动安装即可。更新内容见 [CHANGELOG.md](CHANGELOG.md)。根目录的 `version.json` 记录最新版本信息，格式见 [docs/UPDATE.md](docs/UPDATE.md)。

## 许可证与第三方组件

Go 主程序基于 [razeencheng/iosbackup](https://github.com/razeencheng/iosbackup) v1.5.7 修改，沿用其 [AGPL-3.0-only](LICENSE) 许可证。上游版权声明见 [NOTICE](NOTICE)，修改内容见 `source/iphonebackup/QNAP-MODIFICATIONS.txt`。本项目由本仓库独立维护，不是上游的官方发布。Releases 只提供安装包，各版本对应的源码均在本仓库中。

安装包是可在 App Center 手动安装的 QPKG，所需的二进制文件都已包含在内，无需另装依赖包。包内包含以下项目，各自适用不同的许可证（详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)，许可证原文在 `shared/licenses/`）：

- [libimobiledevice](https://github.com/libimobiledevice/libimobiledevice)（含 `idevicebackup2`）、libplist、libusbmuxd、libimobiledevice-glue、libtatsu：LGPL-2.1
- [usbmuxd](https://github.com/libimobiledevice/usbmuxd)：GPL-2.0 或 GPL-3.0
- [usbmuxd2](https://github.com/tihmstar/usbmuxd2) 和 [libgeneral](https://github.com/tihmstar/libgeneral)（tihmstar）：LGPL-3.0 和 LGPL-2.1
- [netmuxd](https://github.com/jkcoxson/netmuxd)：LGPL-2.1，用于无线连接
- [libusb](https://github.com/libusb/libusb)：LGPL-2.1
- [libheif-js](https://github.com/catdad-experiments/libheif-js)（含 libheif 和 libde265）：LGPL-3.0，用于在浏览器中显示 HEIC 照片
- SQLite（公有领域）、OpenSSL（Apache-2.0）、curl、zlib、musl

打包工具为 QNAP 的 [QDK](https://github.com/qnap-dev/QDK)。

Apple、iPhone、iPad 和 iOS 是 Apple Inc. 的商标，QNAP 和 QTS 是 QNAP Systems, Inc. 的商标。本项目与这两家公司无隶属关系，也未获得其认可。


--------------

# iPhone Backup for QNAP

[![License](https://img.shields.io/badge/License-AGPL--3.0--only-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-QNAP%20QTS%205.2%2B-orange.svg)](#requirements)
[![Arch](https://img.shields.io/badge/Arch-x86__64-green.svg)](#requirements)

A QPKG that backs up iPhones and iPads to a QNAP NAS. After installation, open the web console in a browser. Connect the phone once with a USB cable and tap Trust on the phone. After that, the phone is backed up on a schedule whenever it is on the same local network as the NAS. Backups are stored in a shared folder on the NAS.

## Features

* **USB and Wi-Fi backup.** The first pairing requires a cable. Once wireless access is turned on in the console, the phone can be backed up over Wi-Fi when it is on the same network as the NAS.
* **Manual and scheduled backup.** Start a backup at any time with "Back up now". Scheduled backups have a time window and an interval (6, 12, 24 or 48 hours), and can require a minimum battery level or only run while charging.
* **Incremental backup and version history.** The first backup is a full backup. Later backups only transfer what changed. Keep only the current version, or keep 1 to 10 earlier versions. Unchanged files are stored once across versions. A version can be locked so automatic cleanup does not delete it.
* **Backup encryption.** Supports Apple's built-in backup encryption, the same as "Encrypt local backup" on a computer. Turning encryption on or off and changing the password require a USB connection.
* **Verification.** A check runs after every backup. You can also verify a backup against its file manifest manually.
* **Browse in the browser.** View photos, videos, messages, notes, call history, calendar, reminders, Safari, apps and files. HEIC photos display without conversion. Encrypted backups can be browsed after entering the password.
* **Device information.** When the phone is connected, the console shows its iOS version, storage and battery level without running a backup.
* **Download.** Download a full backup of any version to a computer, unpack it, and open it with Finder or Apple Devices.
* **Restore to device.** Experimental and off by default. Restoring overwrites the data currently on the device.
* **Job history.** Every job has a record and a log. A running backup can be stopped at any time.
* **Notifications.** Send a message when a backup succeeds or fails, by email (SMTP), WeCom group bot, Bark or a custom webhook.
* **Backup location.** Pick a QTS shared folder. Each device gets its own directory. Removing a device from the console stops its jobs and hides it. Existing backups and settings are kept.
* **Languages.** Simplified Chinese and English.

## Requirements

* A QNAP x86_64 model running QTS 5.2.0 or later. ARM models are not supported.
* iPhone and iPad are both supported. Individual iOS and iPadOS versions have not been tested, so no supported-version list is given.
* One USB cable for the first pairing. Wireless backup requires the phone and the NAS to be on the same local network.
* Enough free space in the shared folder. As a rough guide, use the amount of storage the phone has used. Keeping older versions takes more.

## Installation

1. Download the latest `.qpkg` file from [Releases](https://github.com/iranee/qnap-iphone-backup/releases).
2. Log in to QTS, open App Center, click "Install Manually" in the upper right, and select the downloaded file.
3. If App Center reports that the app has no digital signature, allow installation of unsigned apps in the App Center settings, then install again.
4. When installation finishes, open `http://NAS-address:18787/` in a browser. No username or password is required by default.
5. On first launch, choose a storage location. Settings, pairing records and backups are all stored there.
6. Follow the first-run wizard: connect the phone to a USB port on the NAS, tap Trust on the phone, enter the passcode, and start the first backup.

iOS requires the passcode to be entered on the phone at the start of each backup. For scheduled backups, a prompt appears on the phone when the backup starts.

## Login and user

Login is off by default, and the console can be opened without credentials. After a user is created, the console asks for a username and password. Only one user is supported.

### Create a user

1. Open "System settings", go to "General", and click "User". When no user exists, this row shows "Login off".
2. Enter a username, enter the password twice, and click "Turn on login".

A username is 1 to 32 characters, has no spaces, and is not case-sensitive. A password is 8 to 128 characters. It is stored as a salted hash, never in plain text.

### Sign in and sign out

When login is on, the console opens on a sign-in page. "Stay signed in for 30 days" is checked by default, so that browser does not ask again for 30 days. On a shared computer, uncheck it, and click "Sign out" in "System settings" when you are done.

### Change the password, change the username, turn off login

* **Change the password:** in "System settings" under "User", enter the new password twice and click "Save".
* **Change the username:** turn login off, then create the user again.
* **Turn off login:** under "User", click "Turn off login" and enter the current password. The username and password are deleted. Backups and settings are not affected.

### Forgot the password

1. In QTS, go to Control Panel > Network & File Services > Telnet / SSH and enable SSH.
2. Log in over SSH with a NAS administrator account and run:

   ```
   sudo /etc/init.d/iphone-backup.sh reset-password
   ```

3. Reload the console. It no longer asks for a login. To turn login on again, create a user in "System settings" under "User".

This command only removes the username and password. Backups and settings are not affected.

## Repository layout

```
qnap-iphone-backup/
├── source/iphonebackup/     # Go application source, including changes to upstream
├── source/native/           # Version pins for native components
├── shared/                  # Service scripts, web assets and licenses installed with the package
├── tools/                   # Build and check scripts
├── icons/                   # App icons
├── docs/                    # Build process and update manifest notes
├── build.sh                 # Packaging entry point
├── qpkg.cfg                 # QPKG metadata
└── version.json             # Latest version info
```

The repository contains source code, patches, version pins and the build process. It does not contain source archives of third-party dependencies or a build environment. See [docs/BUILD.md](docs/BUILD.md) for how to obtain them.

## Data location

Settings, pairing records and backups are stored in the shared folder you choose, not in the app's install directory. Changing the storage location only affects later backups. Data in the old location is not moved or deleted.

The app does not compress or encrypt the backup directory itself. If Apple backup encryption is off, anyone with access to the shared folder can read the backup contents. Set folder permissions in QTS accordingly.

## Port

| Purpose | Port | Notes |
| --- | --- | --- |
| Console | 18787 | Browser access |

The console uses plain HTTP on the local network. With login on, the password is also sent unencrypted, so use it only on a network you trust.

## Updates

New versions are published on [Releases](https://github.com/iranee/qnap-iphone-backup/releases). Download the file and install it manually in App Center. Changes are listed in [CHANGELOG.md](CHANGELOG.md). `version.json` in the repository root holds the latest version info. Its format is described in [docs/UPDATE.md](docs/UPDATE.md).

## License and third-party components

The Go application is modified from [razeencheng/iosbackup](https://github.com/razeencheng/iosbackup) v1.5.7 and keeps its [AGPL-3.0-only](LICENSE) license. The upstream copyright notice is in [NOTICE](NOTICE). Changes are listed in `source/iphonebackup/QNAP-MODIFICATIONS.txt`. This project is maintained independently in this repository and is not an official release of the upstream project. Releases only provide installation packages. The source for every version is in this repository.

The installation package is a QPKG that can be installed manually from App Center. All required binaries are included, so no separate dependency packages are needed. The package contains the following projects, each under its own license (see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md); full license texts are in `shared/licenses/`):

- [libimobiledevice](https://github.com/libimobiledevice/libimobiledevice) (including `idevicebackup2`), libplist, libusbmuxd, libimobiledevice-glue, libtatsu: LGPL-2.1
- [usbmuxd](https://github.com/libimobiledevice/usbmuxd): GPL-2.0 or GPL-3.0
- [usbmuxd2](https://github.com/tihmstar/usbmuxd2) and [libgeneral](https://github.com/tihmstar/libgeneral) (tihmstar): LGPL-3.0 and LGPL-2.1
- [netmuxd](https://github.com/jkcoxson/netmuxd): LGPL-2.1, used for wireless connections
- [libusb](https://github.com/libusb/libusb): LGPL-2.1
- [libheif-js](https://github.com/catdad-experiments/libheif-js) (including libheif and libde265): LGPL-3.0, used to display HEIC photos in the browser
- SQLite (public domain), OpenSSL (Apache-2.0), curl, zlib, musl

Packaged with QNAP's [QDK](https://github.com/qnap-dev/QDK).

Apple, iPhone, iPad and iOS are trademarks of Apple Inc. QNAP and QTS are trademarks of QNAP Systems, Inc. This project is not affiliated with or endorsed by either company.