$ErrorActionPreference='SilentlyContinue'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
$paths = New-Object 'System.Collections.Generic.List[string]'
foreach ($key in @('HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*')) {
 Get-ItemProperty $key | Where-Object { $_.DisplayName -match '字字动画|TypeTale' } | ForEach-Object { if ($_.InstallLocation) { $paths.Add([string]$_.InstallLocation) } }
}
$roots = @(($env:LOCALAPPDATA+'\Programs'), $env:ProgramFiles, [Environment]::GetEnvironmentVariable('ProgramFiles(x86)'), 'C:\', 'D:\', 'E:\')
foreach ($root in $roots) {
 if (!$root -or !(Test-Path -LiteralPath $root -PathType Container)) { continue }
 Get-ChildItem -LiteralPath $root -Directory | Where-Object { $_.Name -match '字字|TypeTale|Zizi|软件|Apps|Programs' } | ForEach-Object {
  $paths.Add($_.FullName)
  Get-ChildItem -LiteralPath $_.FullName -Directory | ForEach-Object { $paths.Add($_.FullName) }
 }
}
ConvertTo-Json -InputObject @($paths | Select-Object -Unique) -Compress
