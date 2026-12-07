# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

Doctor no longer only shows the commands. It can do the fix, after you click it.

### Added
- **Set up supervisord from Doctor.** On a Mac with Homebrew, one button installs supervisord, creates the folder for your programs and starts it, with no password. On Ubuntu and Debian it installs the package, and your system asks for your password.
- **Take over a supervisord that was started with sudo** (macOS). **Run it as me** stops root's copy, with time for its programs to stop, and starts yours. **Keep it as the administrator** adds one line to `supervisord.conf` so that only you get access, and can put it back.
- **Let Visor in on Linux** without logging out: one line in `supervisord.conf`, undone by itself if supervisord doesn't start with it.
- **Save configs only the administrator can write** (Linux). `/etc/supervisor/conf.d` stays protected, and your system asks for a password each time you save, add, import, remove or restore.
- **Fix a server from its report:** turn on Use sudo, start supervisord, or create the config folder. Visor asks first and names the server.
- **Programs still running from before.** When supervisord was killed, its programs can go on without it and run twice beside the new ones. Doctor lists them and can stop them.
- **Why it failed, in plain words:** what happened, why, and what to do, with the full output behind it. A mistake in a config opens that file.

### Changed
- Visor now edits `supervisord.conf` and asks for an administrator, but only when you click a fix that says so. AI tools can do neither.
- Doctor checks your configs with supervisord's own parser before it starts or restarts supervisord, and never stops one when it can't tell whether it would start again.

### Fixed
- Doctor's command for a config folder that isn't yours could change the owner of everything in `/etc` when the configs were beside `supervisord.conf`. It now names the config files, and shows no command where that isn't safe.
- Doctor suggested opening the socket to every user in the `staff` group on a Mac. It now gives it to you alone.
- Doctor could start a second supervisord when the first one's socket file was gone.

## [1.1.0] - 2026-12-07

Visor no longer needs supervisord on your own computer: you can use it with remote servers alone.

### Added
- **Remote servers only.** When supervisord isn't answering on this computer, first launch offers **Connect to a server…**. Visor then opens on Remote servers, and this computer reads "Not set up", with no error icon, issue or notification. It comes back by itself once its supervisord answers.
- **Connect to a Server…** in the File menu (macOS) and in the tray icon's menu.
- Doctor and the popover list your saved servers while this computer's supervisord isn't answering.

### Fixed
- From a server's tab, Settings' Connection card and the popover's **Open Doctor** showed that server instead of this computer.
- Remote servers cut off short server names in a small window.

## [1.0.0] - 2026-11-27

The first release: a menu-bar and tray app for supervisord on macOS and Linux.

### Processes and logs
- A dashboard of every config and its processes: state, uptime, PID, and why a failing one fails, with the matching `supervisorctl` command in each menu.
- Start, stop, restart or signal a process, a group or a whole config file, from the window or the menu-bar popover.
- Live stdout and stderr logs: follow, pause, search, mark error levels and save. Rotation is handled.
- CPU and memory for each process, counting the children it starts, sampled every 10 seconds, with a chart of the last hour.

### Configs
- Add a program from a form, a template (Laravel queue worker, Horizon, scheduler, Node app, script), by hand, by copying a config, or by importing files.
- Every save is checked first, shown as a diff, backed up and applied on its own, as `supervisorctl update` would. One click restores a backup.
- *What this config does* explains every program and every line in plain English.
- Visor never edits `supervisord.conf` itself.

### Knowing when something breaks
- Issues and notifications for a fatal start, an unexpected exit or a crash loop. The tray icon shows the worst state at a glance.
- Activity records what changed and who changed it: Visor, someone outside Visor, or an AI tool.
- Doctor checks the install, the config, the socket and its permissions, and shows the fix. It never runs `sudo` for you.

### Remote servers
- Manage supervisord on Linux servers over SSH, each in its own tab, with your keys, agent and `~/.ssh/config`. Nothing is installed on the server.
- A report shows what the SSH user can and can't do. Use sudo is optional, per server. Production servers ask before anything disruptive, and Read only servers change nothing.

### AI tools through MCP
- An MCP server on `127.0.0.1`, behind a token, with 26 tools for status, logs, issues, CPU and memory, configs and control.
- Access per machine (Off, Read, Control or Change configs), and Visor can ask you before each change. See [docs/MCP.md](docs/MCP.md).

What Visor doesn't do yet: [docs/known-issues.md](docs/known-issues.md).

[1.1.0]: https://github.com/touhidurabir/visor/releases/tag/v1.1.0
[1.0.0]: https://github.com/touhidurabir/visor/releases/tag/v1.0.0
