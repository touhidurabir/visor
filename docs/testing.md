# Testing Visor

Visor has four layers of tests. The first three run in CI; the last is a
checklist for the parts only a real macOS session can show.

How to start each kind of local run (dev, the sandbox, the packaged app, a
`.dmg`) is in [scripts.md](scripts.md).

## Go tests

```sh
go test ./...          # everything; integration tests start their own temp supervisord
go test -short ./...   # skips the integration tests
go test -race ./...    # what CI runs
```

Integration tests need `supervisord` on the `PATH` (`brew install supervisor`)
and skip themselves without it.

### Remote servers

The SSH side runs against an SSH server inside the Go tests
(`internal/remote/remotetest`): password and key logins, host keys, socket
forwarding, the Python bridge with a stand-in `sudo` (checked to run once per
connection), reconnects. They need `python3` and `supervisord`.

Opt-in live checks against a real server, by its alias in `~/.ssh/config`
(the Ubuntu test VM is `visor-ubuntu`):

```sh
VISOR_SSH_TEST=visor-ubuntu go test -run TestLiveSSH -v ./internal/remote/          # read only: lists processes, reads configs
VISOR_SSH_TEST=visor-ubuntu VISOR_SSH_SUDO=1 go test -run TestLiveSSH -v ./internal/remote/   # the same through sudo (NOPASSWD, or VISOR_SSH_SUDO_PASSWORD)
VISOR_SSH_TEST=visor-ubuntu VISOR_SSH_SUDO=1 go test -run TestLiveServerTab -v ./internal/app/  # opens it as a tab; VISOR_SSH_RESTART=<process> also restarts one
VISOR_SSH_TEST=visor-ubuntu VISOR_SSH_SUDO=1 VISOR_SSH_TEST_WRITE=1 go test -run 'TestLiveSSH|TestLiveServerTab' -v ./internal/remote/ ./internal/app/  # test machines only: writes a file in a temp folder (owner and mode kept through sudo), and adds, edits and removes visor-live-test.conf in the include folder
VISOR_SSH_TEST=visor-ubuntu VISOR_SSH_SUDO=1 VISOR_SSH_ACTIVITY=1 go test -run TestLiveActivity -v ./internal/app/  # test machines only: restarts things and edits a config there
```

Only `TestLiveSSH` is read only. Run the others on a test machine, never on
a server people depend on.

## Frontend unit tests

```sh
npm --prefix frontend run typecheck
npm --prefix frontend test
```

## End-to-end UI tests

Playwright drives the real frontend in WebKit (the engine closest to the
macOS WebView) through the Wails server-mode build, against a throwaway
supervisord with the 12 sample processes of `scripts/sandbox.sh`.

```sh
wails3 task test:e2e                                  # build, install WebKit, run everything
wails3 task test:e2e -- tests/issues.spec.ts          # one spec
wails3 task test:e2e -- --headed --debug              # watch it run
DEBUG_SERVER=1 wails3 task test:e2e                   # also show Visor's own log (always saved in e2e/visor-server.log)
```

The task builds the frontend, builds `bin/visor-e2e` with `-tags server`, and
runs Playwright. The sandbox lives in `/tmp/visor-e2e` (set with
`VISOR_SANDBOX_DIR`, which must look like `/tmp/visor-<name>`), so the dev
sandbox in `/tmp/visor-sandbox` is left alone. Visor's state goes to
`/tmp/visor-e2e/state`, and the server build keeps saved passwords in memory:
a test run never touches your real supervisord, `~/Library/Application
Support/Visor` or the Keychain. The sandbox is removed when the run ends,
including after a failure or Ctrl-C, and a sandbox left by a run that was killed outright is replaced at the next start. The binary refuses to start unless `VISOR_CONFIG` and `VISOR_STATE_DIR` are set.

The shared Visor runs with `VISOR_PLATFORM=linux` (only the server build reads it), so the UI words things as on Linux: Ctrl+N, "Show in file manager", "keyring", "tray". Specs take those words from `WORDS` in `e2e/tests/helpers.ts`; `platform.spec.ts` also starts a Visor with `VISOR_PLATFORM=darwin` on the same sandbox and checks the macOS words.

What it covers (`e2e/tests`):

