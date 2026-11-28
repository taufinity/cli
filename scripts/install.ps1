# Taufinity CLI installer for Windows (PowerShell 5.1 or newer, no admin rights).
#
#   powershell -ExecutionPolicy Bypass -c "irm https://github.com/taufinity/cli/releases/latest/download/install.ps1 | iex"
#
# Downloads taufinity_windows_amd64.exe and checksums.txt from the latest GitHub
# release, refuses to install when the SHA256 does not match, installs to
# %LOCALAPPDATA%\Programs\taufinity\taufinity.exe and adds that folder to the
# user PATH when it is missing.

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

# Older PowerShell defaults to TLS 1.0, which GitHub refuses.
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$base = 'https://github.com/taufinity/cli/releases/latest/download'
$asset = 'taufinity_windows_amd64.exe'
$installDir = Join-Path $env:LOCALAPPDATA 'Programs\taufinity'
$target = Join-Path $installDir 'taufinity.exe'

$work = Join-Path ([IO.Path]::GetTempPath()) ('taufinity-install-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $work | Out-Null

try {
    Write-Host "Downloading $asset ..."
    $exe = Join-Path $work $asset
    $sums = Join-Path $work 'checksums.txt'
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $exe
    Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $sums

    # checksums.txt is sha256sum output: "<hash>  <file name>" per line.
    $expected = $null
    foreach ($line in Get-Content -Path $sums) {
        $parts = $line.Trim() -split '\s+'
        if ($parts.Length -eq 2 -and $parts[1].TrimStart('*') -eq $asset) {
            $expected = $parts[0].ToLowerInvariant()
        }
    }
    if (-not $expected) {
        throw "No checksum for $asset in checksums.txt. Nothing was installed."
    }
    $actual = (Get-FileHash -Algorithm SHA256 -Path $exe).Hash.ToLowerInvariant()
    if ($actual -ne $expected) {
        throw "Checksum mismatch for $asset (expected $expected, got $actual). Nothing was installed."
    }
    Write-Host 'Checksum verified.'

    New-Item -ItemType Directory -Force -Path $installDir | Out-Null
    if (Test-Path $target) {
        # A running taufinity.exe cannot be overwritten, but it can be renamed.
        $old = "$target.old"
        if (Test-Path $old) { Remove-Item -Force $old -ErrorAction SilentlyContinue }
        Move-Item -Force -Path $target -Destination $old
    }
    Move-Item -Force -Path $exe -Destination $target
}
finally {
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}

# Add the folder to the user PATH (no admin rights) when it is not there yet.
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$entries = @()
if ($userPath) { $entries = $userPath -split ';' | Where-Object { $_ -ne '' } }
if ($entries -notcontains $installDir) {
    $newPath = (($entries + $installDir) -join ';')
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    Write-Host "Added $installDir to your PATH. Open a new terminal to use it."
}
if (($env:Path -split ';') -notcontains $installDir) {
    $env:Path = "$env:Path;$installDir"
}

Write-Host ''
& $target version
Write-Host ''
Write-Host 'Next step: taufinity auth login'
