param(
    [string]$Go = "$PSScriptRoot\..\toolchain\go1.27.4\go\bin\go.exe",
    [switch]$Tests
)
$ErrorActionPreference = 'Stop'
$Project = Split-Path $PSScriptRoot -Parent
if (-not (Test-Path -LiteralPath $Go -PathType Leaf)) { throw "找不到 Windows Go 编译器，请使用 -Go 指定 go.exe。" }
$Config = Get-Content -LiteralPath (Join-Path $Project 'qpkg.cfg') -Raw
if ($Config -notmatch '(?m)^QPKG_VER="([0-9]+(?:\.[0-9]+)+)"\r?$') { throw 'qpkg.cfg 的版本号须为 1.0、1.0.0 这样的点分数字版本。' }
$Version = $Matches[1]
$BuildDate = Get-Date -Format 'yyyy-MM-dd'
$Keys = @('GOOS', 'GOARCH', 'GOAMD64', 'CGO_ENABLED', 'GOTOOLCHAIN')
$Saved = @{}
foreach ($Key in $Keys) { $Saved[$Key] = [Environment]::GetEnvironmentVariable($Key, 'Process') }
Push-Location (Join-Path $Project 'source\iphonebackup')
try {
    $env:GOOS = 'linux'
    $env:GOARCH = 'amd64'
    $env:GOAMD64 = 'v1'
    $env:CGO_ENABLED = '0'
    $env:GOTOOLCHAIN = 'local'
    $WebUI = Join-Path $Project 'shared\webui'
    # shared/webui is authoritative; validate it without copying or deleting assets.
    foreach ($Directory in @('css', 'js', 'images')) {
        if (-not (Test-Path -LiteralPath (Join-Path $WebUI $Directory) -PathType Container)) {
            throw "正式 WebUI 缺少目录：$Directory"
        }
    }
    $Manifest = Get-Content -LiteralPath (Join-Path $Project 'source\native-webui-manifest.json') -Raw | ConvertFrom-Json
    $RequiredFiles = @('next.html', 'login.html', 'onboarding.html', 'notifications.html', 'ui-messages.json', 'third-party-notices.txt')
    $RequiredFiles += @($Manifest.files.PSObject.Properties.Name)
    foreach ($Relative in ($RequiredFiles | Sort-Object -Unique)) {
        if (-not $Relative -or [IO.Path]::IsPathRooted($Relative) -or $Relative -match '(^|[\\/])\.\.?([\\/]|$)' -or $Relative -match '^(static|templates)[\\/]') {
            throw "WebUI 清单不是扁平布局的相对资源路径：$Relative"
        }
        $Required = Join-Path $WebUI $Relative
        if (-not (Test-Path -LiteralPath $Required -PathType Leaf) -or (Get-Item -LiteralPath $Required).Length -eq 0) {
            throw "正式 WebUI 缺少或为空：$Relative；请直接维护 shared/webui，构建不会从源码镜像覆盖。"
        }
    }
    $Flags = "-s -w -X iphonebackup/internal/buildinfo.Version=$Version -X iphonebackup/internal/buildinfo.BuildDate=$BuildDate -X iphonebackup/internal/buildinfo.Commit=3faf5b9b95384a151ea818b5849ec7e1275e9019 -X iphonebackup/internal/buildinfo.Description=QNAP-x86_64-static-build"
    & $Go build -trimpath -ldflags $Flags -o (Join-Path $Project 'x86_64\bin\iphonebackup') ./cmd/iphonebackup
    if ($LASTEXITCODE -ne 0) { throw 'Go 主程序编译失败。' }
    & $Go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go 静态检查失败。' }
    if ($Tests) {
        $Out = Join-Path $Project 'verification\go-tests'
        New-Item -ItemType Directory -Force -Path $Out | Out-Null
        & $Go test -c -o ($Out + '\') ./...
        if ($LASTEXITCODE -ne 0) { throw 'Linux 测试程序交叉编译失败。' }
        $Preview = Join-Path $Project 'verification\preview'
        New-Item -ItemType Directory -Force -Path $Preview | Out-Null
        & $Go test -c -ldflags $Flags -o (Join-Path $Preview 'app.test') ./internal/app
        if ($LASTEXITCODE -ne 0) { throw '带发布版本信息的预览程序编译失败。' }
    }
    Write-Output 'Windows 已生成 Linux x86_64 静态主程序；未启动服务或安装到 NAS。'
} finally {
    Pop-Location
    foreach ($Key in $Keys) { [Environment]::SetEnvironmentVariable($Key, $Saved[$Key], 'Process') }
}
