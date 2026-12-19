# 更新清单说明

应用通过仓库根目录的 `version.json` 得知有没有新版本。这份文档说明这个文件怎么填，以及热更新包要满足什么结构。规则以 `source/iphonebackup/internal/update/` 里的代码为准。

## 应用怎样使用这份清单

- 应用从 `https://raw.githubusercontent.com/iranee/qnap-iphone-backup/main/version.json` 读取清单，所以它必须放在 `main` 分支的根目录。
- 当前版本读自安装目录里 `webui/app-version.json` 的 `version` 字段。清单里的 `version` 比它大，才算有新版本。
- 有新版本时分两种情况：
  - 清单里有当前架构的 `hot_update`，并且当前版本不低于它的 `from`，应用可以直接下载热更新包并替换网页资源和主程序；
  - 否则只提示用户到 `downloads` 给出的地址下载完整的 QPKG，在 App Center 里手动安装。
- 下载只允许 https，只接受 `github.com`、`objects.githubusercontent.com` 和 `release-assets.githubusercontent.com` 这几个主机，最多跟随 5 次跳转。
- 下载完成后会核对大小和 SHA-256，任何一项对不上都会丢弃文件。

## 字段

```json
{
  "version": "1.227",
  "published_at": "2026-12-05T00:00:00Z",
  "release_url": "https://github.com/iranee/qnap-iphone-backup/releases/tag/v1.227",
  "release_notes": "本版更新说明",
  "downloads": {
    "x86_64": "https://github.com/iranee/qnap-iphone-backup/releases/download/v1.227/iPhoneBackup_1.227_x86_64.qpkg"
  },
  "hot_update": {
    "x86_64": {
      "url": "https://github.com/iranee/qnap-iphone-backup/releases/download/v1.227/iPhoneBackup_1.227_x86_64_hot.tar.gz",
      "sha256": "<热更新包的 SHA-256>",
      "size": 12345678,
      "from": "1.227"
    }
  }
}
```

| 字段 | 必填 | 要求 |
| --- | --- | --- |
| `version` | 是 | 点分数字，如 `1.227`。最多 8 段，每段最多 9 位数字，总长不超过 64 个字符 |
| `published_at` | 否 | 填写时必须是 RFC 3339 时间，如 `2026-12-05T08:00:00+08:00` |
| `release_url` | 否 | 填写时必须以 `https://github.com/iranee/qnap-iphone-backup/releases/` 开头 |
| `release_notes` | 否 | 纯文本，不超过 64 KiB |
| `downloads.<架构>` | 否 | 完整 QPKG 的下载地址，必须以 `https://github.com/iranee/qnap-iphone-backup/releases/download/` 开头 |
| `hot_update.<架构>.url` | 有 `hot_update` 时必填 | 热更新包的下载地址，前缀要求同上 |
| `hot_update.<架构>.sha256` | 同上 | 热更新包的 SHA-256，64 位小写十六进制 |
| `hot_update.<架构>.size` | 同上 | 热更新包的字节数，大于 0，不超过 256 MiB |
| `hot_update.<架构>.from` | 同上 | 点分数字。安装的版本不低于这个值才能走热更新 |

其他约束：

- 整个文件必须是合法的 UTF-8 JSON，不超过 256 KiB。不认识的字段会被忽略，但请不要依赖这一点往里加内容。
- 架构名只能用小写字母、数字、`_` 和 `-`，最长 32 个字符。目前只有 `x86_64`。`downloads` 和 `hot_update` 各自最多 16 个架构。
- 地址最长 2048 字节，不能包含空白、非 ASCII 字符，也不能包含 `\`、`%`、`?`、`#`、`@`。路径里不能出现空的段、`.` 或 `..`。所以附件文件名里不要用空格和中文。
- 版本比较按段逐个比数字，段数不够的按 0 补齐。`1.227` 大于 `1.99`，`1.227` 等于 `1.227.0`。

