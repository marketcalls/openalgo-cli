# OpenAlgo CLI installer for Windows.
#
#   irm https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.ps1 | iex
#
# Environment overrides:
#   OPENALGO_CLI_VERSION   release tag to install (default: latest), e.g. v0.0.1
#   OPENALGO_INSTALL_DIR   install directory (default: %LOCALAPPDATA%\Programs\openalgo)
#   OPENALGO_NO_SKILL      set to 1 to skip installing the skill for coding agents

# In a block of its own: iex runs this in the window of the user, whose settings and
# variables must stay as they are.
& {
    $ErrorActionPreference = 'Stop'
    # The progress bar makes Invoke-WebRequest many times slower in Windows PowerShell 5.1.
    $ProgressPreference = 'SilentlyContinue'

    $repo = 'marketcalls/openalgo-cli'

    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }

    # Older Windows PowerShell defaults can exclude TLS 1.2, which GitHub requires.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    # Resolve the newest release from the github.com/.../releases/latest redirect,
    # which is not subject to the GitHub API's anonymous rate limit; the API is
    # the fallback.
    function Get-LatestTag {
        try {
            $req = [System.Net.WebRequest]::Create("https://github.com/$repo/releases/latest")
            $req.AllowAutoRedirect = $false
            $resp = $req.GetResponse()
            $loc = $resp.Headers['Location']
            $resp.Close()
            if ($loc -match '/releases/tag/([^/]+)$') { return $Matches[1] }
        } catch { }
        return (Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest" -UseBasicParsing).tag_name
    }

    $version = $env:OPENALGO_CLI_VERSION
    if (-not $version) {
        $version = Get-LatestTag
    }
    if ($version -match '^\d') { $version = "v$version" }
    $num = $version.TrimStart('v')

    $archive = "openalgo-cli_${num}_windows_${arch}.zip"
    $base = "https://github.com/$repo/releases/download/$version"

    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("openalgo-" + [guid]::NewGuid())
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading openalgo $version (windows/$arch)..."
        Invoke-WebRequest "$base/$archive" -OutFile (Join-Path $tmp $archive) -UseBasicParsing
        Invoke-WebRequest "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt') -UseBasicParsing

        $line = Get-Content (Join-Path $tmp 'checksums.txt') | Where-Object { $_ -match " $([regex]::Escape($archive))$" }
        if (-not $line) { throw "no checksum for $archive" }
        $expected = ($line -split '\s+')[0]
        # .NET directly rather than Get-FileHash / Expand-Archive: those are
        # script-module cmdlets that fail to load when Windows PowerShell is
        # started from PowerShell 7 (which is how `openalgo update` can run).
        $sha = [System.Security.Cryptography.SHA256]::Create()
        $fs = [System.IO.File]::OpenRead((Join-Path $tmp $archive))
        try { $actual = -join ($sha.ComputeHash($fs) | ForEach-Object { $_.ToString('x2') }) } finally { $fs.Close() }
        if ($expected -ne $actual) { throw "checksum mismatch for $archive" }

        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $unzipped = Join-Path $tmp 'unzipped'
        [System.IO.Compression.ZipFile]::ExtractToDirectory((Join-Path $tmp $archive), $unzipped)

        $dir = $env:OPENALGO_INSTALL_DIR
        if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\openalgo' }
        $dir = (New-Item -ItemType Directory -Path $dir -Force).FullName
        $target = Join-Path $dir 'openalgo.exe'
        # Windows locks a running executable against overwrite but allows a
        # rename, so `openalgo update` (which runs this script from inside
        # openalgo.exe) moves the running binary aside first. The leftover .old
        # is removed on the next install, once nothing is running it. A window
        # that is still open holds its own one, so this one takes a free name.
        Get-ChildItem $dir -Filter 'openalgo.exe.old*' | Remove-Item -Force -ErrorAction SilentlyContinue
        $old = "$target.old"
        $n = 1
        while (Test-Path $old) { $n++; $old = "$target.old$n" }
        $moved = Test-Path $target
        if ($moved) { Move-Item $target $old -Force }
        try {
            Copy-Item (Join-Path $unzipped 'openalgo.exe') $target -Force
        } catch {
            # A full disk or a virus scanner: the program from before stays.
            if ($moved) {
                Remove-Item $target -Force -ErrorAction SilentlyContinue
                Move-Item $old $target -Force
            }
            throw
        }
        Remove-Item $old -Force -ErrorAction SilentlyContinue

        # Read and written as it is stored: [Environment] would replace every
        # %VARIABLE% in the PATH of the user by its value of today.
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
        try {
            $userPath = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            $known = $userPath -split ';' | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') }
            if ($known -notcontains $dir.TrimEnd('\')) {
                $newPath = (@($userPath.TrimEnd(';'), $dir) | Where-Object { $_ }) -join ';'
                $key.SetValue('Path', $newPath, [Microsoft.Win32.RegistryValueKind]::ExpandString)
                # Tells the running programs that the environment changed, which
                # writing to the registry does not. The variable never exists:
                # from PowerShell 7.5 on a plain $null would store an empty one.
                [Environment]::SetEnvironmentVariable('OPENALGO_INSTALL_NOTICE', [NullString]::Value, 'User')
                Write-Host "Added $dir to your user PATH. Terminal windows that are already open do not know it yet."
            }
        } finally { $key.Close() }
        # So that the next step works in this window too.
        if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }
        Write-Host "Installed openalgo $version to $dir\openalgo.exe"

        # Teach the coding agents on this machine to use the CLI. The install is
        # already done, so nothing here may fail it. Releases without the skill
        # command are left alone.
        if (-not $env:OPENALGO_NO_SKILL -or $env:OPENALGO_NO_SKILL -eq '0') {
            $note = 'Note: the skill for coding agents was not installed. To try again: openalgo skill install'
            # With 'Stop', Windows PowerShell 5.1 ends the script when a program
            # writes to a redirected stderr.
            $ErrorActionPreference = 'SilentlyContinue'
            try {
                & $target skill --help 2>&1 | Out-Null
                if ($LASTEXITCODE -eq 0) {
                    & $target skill install
                    if ($LASTEXITCODE -ne 0) { Write-Host $note }
                }
            } catch { Write-Host $note }
            $ErrorActionPreference = 'Stop'
            # Callers that end with the last exit code must not see this one.
            $global:LASTEXITCODE = 0
        }
        $config = $env:OPENALGO_CONFIG_DIR
        if (-not $config) { $config = Join-Path $env:USERPROFILE '.config\openalgo' }
        if (Test-Path (Join-Path $config 'profiles')) {
            Write-Host "What is new: https://github.com/$repo/releases/tag/$version"
        } else {
            Write-Host 'Next: openalgo profile login'
        }
    }
    finally {
        Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
}
