[CmdletBinding()]
param(
    [ValidateSet('Install','Remove')][string]$Action = 'Install',
    [string]$Payload,
    [string]$Sid,
    [string]$Version
)
$ErrorActionPreference = 'Stop'
$serviceName = 'MorphNetHelper'
$target = Join-Path ([Environment]::GetFolderPath('ProgramFiles')) 'MorphNet'
$backup = "$target.backup-$([Guid]::NewGuid().ToString('N'))"
$stage = "$target.stage-$([Guid]::NewGuid().ToString('N'))"

function Invoke-Helper([string]$Executable, [string[]]$Arguments) {
    & $Executable @Arguments
    if ($LASTEXITCODE -ne 0) { throw "Helper failed: $($Arguments -join ' ')" }
}
function Stop-Helper {
    $service = Get-Service $serviceName -ErrorAction SilentlyContinue
    if ($service) {
        Stop-Service $serviceName -ErrorAction Stop
        $service.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
    }
}
function Start-Helper {
    Start-Service $serviceName
    (Get-Service $serviceName).WaitForStatus('Running', [TimeSpan]::FromSeconds(30))
}
function Assert-Closed {
    if (Get-Process morphnet -ErrorAction SilentlyContinue) { throw 'Disconnect and close MorphNet before installing, upgrading or uninstalling.' }
}

function Write-InstallMetadata {
    New-Item 'HKLM:\SOFTWARE\MorphNet' -Force | Out-Null
    Set-ItemProperty 'HKLM:\SOFTWARE\MorphNet' AuthorizedSID $Sid
    Set-ItemProperty 'HKLM:\SOFTWARE\MorphNet' Version $Version
}
function Restore-InstallMetadata {
    if ($oldSid) {
        Set-ItemProperty 'HKLM:\SOFTWARE\MorphNet' AuthorizedSID $oldSid
        Set-ItemProperty 'HKLM:\SOFTWARE\MorphNet' Version $oldVersion
    } else { Remove-Item 'HKLM:\SOFTWARE\MorphNet' -Recurse -Force -ErrorAction SilentlyContinue }
}
function Invoke-Deployment {
    $changed = $false
    try {
        Stop-Helper
        if (Test-Path "$target\morphnet-helper.exe") { Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--cleanup') }
        if (Test-Path $target) { Move-Item $target $backup }
        $changed = $true
        Move-Item $stage $target
        Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--install','--sid',$Sid)
        Start-Helper
        Write-InstallMetadata
    } catch {
        $failure = $_
        try {
            Stop-Helper
            if ($changed) {
                if (Test-Path "$target\morphnet-helper.exe") {
                    Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--cleanup')
                    if (-not $oldSid) { Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--uninstall') }
                }
                if (Test-Path $target) { Remove-Item $target -Recurse -Force }
                if (Test-Path $backup) {
                    Copy-Item $backup $target -Recurse
                    Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--install','--sid',$oldSid)
                }
            }
            Restore-InstallMetadata
            if ($oldRunning) { Start-Helper }
            if (Test-Path $backup) { Remove-Item $backup -Recurse -Force }
        } catch { throw "Installation failed: $failure. Rollback failed: $_. Retained backup: $backup" }
        throw $failure
    }
}


try {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    if (-not ([Security.Principal.WindowsPrincipal]$identity).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Administrator rights are required.' }
    if (-not [Environment]::Is64BitProcess -or $env:PROCESSOR_ARCHITECTURE -ne 'AMD64') { throw 'Windows x64 is required.' }
    $build = [int](Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion').CurrentBuildNumber
    if ($build -lt 22000) { throw 'Windows 11 or later is required.' }
    Assert-Closed
    $oldService = Get-Service $serviceName -ErrorAction SilentlyContinue
    $oldRunning = $oldService -and $oldService.Status -eq 'Running'
    $oldMetadata = Get-ItemProperty 'HKLM:\SOFTWARE\MorphNet' -ErrorAction SilentlyContinue
    $oldSid = $oldMetadata.AuthorizedSID
    $oldVersion = $oldMetadata.Version
    if ($Action -eq 'Remove') {
        Stop-Helper
        Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--cleanup')
        Invoke-Helper -Executable "$target\morphnet-helper.exe" -Arguments @('--uninstall')
        # NSIS removes the executable files after this script returns.
        exit 0
    }
    if ($oldSid) { $Sid = $oldSid }
    if ($Sid -notmatch '^S-1-5-21-\d+-\d+-\d+-\d+$') { throw 'A desktop account SID is required.' }
    if (-not $Payload -or -not (Test-Path "$Payload\morphnet.exe")) { throw 'Installer payload is missing.' }
    if ((Test-Path $target) -and -not $oldSid) { throw 'An unmanaged MorphNet directory already exists; remove it before installation.' }
    foreach ($directory in @($target, (Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'MorphNet'))) {
        if ((Test-Path $directory) -and ((Get-Item $directory -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Reparse point refused: $directory" }
    }
    New-Item -ItemType Directory -Path $stage | Out-Null
    # Protected install tree; ordinary users can execute but cannot replace DLLs or scripts.
    & icacls.exe $stage /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-32-545:(OI)(CI)RX' | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Cannot protect installation directory.' }
    Copy-Item "$Payload\*" $stage -Recurse -Force
    if (-not (Test-Path "$stage\wintun.dll")) { throw 'Wintun is missing.' }
    # Detect WebView2 for both per-machine registry views. Install Microsoft's signed
    # Evergreen bootstrapper only when required; do not rely on a user temp DLL.
    $webview = @('HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}', 'HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}') |
        ForEach-Object { (Get-ItemProperty $_ -ErrorAction SilentlyContinue).pv } | Where-Object { $_ -and $_ -ne '0.0.0.0' }
    if (-not $webview) {
        $bootstrap = Join-Path $stage 'MicrosoftEdgeWebview2Setup.exe'
        Invoke-WebRequest 'https://go.microsoft.com/fwlink/p/?LinkId=2124703' -OutFile $bootstrap -UseBasicParsing
        $signature = Get-AuthenticodeSignature $bootstrap
        if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'O=Microsoft Corporation') { throw 'WebView2 bootstrapper signature verification failed.' }
        $process = Start-Process $bootstrap -ArgumentList '/silent','/install' -Wait -PassThru
        if ($process.ExitCode -ne 0) { throw "WebView2 installation failed ($($process.ExitCode))." }
        Remove-Item $bootstrap
    }
    Invoke-Deployment
    if (Test-Path $backup) { Remove-Item $backup -Recurse -Force }
    exit 0
} catch {
    Write-Error $_ -ErrorAction Continue
    exit 1
} finally {
    if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
}