- `dashboard.spec.ts`: connection to supervisord 4.x, the config files, the health strip and Show them, failing rows first, the search shortcut and filter, and the shutdown toast's Open Doctor (its own Visor on port 8776).
- `process-actions.spec.ts`: start and stop from a process menu; Stop all asks first and Cancel changes nothing.
- `config-detail.spec.ts`: Overview flags a missing command and opens on Only problems when there are any, Logs follows the chosen process, the header, History renders.
- `issues.spec.ts`: the FATAL issue appears, filters and counts, resolving, search.
- `issues-manage.spec.ts`: the summary line and tabs, kind and date filters, bulk resolve, and deleting one or many resolved issues (each with Cancel leaving things unchanged); works on `flaky`'s issues only.
- `platform.spec.ts`: the OS-dependent words on both platforms (shortcut hints and keys, the file-manager button, the tray count switch, the password store, launch at login, the macOS-only notification row), the macOS ones on its own Visor on port 8780.
- `settings.spec.ts`: config fixed by `VISOR_CONFIG`, the order of the cards and the label-left rows, polling interval and a notification toggle persist across a reload.
- `navigation.spec.ts`: sidebar links, unknown routes, no console errors.
- `config-editor.spec.ts`, `add-new.spec.ts`, `apply-changes.spec.ts`: editing with diff and backup, adding a config by form or by hand (the fix list and save bar), copying an existing config, applying changes made on disk, removing and restoring.
- `supervisord-log.spec.ts`: the supervisord log tab, its level filters, search and Follow.
- `menus.spec.ts`: process action menus, keyboard use, copying a command.
- `notifications.spec.ts`, `tray.spec.ts`: the bell and its unread count, the menu-bar popover (Needs attention, two-line rows with word buttons, copies folded into a "×N" row whose Restart restarts every copy, the footer and its Apply changes) and its Watch bells, a failing copy under Needs attention (its own Visor and supervisord on port 8779), and the popover with supervisord down, whose Open Doctor takes the main window to Doctor (its own Visor on port 8778).
- `theme.spec.ts`: System, Light and Dark (the switch is only in Settings), in the window and the popover.
- `connection.spec.ts`: a saved password shows as saved, can be changed and removed; with supervisord down, the dashboard and sidebar say so plainly (its own Visor on port 8777).
- `doctor.spec.ts`: first launch, Start supervisord (it really starts one), a config supervisord refuses, no config, Doctor opening when the first connection fails. It runs its own Visors on ports 8771–8775 with fresh state.
- `guided-mac.spec.ts`, `guided-admin.spec.ts`, `guided-linux.spec.ts`, `guided-servers.spec.ts`: Doctor's fixes and a server report's, on their own Visors (ports 8790–8811). Homebrew, the administrator and a server's `sudo` and `systemctl` are stand-ins that only the server build and the test SSH server know (`VISOR_TEST_*`): no test can reach the real ones or raise a password window. The supervisord they start is real, in the sandbox. `VISOR_SHOTS=<folder>` keeps pictures of each screen.

Assertions poll (`expect(...).toHaveText`, `toPass`), never sleep, because
the sample processes change state on their own (`flaky` dies every 20 s).

On failure Playwright keeps a trace: `npx --prefix e2e playwright show-trace e2e/test-results/<test>/trace.zip`.

## Manual native checklist

Server mode has no tray, popover, Dock or native dialogs, so check these by
hand on a Mac before a release, with `wails3 task dev`, or the packaged app
(`scripts/sign-check.sh adhoc` then `open`) where an item says so:

- [ ] App icon (packaged app): the Pulse icon (ring and mint pulse) in the Dock, Finder and the app switcher, not the Wails logo.
- [ ] Menu-bar icon: the ring and pulse, with no badge when all is well, a hollow badge for a warning and a filled badge for an error, as processes change (stop one, break a command, let one go FATAL). It reads in a light and a dark menu bar.
- [ ] Clicking the icon opens the popover; clicking elsewhere closes it; it opens over another Space and over a full-screen app.
- [ ] In the popover, failing processes are first, under Needs attention; each row has its name over its state and time, and only the buttons that apply. `mailer-worker ×2` unfolds to its two copies, and its Restart restarts both. Each config's bell is filled (watching) or crossed out (quiet); switching it there shows the same on the dashboard, and the header's bell opens the notifications in the main window. The footer fits on one row in the 360 px popover.
- [ ] Popover with supervisord down (shut it down from the dashboard): it says supervisord isn't running, and Open Doctor brings the main window forward on Doctor.
- [ ] Remote servers only: quit Visor, run it with a fresh state dir and a config that doesn't exist (`VISOR_STATE_DIR=/tmp/visor-sandbox/state-remote VISOR_CONFIG=/tmp/visor-sandbox/gone.conf wails3 dev -config ./build/config.yml`). Check each item:
  - Doctor shows "Only using remote servers?" without scrolling. Before clicking it, File → Connect to a Server… and the menu-bar icon's Connect to a Server… both leave Doctor for Remote servers (use a fresh state dir for each).
  - The menu-bar icon has no error badge, and a relaunch opens on Remote servers with nothing connected.
  - With a server saved, the popover lists it; Connect brings the main window forward on Remote servers and connects there (an unknown host key asks in that window). Set up opens Doctor.
  - Launch at login (packaged app): only the icon appears, and nothing is connected.
  - Start a supervisord on that config and relaunch: This Mac is on again and Visor opens on the dashboard.
