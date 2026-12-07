# Security

## Reporting a problem

Please don't open a public issue for a security problem. Report it privately through GitHub: on the repository's **Security** tab, choose **Report a vulnerability**. No GitHub account? Email abircse06@gmail.com instead.

Include what you found, how to reproduce it, and which Visor version you used.

### What happens next

- You'll get an answer within a week, saying whether it's a security problem and what comes next.
- The fix is worked on in private. Expect a fixed release, or a plan with a date, within 90 days.
- When the fixed release is out, a GitHub security advisory describes the problem, with a CVE when it needs one. You're credited in it, unless you'd rather not be.
- Please keep the problem private until that advisory is published.

### Supported versions

Only the latest release gets security fixes, so update to the newest version before you report.

### What isn't a security problem

- Anything that needs someone to already run code as your user, or to have your password, key or MCP token. Visor runs with your permissions and can't protect you from yourself.
- What supervisord itself allows to anyone who can reach its socket or port. That's supervisord's own security, set in `supervisord.conf`.
- What an AI tool does with access you gave it through MCP, within that machine's access level.

## What Visor can reach

Visor runs as your user, with your permissions. It changes something on your computer as you, or as the administrator, only when you click it and after showing you what it will do.

- **supervisord:** Visor connects to the socket or port named in your `supervisord.conf`. Like `supervisorctl`, it can start, stop and restart processes and read their logs.
- **Config files:** Visor reads `supervisord.conf` and writes the program files in its `[include]` folder, after showing you the change and keeping a backup. It changes `supervisord.conf` only for a fix you click in Doctor: one `chown=` line that gives the socket to you, with a backup.
- **Commands it runs as you,** from a button in Doctor: `brew install supervisor`, `brew services start supervisor`, or `supervisord -c <your config>`. The window sends only which fix you clicked and a hash of what it showed, never a command. If anything changed since, nothing runs.
- **The administrator:** see below.
- **Its own state:** issues, history, activity, notifications, settings, saved servers and backups of every config it changed or removed. They're kept in `~/Library/Application Support/Visor` on macOS, or `~/.config/Visor` on Linux.
- **Secrets:** a supervisord password, server passwords, key passphrases, sudo passwords and the MCP token go in the macOS Keychain or your Linux keyring (service `dev.getvisor.visor`), never in a file. `servers.json` holds no secrets.
- **Launch at login:** only when you turn it on. On macOS that's `~/Library/LaunchAgents/dev.getvisor.visor.plist`; on Linux, `~/.config/autostart/dev.getvisor.visor.desktop`.

### The administrator

Some fixes need an administrator of your computer. macOS or your Linux desktop asks for the password in its own window. Visor never sees it and never keeps the permission: each action asks again.

- **What runs** is one of a few fixed shell scripts in [`internal/admin`](internal/admin), with checked values. They use only the system's own programs.
  - macOS: stop root's supervisord and remove Homebrew's service file for it, or ask it to restart. The scripts write no other file.
  - Linux: install the `supervisor` package, start its service, change `supervisord.conf`, or change the config files you saved.
- **Where:** a script changes files only where every folder on the way belongs to root and nobody else can write to it, and never through a link.
- **AI tools** can't start a fix, and can't raise a password window by saving a config.
- **Visor's own window** can start a fix: that's what its buttons do. A fix runs only exactly as it was shown, so a program that isn't Visor's window can't slip in another command. Still, read what Doctor says before you type a password, and close a password window you didn't ask for.
- **A supervisord that stays root's runs its programs as root.** When you let yourself in to one, any program you run could use it to act as the administrator. Doctor says so, and on a Mac it recommends running supervisord as yourself.

### Remote servers

- Visor connects only to the servers you add, over SSH, as the user you choose. It uses your keys, your SSH agent and `~/.ssh/config`.
- **Host keys:** a new server's key fingerprint is shown for you to check before you trust it. Visor keeps trusted keys in its own list, reads `~/.ssh/known_hosts` but never changes it, and refuses a key that has changed.
- **Nothing is installed on the server.** For the length of a connection, Visor runs a small Python helper there, through the SSH session, to read and write files.
- **What the helper can do** on a server: pass on supervisord's socket, read and change files as the user it runs as, start supervisord's service, and create one folder. As root it creates that folder only where no other user can write on the way. It runs no command that Visor sends: it picks the service itself, `supervisor` or `supervisord`.
- **sudo** runs on a server only when you turn on **Use sudo** for it. It's asked once per connection, and a refused password is never retried on its own, so it can't lock the account.
- Config backups stay on your computer. **Read only** servers change nothing, and **Production** servers ask before anything disruptive.

### The MCP server

- It's off until you turn it on. Then it listens on `127.0.0.1` only, never on your network.
- Every request needs the token. Requests with an `Origin` header (web pages) are refused, and calls are rate-limited.
- AI tools can do only what each machine's access level allows. Servers start at Off.
- Environment values in configs are hidden unless you allow them. Whatever an AI tool reads (logs, configs) goes to that tool's AI provider.
- Details: [docs/MCP.md](docs/MCP.md#security-and-privacy).

### Network

Visor talks to supervisord, to the servers you add (SSH), and to AI tools on this computer when MCP is on. It has no account, no analytics and no telemetry.
