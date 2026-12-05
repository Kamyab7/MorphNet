# No administrator rights, registry edits, service changes, or tunnel required.
# Load only installer function definitions, then inject helper/service failures
# against real temporary deployment files.
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
foreach ($file in @('scripts/install-windows.ps1','scripts/build-release-windows.ps1')) {
    $parseErrors = $null
    $ast = [Management.Automation.Language.Parser]::ParseFile((Join-Path $root $file), [ref]$null, [ref]$parseErrors)
    if ($parseErrors.Count) { throw "PowerShell parse errors in ${file}: $parseErrors" }
    if ($file -eq 'scripts/install-windows.ps1') {
        foreach ($definition in $ast.FindAll({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst]}, $false)) {
            . ([ScriptBlock]::Create($definition.Extent.Text))
        }
    }
}
function Assert($Condition, [string]$Message) { if (-not $Condition) { throw $Message } }
$fixture = Join-Path ([IO.Path]::GetTempPath()) "morphnet-installer-test-$([Guid]::NewGuid().ToString('N'))"
New-Item -ItemType Directory $fixture | Out-Null
try {
    # Verify actual argument forwarding without executing an external program.
    function Fake-Executable { $script:forwarded = @($args); $global:LASTEXITCODE = 0 }
    Invoke-Helper -Executable 'Fake-Executable' -Arguments @('--install','--sid','S-1-5-21-1-2-3-1001')
    Assert (($forwarded -join '|') -eq '--install|--sid|S-1-5-21-1-2-3-1001') 'Helper argument forwarding failed.'

    function Invoke-Helper([string]$Executable, [string[]]$Arguments) {
        $operation = $Arguments[0]
        $content = Get-Content $Executable -Raw
        $script:events.Add("$operation/$content")
        if ($script:failure -eq 'install' -and $operation -eq '--install' -and $content -eq 'new') { throw 'injected service registration failure' }
        if ($script:failure -eq 'cleanup' -and $operation -eq '--cleanup' -and $content -eq 'old') { throw 'injected old cleanup failure' }
    }
    function Stop-Helper { $script:events.Add('stop') }
    function Start-Helper {
        $content = Get-Content "$target/morphnet-helper.exe" -Raw
        $script:events.Add("start/$content")
        if ($script:failure -in @('startup','rollback') -and $content -eq 'new') { throw 'injected new startup failure' }
        if ($script:failure -eq 'rollback' -and $content -eq 'old') { throw 'injected rollback startup failure' }
    }
    function Write-InstallMetadata {
        if ($script:failure -eq 'metadata') { throw 'injected registry failure' }
        $script:events.Add('commit')
    }
    function Restore-InstallMetadata { $script:events.Add('restore-metadata') }

    foreach ($fresh in @($false,$true)) {
        foreach ($failure in @('none','cleanup','install','startup','metadata','rollback')) {
            if ($fresh -and $failure -in @('cleanup','rollback')) { continue }
            $case = Join-Path $fixture "$fresh-$failure"
            $target = Join-Path $case 'MorphNet'
            $stage = Join-Path $case 'stage'
            $backup = Join-Path $case 'backup'
            $oldSid = if ($fresh) { $null } else { 'S-1-5-21-1-2-3-1001' }
            $oldRunning = -not $fresh
            $Sid = 'S-1-5-21-1-2-3-1001'
            $script:events = [Collections.Generic.List[string]]::new()
            New-Item -ItemType Directory $stage -Force | Out-Null
            [IO.File]::WriteAllText("$stage/morphnet-helper.exe",'new')
            if (-not $fresh) {
                New-Item -ItemType Directory $target | Out-Null
                [IO.File]::WriteAllText("$target/morphnet-helper.exe",'old')
            }
            $caught = $null
            try { Invoke-Deployment } catch { $caught = $_ }
            if ($failure -eq 'none') {
                Assert (-not $caught) "Unexpected deployment failure: $caught"
                Assert ((Get-Content "$target/morphnet-helper.exe" -Raw) -eq 'new') 'New files missing.'
                Assert ($events.Contains('commit')) 'Metadata was not committed.'
            } else {
                Assert ($null -ne $caught) "Expected failure was not reported: $failure"
                if ($fresh) {
                    Assert (-not (Test-Path $target)) 'Failed fresh install left installed files.'
                    Assert (($events -join '|').Contains('--uninstall/new')) 'Fresh install service was not removed.'
                } else {
                    Assert ((Get-Content "$target/morphnet-helper.exe" -Raw) -eq 'old') 'Previous files were not restored.'
                    Assert ($events.Contains('start/old')) 'Previous running service was not restarted.'
                }
                if ($failure -eq 'rollback') { Assert ($caught.ToString().Contains('Rollback failed')) 'Rollback failure was hidden.' }
            }
        }
    }
    'Windows installer transaction fixtures passed.'
} finally { Remove-Item $fixture -Recurse -Force }