- [ ] Right-click menu: Open Visor, Connect to a Server…, Preferences…, Launch at login, Quit. Launch at login is greyed out in `wails3 task dev` (no app bundle) and works in a packaged build; its check mark matches Settings → General.
- [ ] Closing the main window hides it and the Dock icon; Visor stays in the menu bar; Open Visor brings both back.
- [ ] Menu bar (at the top of the screen while the main window is in front): Visor, File, Edit, View, Supervisor, Window, Help. Check each item:
  - Preferences… (Cmd+,), Doctor, New Config… (Cmd+N), Dashboard (Cmd+1) and Issues (Cmd+2) open their pages.
  - Find (Cmd+F) focuses the dashboard search.
  - Reload Config (Cmd+R) checks for config changes once, never reloads the page; choose it from Issues and the dashboard opens and checks.
  - Restart All… asks first.
  - Close Window (Cmd+W) hides the window.
  - Copy and Paste work in the config editor.
  - Visor Help and Report an Issue open the browser, not the app window.
  - There is no "Reload" or "Learn More" anywhere.
- [ ] Cmd+Q quits and leaves the sandbox supervisord running.
- [ ] Launch at login (packaged app): with it on, log out and in: only the menu-bar icon appears, no window and no Dock icon; Open Visor from the icon shows the window and the Dock icon.
- [ ] One Visor at a time (packaged app): with Visor running, open it again (`open -n` the same .app): no second menu-bar icon, the window comes forward. Turn launch at login on, then switch Visor off and on in System Settings → General → Login Items: still one Visor.
- [ ] Doctor, Start supervisord: shut the sandbox's supervisord down from the dashboard, relaunch, click Start supervisord: it starts and every step turns green. Break the config (add `[program:broken]` with no command to a sandbox .ini), shut down, Start supervisord again: "supervisord didn't start" with its error and log; remove the broken lines.
- [ ] Notifications: a banner's title starts with 🔴 (error: can't start, crash loop, supervisord not responding), 🟠 (warning: exited) or 🔵 (info), with no subtitle line, and its body is one sentence starting with the config file. Banners from one config stack together in Notification Centre. They stay until closed (Persistent); the bell's list shows the same severity icon before each title.
- [ ] Doctor, first launch: quit Visor, run it with a fresh state dir (`VISOR_STATE_DIR=/tmp/visor-sandbox/state-fresh`); the window opens on Doctor with no sidebar, the lens animates once, "Open dashboard" opens the app and a relaunch with the same state dir goes straight to the dashboard. In the packaged app, "Open Visor when I log in" is on and turns launch at login on.
- [ ] Doctor, Choose…: give it a saved path to a missing file, so it never auto-detects this Mac's supervisord: `mkdir -p /tmp/visor-sandbox/state-doc && printf '{"onboarded":true,"configPath":"/tmp/visor-sandbox/missing.conf"}' > /tmp/visor-sandbox/state-doc/settings.json`, then `VISOR_STATE_DIR=/tmp/visor-sandbox/state-doc wails3 dev -config ./build/config.yml` (no `VISOR_CONFIG`). Doctor says "Where is your config?"; Choose… shows the file dialog; picking a file that isn't a supervisord config says why it's refused; picking `/tmp/visor-sandbox/supervisord.conf` turns every step green.
- [ ] Reveal in Finder and Open in editor open the right file or folder.
- [ ] Import files (Add new → Import files): Choose files… opens the macOS file panel and takes several files at once; dragging two `.ini`/`.conf` files from the Finder onto any Visor page outlines the window and opens Import files with them as cards (the UI tests only simulate the drop). Dropping on the menu-bar popover does nothing.
- [ ] Logs tab: Save… shows the save dialog and writes the file.
- [ ] Settings: Choose… shows the file dialog. `task dev` sets `VISOR_CONFIG`, which disables Choose…, so run `scripts/sandbox.sh up && VISOR_STATE_DIR=/tmp/visor-sandbox/state wails3 dev -config ./build/config.yml` instead and choose `/tmp/visor-sandbox/supervisord.conf` (a saved path wins over auto-detection).
- [ ] Saving a username and password asks the Keychain once; remove the test entry with `security delete-generic-password -s dev.getvisor.visor -a <config path>`.
- [ ] Appearance: with the Mac set to Light, choose Dark in Settings → General (the sidebar no longer has the switch); the title bar, traffic-light area, scroll bars and the tray popover frame turn dark with the page; choose Light with the Mac on Dark; choose System and flip the Mac's appearance (System Settings → Appearance) while Visor is open: the window and popover follow. Quit and relaunch: the saved choice is already applied (the native part is the cgo `[NSApp setAppearance:]` in `internal/app/appearance_darwin.go`, which server mode can't show).
- [ ] Notifications. These work only in the packaged app: `wails3 task dev` and `go build` binaries have no bundle identifier, so Visor logs `visor: notifications are off: notifications require a valid bundle identifier` and Settings → Notifications says "Not available in this build" (the app still runs). To check them:
  1. `wails3 package` (builds `bin/visor.app`).
  2. `VISOR_SANDBOX_DIR=/tmp/visor-notify scripts/sandbox.sh up`
  3. `VISOR_CONFIG=/tmp/visor-notify/supervisord.conf VISOR_STATE_DIR=/tmp/visor-notify/state ./bin/visor.app/Contents/MacOS/visor`
  4. The first launch asks to allow notifications: click Allow. The terminal logs `visor: notification permission: allowed=true`.
  5. Within a few seconds `mailer-digest can't start` appears; `flaky exited unexpectedly` follows when flaky dies (about every 20 s, at most one a minute per process and kind). The Issues page shows the bell on each notified issue (`"notified":true` in `/tmp/visor-notify/state/issues.jsonl`).
  6. Click a notification: the main window comes to the front on Issues.
  7. Settings → Notifications shows "Allowed"; Send a test notification shows one. Turn Visor off in System Settings → Notifications: the page says so when you come back to it.
  8. Turn off "A process can't start" (or turn Watch off for mailer-digest's config), Resolve its issue and Start it again from Visor: it goes FATAL again with no notification. supervisord not responding notifies even when no config is watched.
  9. Quit Visor, then `VISOR_SANDBOX_DIR=/tmp/visor-notify scripts/sandbox.sh down`. macOS asks only once; change the answer later in System Settings → Notifications → Visor.

### Doctor's fixes on a Mac

On a spare Mac, a spare account or a VM, never against a supervisord you need:

- [ ] Without supervisord, with Homebrew: **Set up supervisord** shows the output as it comes and ends on "Your Mac is ready". After logging out and in, supervisord runs.
- [ ] Cancel during the download: no `brew` process is left (`pgrep -fl brew`), and Set up works again.
- [ ] Quit Visor during the install: it asks, and **Keep working** leaves it running.
- [ ] Without Homebrew: **Open Homebrew's page** opens the browser. After installing it, coming back to Visor offers the setup by itself.
- [ ] On an Intel Mac: the warning shows. Without Apple's developer tools, **Get Apple's tools** opens Apple's installer.
- [ ] With Wi-Fi off: the card says that Homebrew couldn't download it.

### Fixes that need an administrator

`scripts/root-trial.sh` makes a supervisord that runs as root, with its own folder and service name, and removes it again. It never touches your real one. Build Visor first (`wails3 build`).

1. `scripts/root-trial.sh by-hand`, then `scripts/root-trial.sh open`. Doctor says "supervisord won't let Visor in", names `other-user` as a program that won't start afterwards, and has no **Keep it as the administrator…**.
   - [ ] **Run it as me**, then Cancel in macOS's window: "Nothing was changed", and `status` still shows root's.
   - [ ] Try again with a wrong password three times: "Nothing was changed", and the password wasn't accepted.
   - [ ] Try again with the right one (and once with Touch ID, where the Mac has it). The window says "Visor wants to stop the supervisord that runs as the administrator." After about 10 seconds supervisord runs as you, and `status` shows one supervisord and one copy of `slow.sh`.
2. Quit Visor. `scripts/root-trial.sh down`, then `service`, then `open`. The recommended fix isn't offered, because the service isn't Homebrew's. **Change it and restart** is.
   - [ ] Cancel: `/tmp/visor-root-trial/supervisord.conf` is as it was.
   - [ ] With the password: Visor connects. `status` still shows root's supervisord, and the socket belongs to you.
   - [ ] **See what changed** and **Put it back**: no password, and Doctor says "won't let Visor in" again.
3. [ ] From an account that isn't an administrator: the window asks for an administrator's name and password.
4. `scripts/root-trial.sh down` ends with "Gone: no process, no service file, no folder."

Note the exact words of macOS's window and of any error: the numbers Visor reads (`-128`, `-60005` to `-60007`) come from Apple's headers.

## Manual remote-server checklist

On a Mac and on Linux, against the Ubuntu VM (state-changing steps), and read
only against a real server:

- [ ] Add a server with a password, Test: the host-key prompt shows the fingerprint; Trust; the report is all green; Connect opens its tab.
- [ ] Remote servers (sidebar, above Doctor): the list shows each server's status (Connected, Reconnecting…, Can't connect, Not open) and the at-once limit. The + beside the tabs lists only saved servers that aren't open; with none it points to Remote servers.
- [ ] A wrong password, a key without its passphrase, a host that doesn't answer: Test and Connect both say why in the form, and Connect opens no tab (the server is saved). Fix the field, Connect again: the tab opens. A saved server that can't connect, opened from + or Remote servers, opens its form with the report.
- [ ] Connect without saving: the tab works; Remote servers shows it as Not saved; closing the tab forgets it (nothing in `servers.json` or the Keychain). Save… on it keeps it.
- [ ] Editing an open server and clicking Reconnect (or Save on one that can't connect) reconnects its tab with the new details.
- [ ] A crash (if one happens) leaves `crash.log` in the state folder.
- [ ] A server with a key with a passphrase, and one with the key only in the agent (`ssh-add --apple-use-keychain` on a Mac).
- [ ] A Host alias from `~/.ssh/config` with ProxyJump.
- [ ] sudo with a password: the VM's `/var/log/auth.log` has one `sudo` line per connection, not per poll. A wrong sudo password: the report says so, and auth.log shows one try only.
- [ ] Socket owned by root without Use sudo: the report shows the owner and mode and the group fix.
- [ ] Tabs: switching keeps each tab's page; Ctrl+Tab; ⌘W closes a server's tab and not this computer's; Visor restarts with only this computer's tab.
- [ ] Production: Restart asks, naming the server; Read only: no actions anywhere (dashboard, config page, popover).
- [ ] The popover with a server open: the header says "This Mac and 1 server", this computer and the server are folding rows, all folded; a notification from a server names it and opens its tab.
- [ ] Turn the VM's network off: the tab says Reconnecting…, an issue says it can't reach the server, and it all clears when the network is back.
- [ ] Activity: `sudo supervisorctl restart x`, a config edit and `sudo systemctl restart supervisor` on the VM each show and notify; muting a kind on one server stops it there only.
- [ ] The real server (read only): connect, processes, logs, Download a copy; a program like `php` in the explanation reads as found. Don't edit its configs.
- [ ] A test server (the VM): edit and save a config, Add new, Remove and Restore; with Use sudo off and the folder not writable, the banner names the user and links to the report, whose Configs writable row has the fix. Read only: no config change anywhere. Production: the save preview names the server.

## MCP server

Go: `internal/mcp` (the tools, access levels, asking, rate limits, the token
and Origin checks, through the SDK's in-memory client) and `internal/app`
(`TestMCPTarget*` on a real supervisord, `TestMcp*` over real HTTP with the
SDK's client, including a saved server's tab opened over the test SSH
server). e2e: `mcp.spec.ts` (the page, real calls with `mcpCall`, a wrong
token, Regenerate, Read refusing a change, Deny and Allow, Activity's "via")
and the MCP step in `servers.spec.ts`. The e2e Visor listens for MCP on
127.0.0.1:8768 (`VISOR_MCP_PORT`, set by `e2e/scripts/serve.sh`).

### Manual MCP checklist

With the ad-hoc build against the sandbox (`scripts/sign-check.sh adhoc`,
then `open`):

- [ ] MCP server (sidebar): Off; Enable shows Running and a dot in the sidebar. Another app on the port: "Port in use" with the fix; a new port works.
- [ ] Add to Claude Code shows the command first; then `claude mcp list` shows visor connected. In a Claude Code session, "what's failing in supervisord?" calls get_status and list_issues; Recent calls shows them.
- [ ] Codex (if installed): the config.toml lines, then `codex mcp list`.
- [ ] Turn on Ask for this computer, ask the agent to restart a process: Visor comes forward with the prompt (and a notification when allowed). Deny: the agent says it was declined. Allow for 10 minutes: the next restart doesn't ask. Activity shows "via Claude Code".
- [ ] read_config on a file with environment= shows «hidden»; saving that text is refused; with "Let AI read environment values" on, the values show.
- [ ] A test server (the VM) at Control: a restart from the agent shows in its Activity as via Claude Code. A production-tagged server always asks. Off: the agent can't see it.
- [ ] Regenerate: the agent's next call fails until the new command is added.
- [ ] Quit Visor while a prompt waits: the agent gets "declined".

## CPU and memory

Go: `internal/usage` (the stat parser on a fake `/proc`, trees, the hour's
history, and the local sampler against real `sh` children on macOS and
Linux), `TestBridgeUsage` in `internal/remote` (the bridge's M frame on a
fake `/proc` through `VISOR_BRIDGE_PROC`), `TestUsage*` and
`TestMCPTargetUsage` in `internal/app` (a real supervisord, the sampler sped
up through `usageEvery`). `TestLiveSSH` also measures a server's processes.
e2e: `usage.spec.ts` (the dashboard's Usage column, the Resources card,
`get_resource_usage`).

### Manual CPU and memory checklist

- [ ] Dashboard, wide window: each running process shows "CPU · memory" with a sparkline; a narrow window drops the sparkline; a stopped one shows "–". The tooltip names the children.
- [ ] A busy process (`sh -c 'while :; do :; done'` in a sandbox config) reads about 100 %, as Activity Monitor or `top` shows it.
- [ ] Config page → Overview: the Resources card's rows and charts; after a restart the chart shows a gap and CPU starts again.
- [ ] A server tab (the VM): figures appear within 10 s and match `top` there for the same process tree.
- [ ] Claude Code: "which process uses the most memory?" calls get_resource_usage.

## Manual Linux checklist

Check these on Ubuntu 24.04 (GNOME, Wayland) and Fedora 40+ (KDE Plasma)
before a release. `scripts/linux-check.sh build` then `open` gives an
installed copy (the AppImage) against the sandbox; the items marked **.deb**
or **.rpm** need the package installed (`sudo apt install ./bin/visor.deb`,
`sudo dnf install ./bin/visor.rpm`), which is a real install.

- [ ] AppArmor (Ubuntu): the AppImage's first run stops before the window, prints the profile and the two `sudo` commands, saves them in `~/.config/Visor/apparmor-fix.txt` (the sandbox run: `/tmp/visor-linuxcheck/state/apparmor-fix.txt`) and shows a notification. After running them, it opens. The **.deb** opens straight away (`aa-status | grep dev.getvisor.visor`).
- [ ] The tray icon's menu: Show status…, Open Visor, Connect to a Server… (opens Remote servers), Preferences…, Notifications, Launch at login, Quit.
- [ ] Window: no in-window menu bar. The title bar follows Settings → Appearance; with System, switching the desktop between light and dark switches Visor live. The dock or task bar shows Visor's icon (**.deb**/**.rpm**: also in the app grid as Visor).
- [ ] Shortcuts: Ctrl+, Ctrl+N Ctrl+1 Ctrl+2 open their pages; Ctrl+F focuses the dashboard search and a log's search; Ctrl+R checks for config changes; Ctrl+W hides the window; Ctrl+Q quits; Ctrl+C copies selected log text. The hints say Ctrl, not ⌘.
- [ ] Tray icon: the coloured ring with the pulse; a badge with the unread count (9+ past nine) in red, orange or blue; a dot for a warning or an error with nothing unread; grey with no pulse before it connects. "Show the unread count on the tray icon" off: no number. The tooltip says Visor.
- [ ] Tray menu: Show status…, Open Visor, Preferences…, Notifications (N) with the same N as the bell, Launch at login, Quit. GNOME: a click opens this menu. KDE: a left click opens the popover.
- [ ] Popover: Show status… opens it and stays open when you click elsewhere; Esc, its close button or Show status… again close it. On Wayland it opens where the desktop puts it.
- [ ] Notifications: banners show Visor's name and icon (**.deb**/**.rpm**; a dev build shows dev.getvisor.visor), with the 🔴/🟠/🔵 title and a one-sentence body; a body with `&&` or `<…>` reads right. Clicking one opens Visor on Issues. Settings → Notifications says Allowed.
- [ ] Launch at login: on from the tray or Settings writes `~/.config/autostart/dev.getvisor.visor.desktop` (Exec is the AppImage file or `/usr/bin/visor`, with `--login`); log out and in: Visor starts in the tray only (no window); Open Visor shows the window at full size, also in an "Ubuntu on Xorg" session. An AppImage in `/tmp` can't turn it on and Doctor warns.
- [ ] One Visor: start the installed copy again: no second tray icon, the window comes forward. With `--login`: nothing comes forward.
- [ ] Files: Show in file manager opens Nautilus or Dolphin with the file selected; Open in file manager opens the folder; Open log in editor opens the default text editor and Visor doesn't wait for it to close.
- [ ] Import files: Choose files… opens the GTK file chooser and takes several files (shift+click); dragging files from Nautilus or Dolphin onto any Visor page opens Import files with them, and the page never turns into the file's text.
- [ ] Keyring: saving a password in Settings → Connection says "Saved in your keyring" (GNOME Keyring, KWallet); remove it again. With the keyring locked or absent, saving says no keyring is running and the connection still works until you quit.
- [ ] Doctor sets up the distro's supervisord (**.deb** on Ubuntu, and once with the AppImage; a test machine, since it installs the package):
  - without it (`sudo apt purge supervisor`), **Set up supervisord** raises the password window once, shows `apt`'s output, and ends on "Your computer is ready". `sudo -u nobody supervisorctl status` is still refused;
  - closing the window and a wrong password both say "Nothing was changed". While `sudo apt-get upgrade` waits at its question, it says which program is installing;
  - stopped (`sudo systemctl stop supervisor`), **Start supervisord** starts it. Without the `chown=` line, **Change it and restart** adds it, and **Put it back** takes it out;
  - with a mistake in a config, Doctor names the file and nothing is started;
  - saving, adding, importing two files, removing and restoring a config in `/etc/supervisor/conf.d` each raise one window. After closing it, the edits are still in the editor.
- [ ] Doctor with a socket that is open to a group (`chmod=0770`, `chown=root:supervisor`): it changes nothing and shows how to join the group.
- [ ] GNOME without the AppIndicator extension (Fedora before installing it): Doctor warns that there is no tray, with the `dnf` command.

### A Fedora test machine

Doctor shows Fedora's install commands and doesn't run them, because nothing was tried there yet. To get a machine to try it on:

1. Download Fedora Workstation (x86_64) from <https://fedoraproject.org/workstation/download> and check it with the `CHECKSUM` file on that page.
2. In UTM: **+** → **Virtualize** → **Linux**, choose the ISO, 4 GB of memory, 2 cores and a 25 GB disk. Network: **Shared Network**. Install it, remove the ISO and restart.
3. In the VM: `sudo dnf install -y openssh-server && sudo systemctl enable --now sshd`, then `ip -4 addr` for its address.
4. On your computer: `ssh-copy-id <user>@<address>`, and an entry `visor-fedora` in `~/.ssh/config`.
5. Take a snapshot (UTM: shut down, then clone the VM), so every trial starts from a machine without supervisord.

What to find out there before Doctor may install on Fedora:

- `sudo dnf install -y supervisor`, then `rpm -ql supervisor`, the unit's name (`systemctl cat supervisord`), and the `chown`/`chmod` lines in `/etc/supervisord.conf`.
- Does supervisord start with `chown=<user>` in `/etc/supervisord.conf`? `ls -lZ /run/supervisor/supervisor.sock /etc/supervisord.conf` before and after.
- The scripts' own tests: `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o admin.test ./internal/admin`, copy `admin.test` over and run it as a normal user.
- A save of a file in `/etc/supervisord.d`: does it keep its SELinux label (`ls -Z`)? `sudo ausearch -m avc -ts recent` must be empty.
