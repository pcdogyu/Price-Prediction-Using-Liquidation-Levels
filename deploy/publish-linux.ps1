[CmdletBinding()]
param(
    [string]$HostName = "tvbot.lmitis.com",
    [string]$RemoteUser = "root",
    [string]$KeyPath = "",
    [string]$Branch = "binance",
    [string]$Revision = "",
    [string]$RemoteAppRoot = "/opt/Price-Prediction-Using-Liquidation-Levels",
    [switch]$RemoteBuild
)

$ErrorActionPreference = "Stop"
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([string]::IsNullOrWhiteSpace($KeyPath)) {
    $KeyPath = Join-Path $repoRoot "pem\server.pem"
}
$KeyPath = (Resolve-Path $KeyPath).Path

function Invoke-Checked {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [Parameter(Mandatory = $true)][string[]]$Arguments
    )

    & $FilePath @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$FilePath failed with exit code $LASTEXITCODE"
    }
}

function Get-CheckedOutput {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [Parameter(Mandatory = $true)][string[]]$Arguments
    )

    $output = (& $FilePath @Arguments | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) {
        throw "$FilePath failed with exit code $LASTEXITCODE"
    }
    return $output
}

# Git for Windows installs git-core under <root>/<arch>/libexec/git-core.
# Resolve both clients from that same installation, independent of PATH order.
$git = (Get-Command git.exe -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
$gitExecPath = Get-CheckedOutput $git @("--exec-path")
$gitTools = [IO.Path]::GetFullPath((Join-Path $gitExecPath "..\..\..\usr\bin"))
$ssh = Join-Path $gitTools "ssh.exe"
$scp = Join-Path $gitTools "scp.exe"
if (-not (Test-Path -LiteralPath $ssh -PathType Leaf) -or -not (Test-Path -LiteralPath $scp -PathType Leaf)) {
    throw "Git for Windows SSH and SCP are required. Check the Git installation at $gitTools."
}
Write-Host "Using Git for Windows SSH and SCP from $gitTools"
$sourceScript = Join-Path $repoRoot "deploy\unified-upgrade.sh"

if ($RemoteAppRoot -notmatch '^/[A-Za-z0-9._/-]+$') {
    throw "RemoteAppRoot must be a simple absolute Linux path"
}

if ($Branch -notmatch '^[A-Za-z0-9][A-Za-z0-9._/-]*$' -or
    $HostName -notmatch '^[A-Za-z0-9][A-Za-z0-9.-]*$' -or
    $RemoteUser -notmatch '^[A-Za-z0-9_][A-Za-z0-9_-]*$') {
    throw "Invalid branch, SSH host, or SSH username"
}

$currentBranch = Get-CheckedOutput $git @("-C", $repoRoot, "branch", "--show-current")
if ($currentBranch -ne $Branch) {
    throw "current branch '$currentBranch' does not match requested branch '$Branch'"
}
$dirty = & $git -C $repoRoot status --porcelain
if ($LASTEXITCODE -ne 0) {
    throw "unable to read git status"
}
if (-not [string]::IsNullOrWhiteSpace(($dirty | Out-String))) {
    throw "working tree is not clean; commit and push before publishing"
}

Invoke-Checked $git @("-C", $repoRoot, "fetch", "origin", $Branch)
if ([string]::IsNullOrWhiteSpace($Revision)) {
    $Revision = Get-CheckedOutput $git @("-C", $repoRoot, "rev-parse", "HEAD")
}
$Revision = $Revision.Trim().ToLowerInvariant()
if ($Revision -notmatch "^[0-9a-f]{40}$") {
    throw "revision must be a 40-character commit SHA"
}
$head = Get-CheckedOutput $git @("-C", $repoRoot, "rev-parse", "HEAD")
$remoteHead = Get-CheckedOutput $git @("-C", $repoRoot, "rev-parse", "origin/$Branch")
if ($head -ne $Revision -or $remoteHead -ne $Revision) {
    throw "local HEAD, requested revision, and origin/$Branch must match"
}

$sshCommon = @(
    "-i", $KeyPath,
    "-o", "BatchMode=yes",
    "-o", "IdentitiesOnly=yes",
    "-o", "ConnectTimeout=10",
    "-o", "StrictHostKeyChecking=yes"
)
# A clean release checkout may use -KeyPath from the original project's pem/.
# Use only an existing trusted host record. Otherwise keep SSH's known_hosts defaults.
$keyDirectory = Split-Path -Parent $KeyPath
if ($HostName -eq "tvbot.lmitis.com" -and (Split-Path -Leaf $keyDirectory) -eq "pem") {
    $knownHosts = Join-Path (Split-Path -Parent $keyDirectory) "build\tvbot_known_hosts"
    if (Test-Path -LiteralPath $knownHosts -PathType Leaf) {
        $sshCommon += @("-o", ('UserKnownHostsFile="{0}"' -f $knownHosts.Replace('\', '/')))
    }
}
$remote = "{0}@{1}" -f $RemoteUser, $HostName
$remoteArch = Get-CheckedOutput $ssh ($sshCommon + @($remote, "uname -m"))
$goArch = switch ($remoteArch) {
    "x86_64" { "amd64" }
    { $_ -in @("aarch64", "arm64") } { "arm64" }
    default { throw "unsupported remote architecture '$remoteArch'" }
}

if ($RemoteBuild) {
    $remoteCommand = "tr -d '\r' | bash -s -- $Revision $Branch $RemoteAppRoot $goArch"
    Get-Content -Raw -Encoding UTF8 -LiteralPath (Join-Path $PSScriptRoot "remote-build.sh") |
        & $ssh ($sshCommon + @($remote, $remoteCommand))
    if ($LASTEXITCODE -ne 0) { throw "Remote build or release failed with exit code $LASTEXITCODE" }
    Write-Host "Published $Revision using the remote Linux/$goArch build."
    return
}

$go = (Get-Command go -ErrorAction Stop).Source
$tar = (Get-Command tar.exe -ErrorAction Stop).Source
$stage = Join-Path ([IO.Path]::GetTempPath()) ("liquidation-release-" + [Guid]::NewGuid().ToString("N"))
$serverBinary = Join-Path $stage "liquidation-predictor"
$collectorBinary = Join-Path $stage "market-collector"
$manifest = Join-Path $stage "manifest.txt"
$packageName = "liquidation-predictor-$Revision-linux.tar.gz"
$package = Join-Path $stage $packageName
$remoteStage = $null

Push-Location -LiteralPath $repoRoot
try {
    Write-Host "Running local Go tests and vet..."
    Invoke-Checked $go @("test", "./...")
    Invoke-Checked $go @("vet", "./...")
    $null = New-Item -ItemType Directory -Path $stage

    $buildTime = [DateTime]::UtcNow.ToString("yyyy-MM-ddTHH:mm:ssZ", [Globalization.CultureInfo]::InvariantCulture)
    $versionPackage = "github.com/pcdogyu/price-prediction-liquidation-levels/internal/httpapi"
    $ldflags = "-s -w -X $versionPackage.BuildTime=$buildTime -X $versionPackage.BuildRevision=$Revision -X $versionPackage.BuildBranch=$Branch"
    $goVersion = Get-CheckedOutput $go @("version")
    $previousGOOS = $env:GOOS
    $previousGOARCH = $env:GOARCH
    $previousCGO = $env:CGO_ENABLED
    try {
        $env:GOOS = "linux"
        $env:GOARCH = $goArch
        $env:CGO_ENABLED = "0"
        Write-Host "Cross-compiling Linux/$goArch on the publishing machine..."
        Invoke-Checked $go @("build", "-buildvcs=false", "-trimpath", "-ldflags=$ldflags", "-o", $serverBinary, "./cmd/server")
        Invoke-Checked $go @("build", "-buildvcs=false", "-trimpath", "-ldflags=$ldflags", "-o", $collectorBinary, "./cmd/market-collector")
    } finally {
        $env:GOOS = $previousGOOS
        $env:GOARCH = $previousGOARCH
        $env:CGO_ENABLED = $previousCGO
    }
    if ((Get-CheckedOutput $git @("rev-parse", "HEAD")) -ne $Revision -or
        (Get-CheckedOutput $git @("status", "--porcelain"))) {
        throw "The checkout changed during the local build"
    }

    $serverSHA = (Get-FileHash -LiteralPath $serverBinary -Algorithm SHA256).Hash.ToLowerInvariant()
    $collectorSHA = (Get-FileHash -LiteralPath $collectorBinary -Algorithm SHA256).Hash.ToLowerInvariant()
    $manifestLines = @(
        "revision=$Revision",
        "branch=$Branch",
        "architecture=$goArch",
        "go_version=$goVersion",
        "build_time=$buildTime",
        "liquidation_predictor_sha256=$serverSHA",
        "market_collector_sha256=$collectorSHA"
    )
    [IO.File]::WriteAllText($manifest, (($manifestLines -join "`n") + "`n"), [Text.UTF8Encoding]::new($false))
    Invoke-Checked $tar @("-czf", $package, "-C", $stage, "liquidation-predictor", "market-collector", "manifest.txt")
    $packageSHA = (Get-FileHash -LiteralPath $package -Algorithm SHA256).Hash.ToLowerInvariant()

    $uploadDir = Get-CheckedOutput $ssh ($sshCommon + @($remote, "mktemp -d /tmp/liquidation-release.XXXXXXXXXX"))
    if ($uploadDir -cnotmatch '^/tmp/liquidation-release\.[A-Za-z0-9]{10}$') {
        throw "Unexpected staging directory from the server"
    }
    $remoteStage = $uploadDir
    $uploadPath = "$remoteStage/$packageName"
    Write-Host "Uploading $packageName to $HostName for verification and replacement..."
    Invoke-Checked $scp (@("-S", $ssh) + $sshCommon + @($package, "${remote}:$uploadPath"))

    # Strip CR from PowerShell checkout line endings before Bash reads the script.
    $remoteCommand = "tr -d '\r' | bash -s -- $Revision $Branch $RemoteAppRoot $uploadPath $packageSHA"
    Get-Content -Raw -LiteralPath $sourceScript | & $ssh ($sshCommon + @($remote, $remoteCommand))
    if ($LASTEXITCODE -ne 0) {
        throw "remote release verification or replacement failed with exit code $LASTEXITCODE"
    }
    Write-Host "Published $Revision to $HostName using a locally built Linux/$goArch package."
} finally {
    Pop-Location
    if ($remoteStage) {
        try {
            Invoke-Checked $ssh ($sshCommon + @($remote, "rm -f -- $remoteStage/$packageName && rmdir -- $remoteStage"))
        } catch {
            Write-Warning "Could not remove the temporary upload directory on $HostName"
        }
    }
    foreach ($file in @($serverBinary, $collectorBinary, $manifest, $package)) {
        if (Test-Path -LiteralPath $file -PathType Leaf) {
            Remove-Item -LiteralPath $file
        }
    }
    if (Test-Path -LiteralPath $stage -PathType Container) {
        Remove-Item -LiteralPath $stage
    }
}
