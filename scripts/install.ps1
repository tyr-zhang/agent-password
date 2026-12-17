# agent-pwd installer for Windows (amd64).
#
#   irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
#
# Environment overrides:
#   $env:AGENT_PWD_VERSION       pin a release tag (e.g. v1.3.0)
#   $env:AGENT_PWD_INSTALL_DIR   install directory (default %LOCALAPPDATA%\Programs\agent-pwd)
#   $env:AGENT_PWD_DOWNLOAD_BASE release download base URL (for mirrors / air-gapped hosts)

$ErrorActionPreference = 'Stop'
try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch {}

$Repo = 'tyr-zhang/agent-password'

$Version = $env:AGENT_PWD_VERSION
if (-not $Version) {
    Write-Host '==> resolving the latest release'
    # Follow where the releases page points, as `agent-pwd upgrade` does. The
    # API is not asked: its allowance for anonymous callers is small, and it
    # answers 403 long before the download endpoints refuse anyone.
    $tag = $null
    try {
        $req = [System.Net.HttpWebRequest]::Create("https://github.com/$Repo/releases/latest")
        $req.AllowAutoRedirect = $false
        $req.Method = 'HEAD'
        $resp = $req.GetResponse()
        $location = $resp.Headers['Location']
        $resp.Close()
        if ($location -match '/tag/([^/]+)$') { $tag = $Matches[1] }
    } catch {}
    if (-not $tag) {
        throw 'could not resolve the latest release (no release published yet, or GitHub unreachable); set AGENT_PWD_VERSION'
    }
    $Version = $tag
}
if ($Version -notlike 'v*') { $Version = "v$Version" }

if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
    throw "unsupported architecture: $env:PROCESSOR_ARCHITECTURE (releases ship windows/amd64)"
}

$Asset = "agent-pwd_${Version}_windows_amd64.zip"
$Base = $env:AGENT_PWD_DOWNLOAD_BASE
if (-not $Base) { $Base = "https://github.com/$Repo/releases/download/$Version" }

$Tmp = Join-Path ([IO.Path]::GetTempPath()) ("agent-pwd-install-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Tmp | Out-Null
try {
    Write-Host "==> downloading $Asset"
    Invoke-WebRequest -Uri "$Base/$Asset" -OutFile (Join-Path $Tmp $Asset)
    Invoke-WebRequest -Uri "$Base/checksums.txt" -OutFile (Join-Path $Tmp 'checksums.txt')

    $Match = Select-String -Path (Join-Path $Tmp 'checksums.txt') -Pattern ('^\S+\s+' + [regex]::Escape($Asset) + '\s*$')
    if (-not $Match) { throw "no checksum for $Asset in checksums.txt" }
    $Expected = (($Match.Line -split '\s+')[0]).ToLower()
    $Actual = (Get-FileHash (Join-Path $Tmp $Asset) -Algorithm SHA256).Hash.ToLower()
    if ($Actual -ne $Expected) { throw "checksum mismatch for $Asset (expected $Expected, got $Actual)" }
    Write-Host '==> checksum OK'

    Expand-Archive -Path (Join-Path $Tmp $Asset) -DestinationPath $Tmp
    $Exe = Join-Path $Tmp 'agent-pwd.exe'
    if (-not (Test-Path $Exe)) { throw 'archive did not contain agent-pwd.exe' }

    $InstallDir = $env:AGENT_PWD_INSTALL_DIR
    if (-not $InstallDir) { $InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\agent-pwd' }
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    Move-Item -Force -Path $Exe -Destination (Join-Path $InstallDir 'agent-pwd.exe')

    $UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (($UserPath -split ';') -notcontains $InstallDir) {
        [Environment]::SetEnvironmentVariable('Path', "$UserPath;$InstallDir", 'User')
        Write-Host "==> added $InstallDir to your user PATH (open a new terminal to pick it up)"
    }

    Write-Host "==> installed agent-pwd to $(Join-Path $InstallDir 'agent-pwd.exe')"
    & (Join-Path $InstallDir 'agent-pwd.exe') version
} finally {
    Remove-Item -Recurse -Force $Tmp -ErrorAction SilentlyContinue
}

Write-Host ''
Write-Host 'Next steps:'
Write-Host '  agent-pwd init              # create the vault and master password'
Write-Host '  agent-pwd service install   # optional: autostart the daemon'
Write-Host '  agent-pwd daemon            # start the daemon'
Write-Host '  agent-pwd unlock            # unlock the session'
