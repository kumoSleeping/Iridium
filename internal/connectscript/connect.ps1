# Connects this Windows personal computer to Iridium using a native PowerShell script
# (.NET ClientWebSocket + kernel32 ConPTY interactive terminal, files, cmd/PowerShell runs)
# locked to the issuing user. Automatically stops legacy `iridium.exe computer` processes/tasks.
#
# Usage:
#   powershell -c "& ([scriptblock]::Create((irm '<origin>/connect.ps1'))) '<origin>' '<code>'"
param(
  [string]$Origin = '{{ORIGIN}}',
  [string]$Code = '',
  [string]$Mode = 'install',
  [string]$ConfigPath = ''
)
$ErrorActionPreference = 'Stop'

function Stop-LegacyIr {
  try {
    Get-ScheduledTask -ErrorAction SilentlyContinue | Where-Object { $_.TaskName -match '^Iridium(Computer|Join)' } | ForEach-Object {
      Stop-ScheduledTask -TaskName $_.TaskName -ErrorAction SilentlyContinue
      Unregister-ScheduledTask -TaskName $_.TaskName -Confirm:$false -ErrorAction SilentlyContinue
    }
  } catch {}
  try {
    Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
      $_.CommandLine -and ($_.CommandLine -match '(?i)(^|[\s\\/"])iridium(\.exe)?[\s"]+computer(\s|$)' -or $_.CommandLine -match '(?i)(^|[\s\\/"])ir(\.exe)?[\s"]+computer(\s|$)')
    } | ForEach-Object {
      Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
    }
  } catch {}
}

$ConPtySource = @'
using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using Microsoft.Win32.SafeHandles;

public sealed class IrConPty : IDisposable {
    const uint EXTENDED_STARTUPINFO_PRESENT = 0x00080000;
    const int PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE = 0x00020016;
    const uint INFINITE = 0xFFFFFFFF;

    [StructLayout(LayoutKind.Sequential)]
    struct COORD { public short X; public short Y; }

    [StructLayout(LayoutKind.Sequential)]
    struct SECURITY_ATTRIBUTES { public int nLength; public IntPtr lpSecurityDescriptor; public int bInheritHandle; }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct STARTUPINFOEX {
        public STARTUPINFO StartupInfo;
        public IntPtr lpAttributeList;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct STARTUPINFO {
        public int cb; public string lpReserved; public string lpDesktop; public string lpTitle;
        public int dwX; public int dwY; public int dwXSize; public int dwYSize;
        public int dwXCountChars; public int dwYCountChars; public int dwFillAttribute;
        public int dwFlags; public short wShowWindow; public short cbReserved2;
        public IntPtr lpReserved2; public IntPtr hStdInput; public IntPtr hStdOutput; public IntPtr hStdError;
    }

    [StructLayout(LayoutKind.Sequential)]
    struct PROCESS_INFORMATION { public IntPtr hProcess; public IntPtr hThread; public int dwProcessId; public int dwThreadId; }

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool CreatePipe(out SafeFileHandle hReadPipe, out SafeFileHandle hWritePipe, ref SECURITY_ATTRIBUTES lpPipeAttributes, int nSize);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern int CreatePseudoConsole(COORD size, SafeFileHandle hInput, SafeFileHandle hOutput, uint dwFlags, out IntPtr phPC);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern int ResizePseudoConsole(IntPtr hPC, COORD size);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern void ClosePseudoConsole(IntPtr hPC);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool InitializeProcThreadAttributeList(IntPtr lpAttributeList, int dwAttributeCount, int dwFlags, ref IntPtr lpSize);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool UpdateProcThreadAttribute(IntPtr lpAttributeList, uint dwFlags, IntPtr Attribute, IntPtr lpValue, IntPtr cbSize, IntPtr lpPreviousValue, IntPtr lpReturnSize);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern void DeleteProcThreadAttributeList(IntPtr lpAttributeList);

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool CreateProcessW(string lpApplicationName, StringBuilder lpCommandLine, IntPtr lpProcessAttributes, IntPtr lpThreadAttributes, bool bInheritHandles, uint dwCreationFlags, IntPtr lpEnvironment, string lpCurrentDirectory, ref STARTUPINFOEX lpStartupInfo, out PROCESS_INFORMATION lpProcessInformation);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern uint WaitForSingleObject(IntPtr hHandle, uint dwMilliseconds);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool GetExitCodeProcess(IntPtr hProcess, out int lpExitCode);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool TerminateProcess(IntPtr hProcess, uint uExitCode);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool CloseHandle(IntPtr hObject);

