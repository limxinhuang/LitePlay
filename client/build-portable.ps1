#Requires -Version 7.3
# 不依赖 Visual Studio、管理员权限或插件符号链接。仅用于已验证的 x64 工具链。
param(
    [string]$FlutterRoot="$HOME\tools\flutter",
    [string]$LlvmRoot="$HOME\tools\llvm-mingw-20261215-ucrt-x86_64",
    [string]$SevenZip="$env:ProgramFiles\7-Zip\7z.exe",
    [switch]$DartOnly
)
# Windows 发行版仅提供合并应用，原调用入口仍可使用。
& "$PSScriptRoot\..\move_ui\build-portable.ps1" @PSBoundParameters
