# Known issues

What Visor doesn't do yet, or can't do, and what to do about it. Found something that isn't here? [Open an issue](https://github.com/touhidurabir/visor/issues).

## Activity and AI tools

- **A change you make by hand right after an AI tool's can be labelled as the tool's.** Visor marks a change as "via Claude Code" (or Codex, OpenCode, Cursor…) when it comes within about 15 seconds of that tool changing the same process or config. If you change the same one by hand in that time, Activity may show your change with the tool's name. It always names a tool you connected yourself.

## CPU and memory

- **macOS:** when Visor can't read a process (another user's, for example), the processes it started are left out too, even ones Visor could read. A process's CPU counts its live children only, not ones that have already ended.
- **Memory counts shared pages once per process**, as `top` does, so a program that forks workers (PHP-FPM, Gunicorn) shows more than it really uses.
- **A server mounted with `hidepid`** shows "–" for processes the SSH user isn't allowed to see.
- **Workers started through Docker** (`docker run` or `docker compose` in the program's command) show the Docker client's CPU and memory, not the container's. The container's processes belong to Docker, not to supervisord, so Visor can't see them. Use `docker stats` for those.

## Configs

- **A config restored with Use sudo comes back owned by root.** On a server that uses sudo, restoring a removed config writes it as root. supervisord reads it as before. To edit it later without sudo, give it back to your user with `sudo chown`.
- **A file added with Import's file picker gets the usual permissions (`0644`),** because the window can't see the original's. A file dragged onto the window, or a copy of an existing config, keeps the original's permissions, except that Visor's copy is always readable and writable by you and never writable by the group or others.

## Doctor's fixes

- **Stopping Homebrew's supervisord can leave programs running.** macOS gives it 5 seconds to stop and then ends it, also with `brew services stop` and `brew services restart`. A program that needs longer goes on alone, and runs twice once supervisord is back. Doctor lists these under **Still running from before**. To avoid it, stop the programs in Visor first.
- **Some leftovers aren't found:** programs that change their own name (WorkerMan, for example) and commands with `%(ENV_…)s` in them.
- **After supervisord was started with `sudo brew services`,** some of its Homebrew folders belong to root. The next `brew upgrade` may ask you to remove them.
- **Doctor doesn't restart a supervisord whose configs it can't check:** when one uses `%(ENV_…)s`, only the administrator can read it, or it logs to a folder you can't look into. It says so, and leaves supervisord running.
- **"Make the folder yours" isn't offered on every Mac.** macOS 15 doesn't let you rename a folder you can't write to. Doctor tries that out first, and shows the command instead.
- **Doctor starts nothing beside a supervisord that may be the same one:** when one was started with a bare `supervisord -c supervisord.conf` and has left that folder, Visor can't tell whose it is. It stops nothing then, and shows the command to start yours.
- **supervisord that asks for a username and password** and runs as root can't be taken over by Doctor. Visor never passes that password to the administrator's script.
- **On a Mac, configs under `/etc` stay read-only.** Homebrew's are in a folder of yours.

## macOS

- macOS asks once whether Visor may show notifications. If you say no, or turn them off later in System Settings → Notifications, every notification is still kept in Visor: the bell in the sidebar and the popover show what's unread.
- Keep Visor in Applications. If you run it from the disk image or Downloads, macOS moves it to a temporary place, and Launch at login won't turn on.
- Visor isn't signed by Apple yet, so macOS asks you to allow it the first time. The steps are in the [README](../README.md#macos).

## Linux

- On Wayland (Ubuntu's and Fedora's default), the desktop decides where the popover opens, so it can't sit under the tray icon.
- Linux panels don't show text beside a tray icon, so the unread count is drawn on the icon (1–9, then 9+).
- The tray on GNOME needs the AppIndicator extension, and GNOME opens Visor's tray menu on a click: choose **Show status…** for the popover. See the [README](../README.md#linux).
- The password window says "Authentication is needed to run `/bin/sh`". That's Visor: the desktop has no better words for it yet.
- Doctor installs supervisord on Ubuntu and Debian. On Fedora and other distros it shows the commands.
- A config that is a link, or larger than 512 KB, can't be saved as the administrator.
- supervisord run by a user other than root or you (for example a `deploy` user) can't be managed in this computer's tab yet. Add it as a server instead: **Remote servers → Add a server**, host `localhost`, user `deploy`.