    IntPtr _hpc;
    IntPtr _hProcess;
    IntPtr _hThread;
    SafeFileHandle _inWrite;
    SafeFileHandle _outRead;
    public FileStream InputStream { get; private set; }
    public FileStream OutputStream { get; private set; }

    public static IrConPty Start(string commandLine, string cwd, short cols, short rows) {
        var p = new IrConPty();
        var sa = new SECURITY_ATTRIBUTES { nLength = Marshal.SizeOf(typeof(SECURITY_ATTRIBUTES)), bInheritHandle = 1 };
        SafeFileHandle inRead, outWrite;
        if (!CreatePipe(out inRead, out p._inWrite, ref sa, 0)) throw new IOException("CreatePipe(in) failed");
        if (!CreatePipe(out p._outRead, out outWrite, ref sa, 0)) throw new IOException("CreatePipe(out) failed");
        var hr = CreatePseudoConsole(new COORD { X = cols, Y = rows }, inRead, outWrite, 0, out p._hpc);
        inRead.Dispose();
        outWrite.Dispose();
        if (hr != 0) throw new IOException("CreatePseudoConsole failed: 0x" + hr.ToString("X"));

        IntPtr lpSize = IntPtr.Zero;
        InitializeProcThreadAttributeList(IntPtr.Zero, 1, 0, ref lpSize);
        IntPtr attrList = Marshal.AllocHGlobal(lpSize);
        try {
            if (!InitializeProcThreadAttributeList(attrList, 1, 0, ref lpSize)) throw new IOException("InitializeProcThreadAttributeList failed");
            if (!UpdateProcThreadAttribute(attrList, 0, (IntPtr)PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, p._hpc, (IntPtr)IntPtr.Size, IntPtr.Zero, IntPtr.Zero))
                throw new IOException("UpdateProcThreadAttribute failed");
            var si = new STARTUPINFOEX();
            si.StartupInfo.cb = Marshal.SizeOf(typeof(STARTUPINFOEX));
            si.lpAttributeList = attrList;
            PROCESS_INFORMATION pi;
            var cmd = new StringBuilder(commandLine);
            if (!CreateProcessW(null, cmd, IntPtr.Zero, IntPtr.Zero, false, EXTENDED_STARTUPINFO_PRESENT, IntPtr.Zero, cwd, ref si, out pi))
                throw new IOException("CreateProcessW failed: " + Marshal.GetLastWin32Error());
            p._hProcess = pi.hProcess;
            p._hThread = pi.hThread;
            p.InputStream = new FileStream(p._inWrite, FileAccess.Write, 4096, false);
            p.OutputStream = new FileStream(p._outRead, FileAccess.Read, 16384, false);
            return p;
        } finally {
            DeleteProcThreadAttributeList(attrList);
            Marshal.FreeHGlobal(attrList);
        }
    }

    public void Resize(short cols, short rows) {
        if (_hpc != IntPtr.Zero && cols > 0 && rows > 0) ResizePseudoConsole(_hpc, new COORD { X = cols, Y = rows });
    }

    public int WaitExit() {
        if (_hProcess == IntPtr.Zero) return 0;
        WaitForSingleObject(_hProcess, INFINITE);
        int code = 0;
        GetExitCodeProcess(_hProcess, out code);
        return code;
    }

