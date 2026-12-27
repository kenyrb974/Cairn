# Cairn agent for Windows: measures this machine and sends the figures to the
# console. Written by `cairn agent -unit`. See docs/AGENT.md.
#
# In PowerShell, as administrator, from the folder that holds cairn.exe:
#   .\cairn.exe agent -unit > agent.ps1
#   powershell -ExecutionPolicy Bypass -File agent.ps1 -Url https://cairn.example.com
# It asks for the token. Run it again to update the program or the address,
# or with -Remove to take everything away.
param(
    [string]$Url,
    [string]$TokenFile,                  # a file with the token; asked for when absent
    [string]$CaFile,                     # certificate authority of the console, when private
    [string]$Program = '.\cairn.exe',
    [switch]$Remove
)
$ErrorActionPreference = 'Stop'
$name = 'CairnAgent'
$folder = Join-Path $env:ProgramFiles 'Cairn Agent'
$log = "HKLM:\SYSTEM\CurrentControlSet\Services\EventLog\Application\$name"

function Run { # a program that fails stops the script
    $exe, $rest = $args
    $said = & $exe $rest 2>&1
    if ($LASTEXITCODE -ne 0) { throw "$exe $rest : $said" }
}

$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Run this script as administrator.' }

$service = Get-Service $name -ErrorAction SilentlyContinue
if ($Remove) {
    if ($service) { Stop-Service $name -Force; Run sc.exe delete $name }
    if (Test-Path $folder) { Remove-Item $folder -Recurse -Force }
    if (Test-Path $log) { Remove-Item $log -Recurse }
    'Cairn agent removed. Revoke its token in the console.'
    return
}

$address = $Url -as [Uri]
if (-not $address -or -not $address.IsAbsoluteUri -or $Url -match '["\s]') { throw '-Url is required, for example https://cairn.example.com' }
$source = (Resolve-Path $Program).Path
$token = Join-Path $folder 'token'
if ($TokenFile) { $secret = (Get-Content $TokenFile -Raw).Trim() }
elseif (-not (Test-Path $token)) { $secret = (Read-Host 'Token of this machine (cairna_...)').Trim() }
if ($service) { Stop-Service $name -Force }

# Program Files: only administrators write there.
New-Item $folder -ItemType Directory -Force | Out-Null
$exe = Join-Path $folder 'cairn.exe'
Copy-Item $source $exe -Force
$command = "`"$exe`" agent -url $Url -token-file `"$token`""
if ($CaFile) {
    $ca = Join-Path $folder 'ca.pem'
    Copy-Item $CaFile $ca -Force
    $command += " -ca-file `"$ca`""
}

# An account without rights, and an identity of its own for the token.
if (-not $service) { New-Service $name -BinaryPathName $command -DisplayName 'Cairn agent' -StartupType Automatic | Out-Null }
Set-ItemProperty "HKLM:\SYSTEM\CurrentControlSet\Services\$name" ImagePath $command
Set-ItemProperty "HKLM:\SYSTEM\CurrentControlSet\Services\$name" Description 'Measures this machine and sends the figures to Cairn.'
Run sc.exe config $name obj= 'NT AUTHORITY\LocalService'
Run sc.exe sidtype $name unrestricted
Run sc.exe privs $name SeChangeNotifyPrivilege
Run sc.exe failure $name reset= 86400 actions= restart/30000/restart/30000/restart/60000
Run sc.exe failureflag $name 1

# Only administrators, the system and this service read the token. The rights
# are set before it is written.
if ($secret) {
    if (-not (Test-Path $token)) { New-Item $token -ItemType File | Out-Null }
    Run icacls.exe $token /inheritance:r /grant:r '*S-1-5-32-544:F' '*S-1-5-18:F' "NT SERVICE\${name}:R"
    [IO.File]::WriteAllText($token, $secret)
}

# The messages of the agent go to the event log.
New-Item $log -Force | Out-Null
New-ItemProperty $log EventMessageFile -Value '%SystemRoot%\System32\EventCreate.exe' -PropertyType ExpandString -Force | Out-Null
New-ItemProperty $log TypesSupported -Value 7 -PropertyType DWord -Force | Out-Null

Start-Service $name
"Cairn agent started. Its messages: Get-EventLog Application -Source $name -Newest 5"
