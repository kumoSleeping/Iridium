// Package irhelp is ir's help: what ir --help prints, and its agent/remote variants. A hosted
// agent's system prompt (assemble.System, its <ir> section) says the same commands in its own
// words, with ir api help's topics from here.
package irhelp

// Help is ir --help: grouped, aligned, one command per line for terminal readability.
const Help = `ir — Iridium command line

Service:
  ir app          Open the desktop app window
  ir start        Start the background service (and window)
  ir stop         Stop and remove the background service
  ir status       Show version, service, and running state
  ir server       Set local server mode (on | link | off)
  ir serve        Run the service in this terminal

Access & Accounts:
  ir public       Configure public access (Cloudflare, URL, or listen 0.0.0.0)
  ir invite       Create an invite or device login link
  ir login        Sign this terminal in, or issue a device login link
  ir logout       Sign this terminal out
  ir master       Show or change this node's Master
  ir computer     Join, list, or leave another Iridium (Lite Bash)
  ir pair         Pair an app and save its token to a file
  ir cli          Open terminal chat (experimental)

Tools & Automation:
  ir api          Call Iridium HTTP / Satori API (see: ir api help)
  ir sh           Run a shell on a Link host or computer (ir cmd / ir ps on Windows)
  ir cp           Copy files or folders between computers (/@ir/...)
  ir run          Run a command with masked secrets
  ir icu          Control a desktop via ICU, or toggle local ICU (on | off)
  ir cu           Capture and control the local screen
  ir see          Inspect or compress images
  ir github       GitHub credential helper and gh wrapper
  ir utils        Maintenance utilities

Run 'ir <command> --help' for details on a command.
`

const agentHelp = `ir: the host's Iridium on the command line.
  ir api [METHOD] <path|satori.method> [k=v | k:=json | k==query]... [--wait]   Iridium's API as it is: ir api help
  ir sh host@<node> | <name>@<node> (or <place>) [--pin] <<'EOF' … EOF          shell on a Link host or computer (ir cmd / ir ps on Windows)
  ir cp <from>... <to>                                                          copy files or folders between computers (/@ir/...)
  ir icu [host@<node>] [--save path] <script|stdin> | ir see [options] <path…>  desktop control | inspect/save images
  ir run [--secret name,…] -- command …                                         run a command with masked secrets
`

// Agent is the compact agent-facing command summary.
func Agent() string {
	return agentHelp
}

// Remote is the agent part for a session hosted at another computer (docs/exec.md "远端的 ir"):
// its ir reaches the Iridium over HTTPS with the session's own TOKEN, as that computer's app.
func Remote() string {
	return `ir: the Iridium hosting this session, reached over HTTPS as this computer's app. A folder is this computer's.
  ir api [METHOD] <path|satori.method> [k=v | k:=json | k==query]... [--wait]   Iridium's API as it is: ir api help
  ir sh host@<node> | <name>@<node> (or <place>) [--pin] <<'EOF' … EOF          shell on a Link host or computer (ir cmd / ir ps on Windows)
  ir cp <from>... <to>                                                          copy files or folders between computers (/@ir/...)
  Not from here: ir run, the routes marked socket only, the admin commands; ask a session on the host.
`
}