    public void Kill() {
        if (_hProcess != IntPtr.Zero) TerminateProcess(_hProcess, 1);
        if (_hpc != IntPtr.Zero) { ClosePseudoConsole(_hpc); _hpc = IntPtr.Zero; }
    }

    public void Dispose() {
        try { if (InputStream != null) InputStream.Dispose(); } catch {}
        try { if (OutputStream != null) OutputStream.Dispose(); } catch {}
        if (_hpc != IntPtr.Zero) { ClosePseudoConsole(_hpc); _hpc = IntPtr.Zero; }
        if (_hThread != IntPtr.Zero) { CloseHandle(_hThread); _hThread = IntPtr.Zero; }
        if (_hProcess != IntPtr.Zero) { CloseHandle(_hProcess); _hProcess = IntPtr.Zero; }
    }
}
'@

function Get-StateDir {
  $d = Join-Path $env:LOCALAPPDATA 'iridium-connect'
  New-Item -ItemType Directory -Force -Path $d | Out-Null
  return $d
}

function Get-ShortHash([string]$Text) {
  $sha = [System.Security.Cryptography.SHA256]::Create()
  $bytes = $sha.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($Text))
  return ([System.BitConverter]::ToString($bytes) -replace '-', '').ToLower().Substring(0, 12)
}

