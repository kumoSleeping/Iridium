package connectscript

import _ "embed"

//go:embed unregister.py
var unregisterPython string

//go:embed unregister.ps1
var unregisterWindows string

// LegacyUnregister is for script versions before service.unregister. Take the
// config path from the running connector that started this command, never from
// the request, a display name, or a guess at the server's public URL.
func LegacyUnregister(os string) (shell, line string) {
	switch os {
	case "windows":
		return "ps", `
$ErrorActionPreference = 'Stop'
$parent = (Get-CimInstance Win32_Process -Filter "ProcessId=$PID").ParentProcessId
$cmd = (Get-CimInstance Win32_Process -Filter "ProcessId=$parent").CommandLine
$dir = [regex]::Escape((Join-Path $env:LOCALAPPDATA 'iridium-connect'))
if ($cmd -notmatch ('-File "' + $dir + '\\connect\.ps1" -Mode run -ConfigPath "' + $dir + '\\([0-9a-f]{12})\.json"\s*$')) {
  # An older foreground PowerShell has no -ConfigPath. Only confirm
  # absence when there is no Lite Bash task at all. Never guess a key.
  $scheduler = New-Object -ComObject Schedule.Service
  $scheduler.Connect()
  foreach ($task in $scheduler.GetFolder('\').GetTasks(1)) {
    if ($task.Name -match '^IridiumConnect-') { throw 'Cannot identify the running Lite Bash service' }
  }
  Write-Output 'unregistered'
  return
}
$key = $Matches[1]
` + unregisterWindows
	case "linux", "darwin":
		return "", "exec python3 - <<'IR_UNREGISTER'\n" + unregisterPython + `
import os, re, subprocess
parent = subprocess.check_output(['ps', '-ww', '-p', str(os.getppid()), '-o', 'command='], text=True, timeout=4)
base = os.environ.get('XDG_DATA_HOME') or os.path.expanduser('~/.local/share')
folder = os.path.join(base, 'iridium-connect')
args = re.escape(os.path.join(folder, 'agent.py')) + ' run ' + re.escape(folder)
match = re.search(r' ' + args + r'/([0-9a-f]{12}\.json)\s*$', parent)
if not match:
    raise RuntimeError('cannot identify the running Lite Bash service')
unregister_service(os.path.join(folder, match.group(1)), legacy=True)
print('unregistered')
IR_UNREGISTER
`
	}
	return "", ""
}
