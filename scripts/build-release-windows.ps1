[CmdletBinding()]
param([Parameter(Mandatory)][string]$Version, [switch]$SkipInstaller)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^v\d+\.\d+\.\d+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$') { throw 'Expected a version tag such as v1.2.3 or v1.2.3-rc.1' }
Set-Location (Join-Path $PSScriptRoot '..')
$root = (Get-Location).Path
if ($env:OS -ne 'Windows_NT' -or $env:PROCESSOR_ARCHITECTURE -ne 'AMD64') { throw 'Native Windows x64 build host required.' }
function Run([string]$Command, [string[]]$Arguments) {
    & $Command @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Command failed ($LASTEXITCODE)" }
}
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
$output = Join-Path $root 'bin/release'
$work = Join-Path $root 'bin/windows-build'
$payload = Join-Path $work 'payload'
New-Item -ItemType Directory -Force $output, $work | Out-Null
if (Test-Path $payload) { Remove-Item $payload -Recurse -Force }
New-Item -ItemType Directory $payload | Out-Null
# Pinned official signed driver; never use an unverified latest download.
$zip = Join-Path $work 'wintun-0.14.1.zip'
if (-not (Test-Path $zip)) { Invoke-WebRequest 'https://www.wintun.net/builds/wintun-0.14.1.zip' -OutFile $zip }
if ((Get-FileHash $zip -Algorithm SHA256).Hash -ne '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51') { throw 'Wintun checksum mismatch.' }
Expand-Archive $zip (Join-Path $work 'driver') -Force
Copy-Item "$work/driver/wintun/bin/amd64/wintun.dll" $payload
Copy-Item "$work/driver/wintun/LICENSE.txt" "$payload/WINTUN-LICENSE.txt"
if ((Get-AuthenticodeSignature "$payload/wintun.dll").Status -ne 'Valid') { throw 'Wintun signature is invalid.' }
$tools = Join-Path $work 'tools'
New-Item -ItemType Directory -Force $tools | Out-Null
$priorGobin = $env:GOBIN
try {
    $env:GOBIN = $tools
    Run -Command 'go' -Arguments @('install','github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.5.0')
} finally { $env:GOBIN = $priorGobin }
$numeric = ($Version -replace '^v','' -split '-')[0].Split('.')
foreach ($component in @('client','helper')) {
    $name = if ($component -eq 'client') { 'morphnet' } else { 'morphnet-helper' }
    $info = @{
        FixedFileInfo = @{ FileVersion = @{ Major=[int]$numeric[0]; Minor=[int]$numeric[1]; Patch=[int]$numeric[2]; Build=0 }; ProductVersion = @{ Major=[int]$numeric[0]; Minor=[int]$numeric[1]; Patch=[int]$numeric[2]; Build=0 } }
        StringFileInfo = @{ CompanyName='MorphNet'; FileDescription='MorphNet'; FileVersion=$Version; ProductName='MorphNet'; ProductVersion=$Version; OriginalFilename="$name.exe" }
        IconPath = "$root/deploy/windows/icon.ico"
        ManifestPath = "$root/deploy/windows/app.manifest"
    }
    $json = Join-Path $work "$component-version.json"
    [IO.File]::WriteAllText($json, ($info | ConvertTo-Json -Depth 6), [Text.UTF8Encoding]::new($false))
    $syso = Join-Path $root "cmd/$component/morphnet_windows_amd64.syso"
    try {
        Run -Command "$tools/goversioninfo.exe" -Arguments @('-64','-o',$syso,$json)
        $flags = if ($component -eq 'client') { '-s -w -H windowsgui' } else { '-s -w' }
        Run -Command 'go' -Arguments @('build','-trimpath','-tags','production','-ldflags',$flags,'-o',"$payload/$name.exe","./cmd/$component")
        if ((Get-Item "$payload/$name.exe").VersionInfo.ProductVersion -ne $Version) { throw "Missing Windows version resource: $name" }
    } finally { Remove-Item $syso -ErrorAction SilentlyContinue }
}
Copy-Item 'LICENSE' $payload
Copy-Item 'internal/netroute/winfirewall/COPYING' "$payload/WIREGUARD-LICENSE.txt"
$notices = foreach ($dependency in @(@('github.com/Microsoft/go-winio','LICENSE'), @('golang.zx2c4.com/wintun','LICENSE'))) {
    $moduleDir = & go list -m -f '{{.Dir}}' $dependency[0]
    if ($LASTEXITCODE -ne 0) { throw 'Cannot locate third-party license.' }
    $dependency[0]
    Get-Content (Join-Path $moduleDir $dependency[1]) -Raw
}
[IO.File]::WriteAllText("$payload/THIRD-PARTY-NOTICES.txt", ($notices -join "`n"))
Copy-Item 'docs/windows-client.md' "$payload/README.md"
Copy-Item 'scripts/install-windows.ps1' $payload
if (-not $SkipInstaller) {
    $nsis = Get-Command makensis.exe -ErrorAction SilentlyContinue
    if ($nsis) { $nsisPath = $nsis.Source } else { $nsisPath = "${env:ProgramFiles(x86)}/NSIS/makensis.exe" }
    foreach ($required in @('morphnet.exe','morphnet-helper.exe','wintun.dll','install-windows.ps1')) {
        if (-not (Test-Path (Join-Path $payload $required) -PathType Leaf)) { throw "Installer payload is missing $required" }
    }
    Run -Command $nsisPath -Arguments @("/DVERSION=$Version","/DPAYLOAD=$payload","/DOUTPUT=$(Join-Path $output "morphnet-desktop_${Version}_windows_amd64_setup.exe")",'deploy/windows/installer.nsi')
}
