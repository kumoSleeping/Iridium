# Shared with older Lite Bash connections that can only run a command.
def unregister_service(config, check_only=False, legacy=False):
    import os
    import plistlib
    import re
    import subprocess
    import sys
    from pathlib import Path

    cfg = Path(config)
    if not re.fullmatch(r'[0-9a-f]{12}\.json', cfg.name) or cfg.parent.name != 'iridium-connect':
        raise ValueError('unknown Lite Bash registration')
    key = cfg.stem
    agent = cfg.with_name('agent.py')

    def run(*args):
        subprocess.run(args, check=True, timeout=5, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    def present(path):
        try:
            path.lstat()
        except FileNotFoundError:
            return False
        return True

    if sys.platform == 'darwin':
        label = 'ltd.kumo.iridium-connect.' + key
        plist = Path.home() / 'Library/LaunchAgents' / (label + '.plist')
        if not present(plist):
            return True
        if check_only:
            return False
        if plist.is_symlink():
            raise ValueError('unexpected launch agent link')
        with plist.open('rb') as f:
            job = plistlib.load(f)
        if job.get('Label') != label or job.get('ProgramArguments', [])[1:] != [str(agent), 'run', str(cfg)]:
            raise ValueError('different launch agent')
        # Unloading the running job here would kill the connection before its reply.
        target = 'gui/%d/%s' % (os.getuid(), label)
        run('launchctl', 'disable', target)
        # Older launch agents use unconditional KeepAlive. Wait for the
        # connector to exit after revocation, without holding its pipes.
        pid = os.getppid() if legacy else os.getpid()
        subprocess.Popen(['/bin/sh', '-c', '''
            n=0
            while kill -0 "$1" 2>/dev/null; do
                n=$((n+1))
                [ "$n" -lt 30 ] || exit 0
                sleep 1
            done
            [ -e "$2" ] || exec /bin/launchctl bootout "$3"
        ''', 'unload', str(pid), str(plist), target], start_new_session=True,
                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        plist.unlink()
        if present(plist):
            raise RuntimeError('launch agent still registered')
    elif sys.platform.startswith('linux'):
        unit = Path.home() / '.config/systemd/user' / ('iridium-connect-' + key + '.service')
        link = unit.parent / 'default.target.wants' / unit.name
        if not present(unit) and not present(link):
            return True
        if check_only:
            return False
        if unit.is_symlink() or not any(line.startswith('ExecStart=') and line.endswith(' %s run %s' % (agent, cfg))
                                        for line in unit.read_text().splitlines()):
            raise ValueError('different systemd service')
        if present(link) and (not link.is_symlink() or link.resolve() != unit.resolve()):
            raise ValueError('different systemd link')
        run('systemctl', '--user', 'disable', unit.name)
        if present(link):
            raise RuntimeError('service still enabled')
        unit.unlink()
        run('systemctl', '--user', 'daemon-reload')
        if present(unit) or present(link):
            raise RuntimeError('service still registered')
    else:
        raise RuntimeError('unsupported system')
