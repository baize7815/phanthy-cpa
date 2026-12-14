[CmdletBinding(SupportsShouldProcess)]
param(
    [string]$Executable = (Join-Path $env:LOCALAPPDATA 'PhanthyWork\PhanthyWork.exe'),
    [string]$TaskName = 'PhanthyWork-DailyLaunch'
)

$ErrorActionPreference = 'Stop'
$app = Get-Item -LiteralPath $Executable
if ($app.PSIsContainer -or $app.Extension -ine '.exe') {
    throw 'Executable must point to PhanthyWork.exe.'
}

$identity = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
$action = New-ScheduledTaskAction -Execute $app.FullName -WorkingDirectory $app.DirectoryName
$trigger = New-ScheduledTaskTrigger -Daily -At ([datetime]::Today.AddHours(9))
$principal = New-ScheduledTaskPrincipal -UserId $identity -LogonType Interactive
$settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([timespan]::Zero) -MultipleInstances Parallel

if ($PSCmdlet.ShouldProcess($TaskName, "Schedule PhanthyWork at 09:00 local time for $identity")) {
    Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal `
        -Settings $settings -Description 'Open the official PhanthyWork app at 09:00 local time.' | Out-Null
    Get-ScheduledTask -TaskName $TaskName -TaskPath '\'
}
