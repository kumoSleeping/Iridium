$ErrorActionPreference = 'Stop'
if ($key -cnotmatch '^[0-9a-f]{12}$') { throw 'Invalid Lite Bash registration' }
$dir = Join-Path $env:LOCALAPPDATA 'iridium-connect'
$name = 'IridiumConnect-' + $key
$scheduler = New-Object -ComObject Schedule.Service
$scheduler.Connect()
$folder = $scheduler.GetFolder('\')
function Get-LiteBashTask {
  try { return $folder.GetTask($name) }
  catch {
    # FILE_NOT_FOUND is the only successful negative lookup.
    if ($_.Exception.GetBaseException().HResult -ne -2147024894) { throw }
  }
}
$task = Get-LiteBashTask
if ($task) {
  $actions = $task.Definition.Actions
  $suffix = '-File "' + (Join-Path $dir 'connect.ps1') + '" -Mode run -ConfigPath "' + (Join-Path $dir ($key + '.json')) + '"'
  if ($actions.Count -ne 1 -or $actions.Item(1).Path -ne 'powershell.exe' -or !$actions.Item(1).Arguments.EndsWith($suffix, [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Different task with the same name'
  }
  $folder.DeleteTask($name, 0)
  if (Get-LiteBashTask) { throw 'Logon task still registered' }
}
Write-Output 'unregistered'
