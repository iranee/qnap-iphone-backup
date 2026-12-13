<div align="center">
  <picture>
    <img alt="OpenViking" src="/icons/iPhoneBackup.png" width="200" height="200">
  </picture>
<h1> iPhone Backup for QNAP</h1>

[![License](https://img.shields.io/badge/License-AGPL--3.0--only-blue.svg)](LICENSE) [![Platform](https://img.shields.io/badge/Platform-QNAP%20QTS%205.2%2B-orange.svg)](#环境要求) [![Arch](https://img.shields.io/badge/Arch-x86__64-green.svg)](#环境要求)

[中文](/README.md) / [English](/README_en.md)
</div>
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

## 📱 Mobile Preview (iPhone)

<table>
  <tr>
    <td align="center"><img src="screenshots/iPhone1.png" width="260"></td>
    <td align="center"><img src="screenshots/iPhone2.png" width="260"></td>
    <td align="center"><img src="screenshots/iPhone3.png" width="260"></td>
  </tr>
  <tr>
    <td align="center"><img src="screenshots/iPhone4.jpg" width="260"></td>
    <td align="center"><img src="screenshots/iPhone5.jpg" width="260"></td>
    <td></td>
  </tr>
</table>

## 💻 Desktop Preview (PC)

<table>
  <tr>
    <td align="center"><img src="screenshots/PC1.png" width="320"></td>
    <td align="center"><img src="screenshots/PC2.png" width="320"></td>
    <td align="center"><img src="screenshots/PC3.png" width="320"></td>
  </tr>
  <tr>
    <td align="center"><img src="screenshots/PC4.png" width="320"></td>
    <td align="center"><img src="screenshots/PC5.png" width="320"></td>
    <td align="center"><img src="screenshots/PC6.png" width="320"></td>
  </tr>
</table>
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
