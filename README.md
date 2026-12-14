<div align="center">
  <picture>
    <img alt="OpenViking" src="/icons/iPhoneBackup.png" width="200" height="200">
  </picture>
<h1> iPhone 备份（QNAP）</h1>

[![License](https://img.shields.io/badge/License-AGPL--3.0--only-blue.svg)](LICENSE) [![Platform](https://img.shields.io/badge/Platform-QNAP%20QTS%205.2%2B-orange.svg)](#环境要求) [![Arch](https://img.shields.io/badge/Arch-x86__64-green.svg)](#环境要求)

[中文](/README.md) / [English](/README_en.md)
</div>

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
* **恢复到设备**：恢复会覆盖设备上的现有数据。
* **任务记录**：每次任务都有记录和日志，运行中的备份可随时停止。
* **通知**：备份成功或失败时可通过邮件（SMTP）、企业微信群机器人、Bark 或自定义 Webhook 通知。
* **备份位置**：在 QTS 共享文件夹中选择，每台设备单独存放。从控制台移除设备只会停止其任务并隐藏该设备，已有备份和配置不受影响。
* **界面语言**：简体中文和英文。

## 环境要求

* QNAP x86_64 机型，QTS 5.2.0 及以上。暂不支持 ARM 机型。
* iPhone、iPad 均可。未逐个验证 iOS / iPadOS 版本，因此不列出支持版本。
* 首次配对需要一根数据线。无线备份要求手机和 NAS 在同一局域网。
* 备份位置所在的共享文件夹需有足够空间，可按手机已用容量估算，保留历史版本会占用更多。
## 📱 移动端预览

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

## 💻 桌面端预览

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



## 交流群
* 群名称： openlist for QNAP QQ群号： 529743094
* 可以交流各种QNAP技术、技巧、问题。
<img src="https://raw.githubusercontent.com/iranee/qnap-openlist-webdav/main/qq-group.jpg" alt="QQ GRPUP" width="500"/>

## Starchart
![Star History Chart](https://api.star-history.com/svg?repos=iranee/qnap-iphone-backup&type=Date)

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