function Resolve-UserPath([string]$Raw, [string[]]$Roots, [string[]]$Scope) {
  $homeDir = $env:USERPROFILE
  if ([string]::IsNullOrEmpty($Raw)) { $p = $homeDir }
  elseif ($Raw -eq '~' -or $Raw.StartsWith('~/') -or $Raw.StartsWith('~\')) { $p = Join-Path $homeDir $Raw.Substring(1).TrimStart('/','\') }
  elseif (-not [System.IO.Path]::IsPathRooted($Raw)) { $p = Join-Path $homeDir $Raw }
  else { $p = $Raw }
  $full = [System.IO.Path]::GetFullPath($p)
  $allowed = @()
  if ($Roots) { $allowed = $Roots }
  if ($Scope -and $Scope.Count -gt 0) {
    if ($allowed.Count -eq 0) { $allowed = $Scope }
    else { $allowed = @($Scope | Where-Object { $s = [System.IO.Path]::GetFullPath($_); ($allowed | Where-Object { $s.StartsWith([System.IO.Path]::GetFullPath($_), [System.StringComparison]::OrdinalIgnoreCase) }).Count -gt 0 }) }
  }
  if ($allowed.Count -gt 0) {
    $ok = $false
    foreach ($r in $allowed) {
      $rf = [System.IO.Path]::GetFullPath($r).TrimEnd('\')
      if ($full.Equals($rf, [System.StringComparison]::OrdinalIgnoreCase) -or $full.StartsWith($rf + '\', [System.StringComparison]::OrdinalIgnoreCase)) { $ok = $true; break }
    }
    if (-not $ok) { throw [System.UnauthorizedAccessException]::new("denied: path outside allowed roots") }
  }
  return $full
}

function Invoke-AgentLoop([string]$CfgFile) {
  Add-Type -TypeDefinition $ConPtySource -Language CSharp -ErrorAction SilentlyContinue | Out-Null
  $cfg = Get-Content -Raw -Encoding UTF8 $CfgFile | ConvertFrom-Json
  $state = @{
    shell = [bool]$cfg.shell
    roots = @($cfg.roots)
    runs  = [System.Collections.Hashtable]::Synchronized(@{})
    terms = [System.Collections.Hashtable]::Synchronized(@{})
    parts = [System.Collections.Hashtable]::Synchronized(@{})
  }
  $wsUrl = ($cfg.url.TrimEnd('/') -replace '^http', 'ws') + '/v1/internal/exec'
  $wait = 1

  while ($true) {
    $startedAt = [DateTime]::UtcNow
    $ws = [System.Net.WebSockets.ClientWebSocket]::new()
    $ws.Options.SetRequestHeader('Authorization', 'Bearer ' + $cfg.token)
    $sendLock = [System.Threading.SemaphoreSlim]::new(1, 1)

    $sendJson = {
      param($obj)
      $txt = $obj | ConvertTo-Json -Depth 12 -Compress
      $buf = [System.Text.Encoding]::UTF8.GetBytes($txt)
      $sendLock.Wait()
      try {
        if ($ws.State -eq [System.Net.WebSockets.WebSocketState]::Open) {
          $ws.SendAsync([ArraySegment[byte]]::new($buf), [System.Net.WebSockets.WebSocketMessageType]::Text, $true, [System.Threading.CancellationToken]::None).GetAwaiter().GetResult()
        }
      } finally { $sendLock.Release() }
    }

    try {
      $ws.ConnectAsync([Uri]$wsUrl, [System.Threading.CancellationToken]::None).GetAwaiter().GetResult()
      $arch = if ([Environment]::Is64BitOperatingSystem) { if ($env:PROCESSOR_ARCHITECTURE -match 'ARM') { 'arm64' } else { 'amd64' } } else { '386' }
      $envList = @()
      Get-ChildItem Env: | ForEach-Object {
        $ku = $_.Name.ToUpper()
        if ($ku -in @('IRIDIUM_SESSION','IRIDIUM_SOCKET','IRIDIUM_CONFIG','IRIDIUM_URL','IRIDIUM_TOKEN')) { return }
        if ($ku -match 'KEY|TOKEN|SECRET|PASSW|CREDENTIAL|COOKIE|AUTH|SESSION|PRIVATE' -or $ku -match '^(DEEPSEEK|ANTHROPIC|OPENAI|AWS|AZURE|GOOGLE|GH|GITHUB|NPM|HF)_') {
          $envList += "$($_.Name)=(secret kept at the executor)"
        } else {
          $envList += "$($_.Name)=$($_.Value)"
        }
      }
      & $sendJson @{
        id = 1; method = 'hello'; params = @{
          protocol = 1; program = 'ir-script 1'; os = 'windows'; arch = $arch
          home = $env:USERPROFILE; sep = '\'; scratch = (Get-StateDir)
          env = $envList; agents = @(); holds = @()
          shell = $state.shell; roots = $state.roots
          caps = @('run', 'run.ps', 'term', 'grant', 'grant.only', 'fs.write.part', 'fs.write.scope')
        }
      }

      $rxBuf = New-Object byte[] 65536
      while ($ws.State -eq [System.Net.WebSockets.WebSocketState]::Open) {
        $ms = [System.IO.MemoryStream]::new()
        do {
          $res = $ws.ReceiveAsync([ArraySegment[byte]]::new($rxBuf), [System.Threading.CancellationToken]::None).GetAwaiter().GetResult()
          if ($res.MessageType -eq [System.Net.WebSockets.WebSocketMessageType]::Close) { throw [System.IO.EndOfStreamException]::new('closed') }
          $ms.Write($rxBuf, 0, $res.Count)
        } while (-not $res.EndOfMessage)
        $frame = [System.Text.Encoding]::UTF8.GetString($ms.ToArray()) | ConvertFrom-Json
        if (-not $frame.method) { continue }
        $id = $frame.id
        $method = $frame.method
        $p = $frame.params
        try {
          $result = @{}
          switch ($method) {
            { $_ -in 'fs.stat','fs.stat.browser' } {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              if (-not (Test-Path -LiteralPath $fp)) { throw [System.IO.FileNotFoundException]::new("not found: $fp") }
              $it = Get-Item -LiteralPath $fp -Force
              $typ = if ($it.PSIsContainer) { 'dir' } else { 'file' }
              $sz = if ($it.PSIsContainer) { 0 } else { [int64]$it.Length }
              $mt = [int64]([DateTimeOffset]$it.LastWriteTimeUtc).ToUnixTimeMilliseconds()
              $result = @{ size = $sz; mtime = $mt; type = $typ }
              if ($p.head -gt 0 -and -not $it.PSIsContainer) {
                $fs = [System.IO.File]::OpenRead($fp)
                try {
                  $hb = New-Object byte[] ([Math]::Min([int]$p.head, $sz))
                  $n = $fs.Read($hb, 0, $hb.Length)
                  $sha = [System.Security.Cryptography.SHA256]::Create()
                  $result.head = ([BitConverter]::ToString($sha.ComputeHash($hb, 0, $n)) -replace '-', '').ToLower()
                } finally { $fs.Dispose() }
              }
            }
            { $_ -in 'fs.list','fs.list.browser' } {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              $entries = @()
              Get-ChildItem -LiteralPath $fp -Force -ErrorAction Stop | Sort-Object Name | ForEach-Object {
                $entries += @{
                  name = $_.Name
                  size = if ($_.PSIsContainer) { 0 } else { [int64]$_.Length }
                  mtime = [int64]([DateTimeOffset]$_.LastWriteTimeUtc).ToUnixTimeMilliseconds()
                  type = if ($_.PSIsContainer) { 'dir' } else { 'file' }
                }
              }
              $result = if ($method -eq 'fs.list.browser') { @{ entries = $entries; open = $true } } else { @{ entries = $entries } }
            }
            { $_ -in 'fs.read','fs.read.browser' } {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              $off = [Math]::Max([int64]0, [int64]$p.offset)
              $len = if ($p.length -gt 0 -and $p.length -le 4194304) { [int]$p.length } else { 4194304 }
              $fs = [System.IO.File]::OpenRead($fp)
              try {
                if ($off -gt 0) { $fs.Seek($off, [System.IO.SeekOrigin]::Begin) | Out-Null }
                $buf = New-Object byte[] $len
                $n = $fs.Read($buf, 0, $len)
                $slice = if ($n -eq $len) { $buf } else { $buf[0..($n - 1)] }
                $result = @{ data = if ($n -gt 0) { [Convert]::ToBase64String($slice) } else { '' } }
              } finally { $fs.Dispose() }
            }
            'fs.write' {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              if (-not $p.replace -and (Test-Path -LiteralPath $fp)) { throw [System.IO.IOException]::new("exists: $fp") }
              $bytes = [Convert]::FromBase64String([string]$p.data)
              if ($p.sha256) {
                $sha = [System.Security.Cryptography.SHA256]::Create()
                $got = ([BitConverter]::ToString($sha.ComputeHash($bytes)) -replace '-', '').ToLower()
                if ($got -ne $p.sha256.ToLower()) { throw [System.ArgumentException]::new('sha256 mismatch') }
              }
              New-Item -ItemType Directory -Force -Path ([System.IO.Path]::GetDirectoryName($fp)) | Out-Null
              [System.IO.File]::WriteAllBytes($fp, $bytes)
            }
            'fs.write.part' {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              $uid = [string]$p.upload
              $part = Join-Path ([System.IO.Path]::GetDirectoryName($fp)) (".ir-part-$uid")
              New-Item -ItemType Directory -Force -Path ([System.IO.Path]::GetDirectoryName($fp)) | Out-Null
              $bytes = [Convert]::FromBase64String([string]$p.data)
              $mode = if ([int64]$p.offset -eq 0) { [System.IO.FileMode]::Create } else { [System.IO.FileMode]::OpenOrCreate }
              $fs = [System.IO.File]::Open($part, $mode, [System.IO.FileAccess]::Write)
              try {
                if ([int64]$p.offset -gt 0) { $fs.Seek([int64]$p.offset, [System.IO.SeekOrigin]::Begin) | Out-Null }
                $fs.Write($bytes, 0, $bytes.Length)
              } finally { $fs.Dispose() }
              $state.parts[$uid] = $part
            }
            'fs.write.done' {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              $uid = [string]$p.upload
              $part = if ($state.parts.ContainsKey($uid)) { $state.parts[$uid] } else { Join-Path ([System.IO.Path]::GetDirectoryName($fp)) (".ir-part-$uid") }
              $state.parts.Remove($uid)
              if (-not (Test-Path -LiteralPath $part)) { throw [System.IO.FileNotFoundException]::new('part not found') }
              if ($p.sha256) {
                $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $part).Hash.ToLower()
                if ($got -ne $p.sha256.ToLower()) { Remove-Item -LiteralPath $part -Force; throw [System.ArgumentException]::new('sha256 mismatch') }
              }
              if (-not $p.replace -and (Test-Path -LiteralPath $fp)) { Remove-Item -LiteralPath $part -Force; throw [System.IO.IOException]::new("exists: $fp") }
              Move-Item -LiteralPath $part -Destination $fp -Force
            }
            'fs.write.drop' {
              $uid = [string]$p.upload
              if ($state.parts.ContainsKey($uid)) { Remove-Item -LiteralPath $state.parts[$uid] -Force -ErrorAction SilentlyContinue; $state.parts.Remove($uid) }
            }
            'fs.mkdir' {
              $fp = Resolve-UserPath $p.path $state.roots $p.scope
              New-Item -ItemType Directory -Force -Path $fp | Out-Null
            }
            'run' {
              if (-not $state.shell) { throw [System.UnauthorizedAccessException]::new('denied: shell disabled') }
              $cwd = Resolve-UserPath $p.cwd $state.roots $null
              $psi = [System.Diagnostics.ProcessStartInfo]::new()
              if ($p.shell -eq 'ps') {
                $psi.FileName = 'powershell.exe'
                $psi.Arguments = '-NoLogo -NoProfile -NonInteractive -Command ' + $p.line
              } else {
                $psi.FileName = 'cmd.exe'
                $psi.Arguments = '/c ' + $p.line
              }
              $psi.WorkingDirectory = $cwd
              $psi.RedirectStandardOutput = $true
              $psi.RedirectStandardError = $true
              $psi.UseShellExecute = $false
              $psi.CreateNoWindow = $true
              $proc = [System.Diagnostics.Process]::Start($psi)
              $rid = [string]$p.run
              $state.runs[$rid] = $proc
              [System.Threading.Tasks.Task]::Run([Action]{
                $out = $proc.StandardOutput.ReadToEnd()
                $err = $proc.StandardError.ReadToEnd()
                $proc.WaitForExit()
                $state.runs.Remove($rid)
                if ($out) { & $sendJson @{ event = 'run.out'; params = @{ run = $rid; data = $out; err = $false } } }
                if ($err) { & $sendJson @{ event = 'run.out'; params = @{ run = $rid; data = $err; err = $true } } }
                & $sendJson @{ event = 'run.exit'; params = @{ run = $rid; code = $proc.ExitCode } }
              }) | Out-Null
            }
            'run.stop' {
              $rid = [string]$p.run
              if ($state.runs.ContainsKey($rid)) { try { $state.runs[$rid].Kill() } catch {} }
            }
            'term.open' {
              if (-not $state.shell) { throw [System.UnauthorizedAccessException]::new('denied: shell disabled') }
              $tid = [string]$p.term
              $cwd = Resolve-UserPath $p.cwd $state.roots $null
              $cols = if ($p.cols -gt 0) { [int16]$p.cols } else { [int16]80 }
              $rows = if ($p.rows -gt 0) { [int16]$p.rows } else { [int16]24 }
              $cmdLine = if ($p.line) { "powershell.exe -NoLogo -Command $($p.line)" } else { 'powershell.exe -NoLogo' }
              $con = [IrConPty]::Start($cmdLine, $cwd, $cols, $rows)
              $entry = [System.Collections.Hashtable]::Synchronized(@{
                id = $tid; con = $con; params = $p; started = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()
                buf = [System.Collections.Generic.List[byte]]::new(); base = [int64]0; end = [int64]0; exit = $null
              })
              $state.terms[$tid] = $entry
              [System.Threading.Tasks.Task]::Run([Action]{
                $b = New-Object byte[] 16384
                try {
                  while ($true) {
                    $n = $con.OutputStream.Read($b, 0, $b.Length)
                    if ($n -le 0) { break }
                    $chunk = $b[0..($n - 1)]
                    $at = $entry.end
                    $entry.buf.AddRange($chunk)
                    $entry.end = $at + $n
                    if ($entry.buf.Count -gt 262144) {
                      $drop = $entry.buf.Count - 262144
                      $entry.buf.RemoveRange(0, $drop)
                      $entry.base = $entry.base + $drop
                    }
                    & $sendJson @{ event = 'term.out'; params = @{ term = $tid; at = $at; data = [Convert]::ToBase64String($chunk) } }
                  }
                } catch {}
                $rc = $con.WaitExit()
                $entry.exit = @{ term = $tid; code = $rc }
                & $sendJson @{ event = 'term.exit'; params = $entry.exit }
                $con.Dispose()
              }) | Out-Null
            }
            'term.in' {
              $tid = [string]$p.term
              if (-not $state.terms.ContainsKey($tid)) { throw [System.IO.FileNotFoundException]::new('no such term') }
              $bytes = [Convert]::FromBase64String([string]$p.data)
              $s = $state.terms[$tid].con.InputStream
              $s.Write($bytes, 0, $bytes.Length); $s.Flush()
            }
            'term.resize' {
              $tid = [string]$p.term
              if (-not $state.terms.ContainsKey($tid)) { throw [System.IO.FileNotFoundException]::new('no such term') }
              $state.terms[$tid].con.Resize([int16]$p.cols, [int16]$p.rows)
            }
            'term.close' {
              $tid = [string]$p.term
              if ($state.terms.ContainsKey($tid)) { $state.terms[$tid].con.Kill() }
            }
            'term.list' {
              $list = @()
              foreach ($e in $state.terms.Values) {
                $st = @{ term = $e.id; cols = $e.params.cols; rows = $e.params.rows; cwd = $e.params.cwd; started = $e.started; base = $e.base; end = $e.end }
                if ($e.exit) { $st.exit = $e.exit }
                $list += $st
              }
              $result = @{ terms = $list }
            }
            'term.attach' {
              $tid = [string]$p.term
              if (-not $state.terms.ContainsKey($tid)) { throw [System.IO.FileNotFoundException]::new('no such term') }
              $e = $state.terms[$tid]
              $from = [Math]::Max([int64]$p.from, [int64]$e.base)
              if ($from -lt $e.end) {
                $slice = $e.buf.GetRange([int]($from - $e.base), [int]($e.end - $from)).ToArray()
                & $sendJson @{ event = 'term.out'; params = @{ term = $tid; at = $from; data = [Convert]::ToBase64String($slice) } }
              }
              if ($e.exit) { & $sendJson @{ event = 'term.exit'; params = $e.exit } }
            }
            'grant' {
              if ($null -ne $p.shell) { $state.shell = [bool]$p.shell }
              if ($p.only) { $state.roots = @($p.roots) } elseif ($p.roots) { $state.roots = @($state.roots + $p.roots | Select-Object -Unique) }
              $cfg.shell = $state.shell; $cfg.roots = $state.roots
              $cfg | ConvertTo-Json -Depth 6 | Set-Content -Encoding UTF8 $CfgFile
              $result = @{ shell = $state.shell; roots = $state.roots }
            }
            default { throw [System.NotSupportedException]::new("unsupported: $method") }
          }
          & $sendJson @{ id = $id; result = $result }
        } catch {
          $code = 'failed'
          if ($_ -is [System.Management.Automation.ErrorRecord]) { $ex = $_.Exception } else { $ex = $_ }
          if ($ex -is [System.IO.FileNotFoundException] -or $ex -is [System.IO.DirectoryNotFoundException]) { $code = 'not_found' }
          elseif ($ex -is [System.UnauthorizedAccessException]) { $code = if ($ex.Message -like 'denied*') { 'denied' } else { 'no_permission' } }
          elseif ($ex -is [System.NotSupportedException]) { $code = 'unsupported' }
          elseif ($ex -is [System.ArgumentException]) { $code = 'bad_request' }
          elseif ($ex.Message -like 'exists*') { $code = 'exists' }
          & $sendJson @{ id = $id; error = @{ code = $code; message = $ex.Message } }
        }
      }
    } catch {
      if ($_.Exception.Message -match '401') { break }
    } finally {
      $ws.Dispose()
      $sendLock.Dispose()
    }
    if (([DateTime]::UtcNow - $startedAt).TotalSeconds -gt 60) { $wait = 1 }
    Start-Sleep -Seconds $wait
    $wait = [Math]::Min($wait * 2, 30)
  }
}

if ($Mode -eq 'run') {
  Invoke-AgentLoop $ConfigPath
  exit 0
}

$Origin = $Origin.TrimEnd('/')
if (-not $Origin -or -not $Code) {
  Write-Error "用法: powershell -c `"& ([scriptblock]::Create((irm '$Origin/connect.ps1'))) '<地址>' '<接入码>'`""
  exit 2
}

Write-Host '正在停止旧版 iridium 电脑连接进程（如有）...'
Stop-LegacyIr

$stateDir = Get-StateDir
$agentPath = Join-Path $stateDir 'connect.ps1'
Invoke-WebRequest -UseBasicParsing -Uri "$Origin/connect.ps1" -OutFile $agentPath

$baseName = ($env:COMPUTERNAME -replace '[^A-Za-z0-9_-]', '')
if ($baseName.Length -gt 12) { $baseName = $baseName.Substring(0, 12) }
if (-not $baseName) { $baseName = 'windows' }
$arch = if ([Environment]::Is64BitOperatingSystem) { if ($env:PROCESSOR_ARCHITECTURE -match 'ARM') { 'arm64' } else { 'amd64' } } else { '386' }

$reqId = $null
$chosen = $baseName
for ($i = 0; $i -lt 10; $i++) {
  $cand = if ($i -eq 0) { $baseName } else { ($baseName.Substring(0, [Math]::Min(9, $baseName.Length))) + "-$($i + 1)" }
  try {
    $resp = Invoke-RestMethod -Method Post -Uri "$Origin/v1/internal/pair" -ContentType 'application/json' -Body (@{
      name = $cand; os = 'windows'; arch = $arch; program = 'ir-script 1'; shell = $true; joinCode = $Code
    } | ConvertTo-Json)
    if ($resp.request) { $reqId = $resp.request; $chosen = $cand; break }
  } catch {
    if ($_.Exception.Response.StatusCode.value__ -eq 409) { continue }
    throw
  }
}
if (-not $reqId) { throw '配对失败' }

$token = ''
for ($i = 0; $i -lt 100; $i++) {
  $st = Invoke-RestMethod -Method Get -Uri "$Origin/v1/internal/pair/$reqId"
  if ($st.status -eq 'allowed' -and $st.token) { $token = $st.token; break }
  if ($st.status -in @('denied','expired')) { throw "配对未完成: $($st.status)" }
  Start-Sleep -Milliseconds 300
}
if (-not $token) { throw '配对超时' }

$key = Get-ShortHash $Origin
$cfgFile = Join-Path $stateDir "$key.json"
@{ url = $Origin; token = $token; name = $chosen; shell = $true; roots = @() } | ConvertTo-Json | Set-Content -Encoding UTF8 $cfgFile

$taskName = "IridiumConnect-$key"
$argStr = "-WindowStyle Hidden -NoProfile -ExecutionPolicy Bypass -File `"$agentPath`" -Mode run -ConfigPath `"$cfgFile`""
try {
  $action = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument $argStr
  $trigger = New-ScheduledTaskTrigger -AtLogOn
  Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Force | Out-Null
  Start-ScheduledTask -TaskName $taskName
  Write-Host "已通过计划任务启动并保持后台连接 ($taskName)。"
} catch {
  Start-Process -WindowStyle Hidden -FilePath 'powershell.exe' -ArgumentList $argStr
  Write-Host '已在后台启动连接。'
}