## `from` 怎么定

热更新只替换网页资源和 Go 主程序。原生工具、服务脚本、图标和 `qpkg.cfg` 都不在热更新的范围里。

所以 `from` 应该填“这些不可热更新的部分最后一次发生变化的版本”。举例：1.230 只改了网页和主程序，而原生工具上一次变化是在 1.228，那么 1.230 的 `from` 填 `1.228`。装着 1.228 或 1.229 的用户可以热更新，更早的用户会被引导去装完整的 QPKG。

如果这一版动了原生工具或服务脚本，就把 `from` 填成这一版自己的版本号，或者干脆不提供 `hot_update`，让所有人都装完整包。

## 热更新包的结构

热更新包是一个 gzip 压缩的 tar 文件，解开后只能有这两部分：

```
webui/                  网页资源目录，必须有
  index.html
  next.html
  login.html
  onboarding.html
  notifications.html
  ui-messages.json
  app-version.json
  css/
  js/
  images/
bin/
  iphonebackup          Go 主程序，可以没有
```

要求：

- `webui/` 下必须有上面列出的 7 个文件和 `css`、`js`、`images` 三个目录。
- `webui/app-version.json` 的内容形如 `{"version":"1.227"}`，其中的版本号必须和清单里的 `version` 完全一致。这个文件不超过 4 KiB。
- 带主程序时，它必须是 x86-64 小端 ELF64 可执行文件。
- 包里只能有普通文件和目录，不能有软链接、硬链接或设备文件。
- 除了 `webui/...` 和 `bin/iphonebackup`，出现任何别的路径，整个包都会被拒绝，应用改为提示安装完整 QPKG。
- 条目名不能是绝对路径，不能含 `\`、`..` 或空的路径段，长度不超过 512 字节。同一路径不能出现两次。
- 条目总数不超过 5000 个，解开后的总大小不超过 512 MiB。
- 文件权限不用特意设置：应用落盘时主程序固定为 0755，其他文件固定为 0644。

打包的写法（在一个只放了 `webui/` 和 `bin/iphonebackup` 的目录里执行）：

```sh
tar -czf iPhoneBackup_<版本>_x86_64_hot.tar.gz webui bin/iphonebackup
sha256sum iPhoneBackup_<版本>_x86_64_hot.tar.gz
wc -c < iPhoneBackup_<版本>_x86_64_hot.tar.gz
```

后两条命令的输出分别填到 `sha256` 和 `size`。

## 应用怎样替换

了解这个过程有助于判断一次发布能不能走热更新：

1. 包先下载并解到安装目录下的 `var/update/stage`，检查通过后才开始替换。
2. 现有的 `webui` 改名为 `webui.old`，新的 `webui` 就位。带主程序时，新程序先写成临时文件再改名，旧程序留作 `.old`。
3. 任何一步失败都会回滚到替换前的状态。因为权限不足而无法替换时，应用会改为提示安装完整 QPKG。
4. 替换成功后服务自动重启。

## 发布顺序

1. 在 Releases 页面建好这一版，上传 QPKG、热更新包和 `SHA256SUMS`。
2. 确认附件都能下载，地址和清单里写的一致。
3. 最后再提交 `version.json`。顺序反过来的话，已安装的应用会在附件还不存在时就收到更新提示。

## 清单从哪里来

清单里的 `sha256` 和 `size` 必须出自挂在这一版上的那个热更新包。打包完成后运行：

```sh
python3 tools/make-version-json.py --from <版本>
```

它读取 `qpkg.cfg` 的版本号、`CHANGELOG.md` 里这一版的内容和 `build/` 下的热更新包，生成 `build/version.json`。发布时把这份文件的内容放到仓库根目录的 `version.json`。

每次重新打包，热更新包的 SHA-256 都会变，清单要跟着重新生成，不能拿另一次打包的清单来用。
