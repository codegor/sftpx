# sftpx: SFTP for Claude Code

**Edit on your laptop. Run on your server. Never think about copying files again.**

sftpx compares, uploads, downloads and auto-syncs a project folder with a server folder over ssh.
It is one small Go program for Windows and Linux. It has background sync on file events, conflict
and delete guards, a server folder picker, a dashboard and a tray icon. It is built for Claude Code
agents: `wait`, `--json`, stable exit codes.

```bash
sftpx init --host myserver --remote-path /var/www/my-project
sftpx up        # first upload
sftpx start     # from now on every saved file is on the server in about 2 seconds
```

- **One file, no install.** [Download](#install) one 8 MB file and run it. Nothing is installed on the server.
- **Your ssh, your keys.** sftpx runs the `ssh` you already use. It never sees or asks for a password.
- **It tells you what it will do.** `-n` shows the plan. Deletes are counted and guarded. A file
  that changed on the server is never overwritten silently.
- **It works without an editor.** It does not need VS Code to be open, so terminal tools and AI
  agents can use it.

## Contents

- [Problems it solves](#problems-it-solves)
- [What it can do](#what-it-can-do)
- [Requirements](#requirements)
- [Install](#install)
- [How to use it](#how-to-use-it)
- [Use with Claude Code](#use-with-claude-code)
- [Commands](#commands)
- [Config](#config)
- [Safety rules](#safety-rules)
- [Questions](#questions)
- [Build](#build)
- [Status](#status)

## Problems it solves

**"My code runs only on the server, but I edit it on my laptop."**
The laptop has no PHP, Node, Python or Docker; the server has all of it. Run `sftpx start` once.
Every file you save is on the server about 2 seconds later, and you run the tests there.

**"The VS Code SFTP extension syncs only while VS Code is open."**
sftpx is a separate program. It keeps syncing when the editor is closed, when you edit with
another editor, and when a script or an AI agent changes the files.

**"My AI agent edited 30 files and ran the tests before the upload was finished."**
`sftpx wait` blocks until every pending change is on the server, then returns exit code 0.
The agent runs `sftpx wait && ssh myserver 'run the tests'` and never tests old code.

**"A full sync of a big folder takes minutes, file by file."**
sftpx sends one tar stream over one ssh connection, not one request per file. When the target
folder is empty it does not even build a file list first; it starts the stream at once.

**"Somebody changed a file on the server and my upload destroyed it."**
sftpx remembers what it sent. When a file changed on the server since the last sync, it stops
that file, reports a conflict, and waits for your decision: `up -f` (local wins) or `down -f`
(server wins).

**"I deleted a folder by mistake and the sync deleted it on the server too."**
More than 20 deletes in one batch are held. A Yes/No box asks you first. No answer means no delete.

**"The upload fails and I do not know why. It was a file owned by root."**
Before a transfer, sftpx checks which server paths you cannot write. It lists them with the owner
and a command that fixes it. It never runs `sudo`.

**"I want to look quickly at the server and take one folder."**
`sftpx browse` opens a keyboard picker on the server folder. Move with the arrows, press `d`, and
the folder is downloaded.

**"I have five projects. Which of them are syncing right now?"**
`sftpx ps` shows all projects in one table. `sftpx ui` shows them in a browser page with Start and
Stop buttons. `sftpx tray` puts one icon near the clock (Windows) or in the menu bar (macOS).

**"Auto-sync stopped working and nothing told me."**
sftpx tests the file events every 10 minutes with a probe file. When the events fail, it restarts
the watcher, and if that does not help it switches to scanning (or stops, as you configure). Each
switch goes to the log, to `status`, to the terminal and to a Windows notification.

## What it can do

### Compare

- `sftpx ls` lists every file with its status: same, only local, only remote, local newer,
  remote newer.
- `sftpx diff` shows only the files that differ. Its exit code tells a script the answer:
  `0` same, `1` differs.
- `sftpx ls --remote` shows the server tree with size, time, owner and a mark on paths that you
  cannot write.

### Manual sync

- `sftpx up` uploads and `sftpx down` downloads new and changed files, for the whole project or
  for the paths you name.
- Two modes, chosen automatically: **stream mode** when the target is missing or empty (no file
  list, the fastest way), **compare mode** otherwise (only the differences).
- `-n` is a dry run. `--delete` also removes files that exist only on the target. `-f` overwrites
  a newer file on the target. `--all` sends every file again. `-y` answers the question in advance.
- A failed run is safe to repeat: files that arrived are not sent twice.

### Auto sync

- `sftpx start` runs the watcher in the background; `sftpx watch` runs it in the terminal.
- It reacts to file system events (no scanning by default), collects changes into batches, and
  waits until a file is fully written before it sends it.
- One ssh connection stays open for all batches and reconnects by itself.
- It uploads only. It never downloads and never changes your local files.
- `sftpx status` and `sftpx log` show what it does.

### Look at the server

- `sftpx browse` is an interactive picker: arrows or `j`/`k`, Enter to open, type to filter,
  `d` to download a folder. It never goes above the configured server folder.
- `sftpx browse <path> --plain` and `--json` list one level for scripts and agents.

### Many projects

- `sftpx ps` shows every project with its state, mode, server and open conflicts.
- `sftpx ui` opens a live dashboard on `127.0.0.1` with Start and Stop buttons, the last log
  lines and the open conflicts. A random token in the address protects it from other local pages.
- `sftpx tray` (Windows and macOS) shows one icon for all projects, with Start and Stop in its menu.
  `sftpx tray --install` starts it with Windows; on macOS it writes a LaunchAgent (see [macOS](#macos)).

### Made for scripts and agents

- Every command that reports something has `--json`.
- Exit codes are stable: `0` ok, `1` a connection or transfer problem, `2` wrong usage or config.
- Nothing asks a question when there is no terminal. A dangerous action then needs `-y`.
- Piped output has no colours and no progress lines.
- `sftpx init --claude` writes a skill file that teaches Claude Code these rules.

## Requirements

- **Laptop:** Windows or Linux with an `ssh` client. On Windows, sftpx uses the `ssh.exe` of Git
  for Windows first, then Windows OpenSSH. macOS: see [macOS](#macos) below.
- **Server:** Linux with `ssh`, GNU `tar` and `find`. Nothing is installed on the server. A Mac
  cannot be the server (its `find` and `tar` are not the GNU ones).
- The host must work with plain `ssh <host>`; see [Set up the ssh host](#set-up-the-ssh-host).

### Set up the ssh host

sftpx does not have its own connection settings. It uses a normal ssh host, set up in the standard
ssh config file, the same one that `ssh`, `scp` and `git` use:

- Linux and macOS: `~/.ssh/config`
- Windows: `C:\Users\<you>\.ssh\config`

Add the server there once, with the user, the port, the key and the real address:

```
Host myserver
    HostName 203.0.113.10
    User deploy
    Port 22
    IdentityFile ~/.ssh/id_ed25519
```

Then check it. This must log you in without a password question:

```bash
ssh myserver
```

After that, the config of sftpx needs only the name: `"host": "myserver"`. Everything else comes
from the ssh config, so a jump host (`ProxyJump`), a second key or any other ssh option works too.

- Use a key, not a password. sftpx runs ssh without a terminal, so ssh cannot ask you for a
  password. A key with a passphrase works when an ssh agent holds it.
- Connect once by hand first, so that the server's host key is accepted and saved.
- The keys `user`, `port` and `identityFile` in `.sftpx/config.json` exist only for a project
  that must differ from your ssh config. Normally leave them out.

### macOS

There is an experimental build for macOS: `sftpx-macos-arm64` (Apple chips) and
`sftpx-macos-amd64` (Intel); see [Install](#install). It compiles and passes the static checks, but **it has never been
run on a Mac**, so treat it as untested.

What to expect there:

- `init`, `ls`, `diff`, `up`, `down`, `watch`, `start`, `stop`, `wait`, `log`, `ps` and `ui` use
  only portable code and should work.
- `browse` works only as `--plain` and `--json`; the interactive picker is built for Linux and
  Windows.
- `sftpx tray` shows a menu-bar icon (built without a Mac, never run, experimental: the Objective-C
  calls are made without cgo through purego and have not been tried on a real desktop).
- `sftpx tray --install` writes `~/Library/LaunchAgents/com.sftpx.tray.plist` (only when you ask); `--uninstall`
  removes it. Nothing else is written, and no program is started by these two commands.
- macOS may hide the icon when the menu bar is full.
- Notifications: the tray icon shows one for the result of a menu action (for example a start that
  failed). The first one may need an OK for "Script Editor" in System Settings > Notifications. The
  background watch itself sends no notifications on macOS; its mode switches, conflicts and stops are
  in `sftpx log` and `sftpx status`.
- "Open log" asks once for permission to control Terminal (Automation).
- A build from source (`scripts/build.sh`) also makes the self-check binary in `dist/macos/`: `sftpx.tray.test-<arch>`; run it with
  `./sftpx.tray.test-arm64 -test.v -test.run Darwin`. Running it is optional. There are no end-to-end tests
  for the Mac tray yet, so no e2e binary is built.
- The file is not signed. macOS may block it at the first start; allow it with
  `xattr -d com.apple.quarantine sftpx && chmod +x sftpx`.

## Install

sftpx is one file. Download it, put it in a folder on your `PATH`, and run it. There is no installer
and nothing to install on the server.

| System | File |
| --- | --- |
| Windows (64-bit) | [sftpx-windows-amd64.exe](https://github.com/codegor/sftpx/releases/latest/download/sftpx-windows-amd64.exe) |
| Linux (64-bit) | [sftpx-linux-amd64](https://github.com/codegor/sftpx/releases/latest/download/sftpx-linux-amd64) |
| macOS, Apple chips (experimental) | [sftpx-macos-arm64](https://github.com/codegor/sftpx/releases/latest/download/sftpx-macos-arm64) |
| macOS, Intel (experimental) | [sftpx-macos-amd64](https://github.com/codegor/sftpx/releases/latest/download/sftpx-macos-amd64) |

All files and their checksums (`SHA256SUMS.txt`) are on the
[latest release](https://github.com/codegor/sftpx/releases/latest) page.

### Windows

1. Download `sftpx-windows-amd64.exe` and rename it to `sftpx.exe`.
2. Move it to a folder of your choice, for example `C:\Tools`.
3. Add that folder to `PATH`: Start → "Edit environment variables for your account" → `Path` → New.
   Open a new terminal.

The file is not signed, so Windows SmartScreen may warn at the first start: choose
"More info" → "Run anyway".

Git Bash, without changing `PATH`:

```bash
echo "alias sftpx=/c/Tools/sftpx.exe" >> ~/.bashrc
```

### Linux

```bash
curl -L -o sftpx https://github.com/codegor/sftpx/releases/latest/download/sftpx-linux-amd64
chmod +x sftpx
sudo mv sftpx /usr/local/bin/
```

### macOS (experimental, see [macOS](#macos))

```bash
curl -L -o sftpx https://github.com/codegor/sftpx/releases/latest/download/sftpx-macos-arm64
chmod +x sftpx && xattr -d com.apple.quarantine sftpx 2>/dev/null
sudo mv sftpx /usr/local/bin/
```

On an Intel Mac use `sftpx-macos-amd64`.

### Check it

```bash
sftpx -v
```

### Build it yourself

With Go 1.26:

```bash
git clone https://github.com/codegor/sftpx && cd sftpx
go build -o sftpx ./cmd/sftpx
```

## How to use it

### 1. Connect a folder to a server folder

```bash
cd my-project
sftpx init --host myserver --remote-path /var/www/my-project
```

This writes `.sftpx/config.json` and a `.sftpx/.gitignore`, so git never sees the folder. If the
project has a `.vscode/sftp.json`, plain `sftpx init` takes the host, the path and the ignore list
from it.

> **Git Bash:** it rewrites an argument that starts with `/` into a Windows path. For `init`,
> write `MSYS_NO_PATHCONV=1 sftpx init ...` or start the path with `//`. sftpx refuses a rewritten
> path and tells you this.

### 2. Look before you send

```bash
sftpx diff       # what differs
sftpx up -n      # the upload plan; nothing is changed
```

### 3. Send or get files

```bash
sftpx up                  # upload new and changed files
sftpx up src/ -y          # only one folder, no question
sftpx up --delete -n      # show what a mirror upload would delete
sftpx down .env           # take one file from the server
```

### 4. Switch on auto sync

```bash
sftpx start      # background; returns when the watcher really runs
sftpx status     # running or stopped, mode, conflicts
sftpx log -f     # follow what it sends
sftpx stop
```

### 5. Solve a conflict

```bash
sftpx diff config/app.php
sftpx up -f config/app.php      # my local file wins
sftpx down -f config/app.php    # the server file wins
```

### 6. Take a folder from the server

```bash
sftpx browse
```

Move to the folder, press `d`, read the plan, answer `y`.

### 7. See all projects

```bash
sftpx ps
sftpx ui
sftpx tray
```

## Use with Claude Code

```bash
sftpx init --claude
```

This writes `.claude/skills/sftpx/SKILL.md`. Claude Code then knows the rules:

- After edits, run `sftpx wait` before any command on the server.
- Read results with `--json` and the exit code, not from the screen text.
- Never expect a question; pass `-y` for an action that changes many files.

A typical agent step:

```bash
sftpx wait --timeout 120 && ssh myserver 'cd /var/www/my-project && make test'
```

`sftpx wait` exit codes: `0` everything is on the server; `1` a conflict, a timeout or a lost
connection (the JSON field `reason` says which). When no watcher runs, `wait` does one `up` itself.

## Commands

| Command | What it does |
| --- | --- |
| `init [--host H] [--remote-path P] [--claude]` | write `.sftpx/config.json` for this folder |
| `ls [--remote] [--json] [path...]` | list every file with its status |
| `diff [--json] [path...]` | show only the files that differ |
| `status [--json]` | show this project's config and state |
| `up [-n] [-y] [-f] [--all] [--delete] [--json] [path...]` | upload new and changed files |
| `down [-n] [-y] [-f] [--all] [--delete] [--json] [path...]` | download new and changed files |
| `browse [path] [--json] [--plain]` | pick server folders on screen, or list one level |
| `watch` | auto-sync in the foreground; Ctrl+C stops it |
| `start [name]` | start auto-sync in the background |
| `stop [name] \| --all` | stop auto-sync |
| `log [name] [-n N] [-f \| --no-follow]` | show the auto-sync log |
| `wait [--timeout SEC] [--json]` | block until pending local changes are on the server |
| `ps [--json] [--prune]` | all known projects in one table |
| `ui [--no-open]` | live dashboard of all projects |
| `tray [--install \| --uninstall \| --no-restart]` | tray icon for all projects (Windows and macOS) |
| `version` | show the version (also `-v`, `--version`) |

`sftpx <command> --help` shows the usage, the flags and an example.

## Config

`.sftpx/config.json`, written by `sftpx init` with all defaults visible:

```json
{
  "host": "myserver",
  "remotePath": "/var/www/my-project",
  "ignore": ["node_modules/", "*.log"],
  "mtimeToleranceSec": 2,
  "fileMode": "644",
  "dirMode": "755",
  "watch": {
    "mode": "events",
    "fallback": "poll",
    "create": true,
    "update": true,
    "delete": true,
    "deleteMax": 20,
    "quietMs": 2000,
    "maxWaitMs": 10000,
    "pollMs": 500,
    "probeMin": 10
  }
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `host` | required | Host name or an alias from `~/.ssh/config` |
| `remotePath` | required | Project folder on the server (absolute path) |
| `name` | folder name | Project name in `ps`, `ui` and `start <name>` |
| `user`, `port`, `identityFile` | ssh config | Only when they differ from your ssh config |
| `sshPath` | automatic | Full path of the `ssh` program to use |
| `ignore` | `[]` | Paths that are never listed, compared or sent |
| `mtimeToleranceSec` | 2 | Two times closer than this are "the same" |
| `fileMode`, `dirMode` | `644`, `755` | Permissions of NEW server files and folders |
| `watch.mode` | `events` | `events` or `poll` |
| `watch.fallback` | `poll` | What to do when events fail: `poll` or `stop` |
| `watch.create`, `watch.update`, `watch.delete` | `true` | Switch each kind of change on or off |
| `watch.deleteMax` | 20 | More deletes than this in one batch need a Yes/No answer |
| `watch.quietMs` | 2000 | Send a batch after this long with no new change |
| `watch.maxWaitMs` | 10000 | Send a batch at the latest this long after its first change |
| `watch.pollMs` | 500 | Scan interval in `poll` mode |
| `watch.probeMin` | 10 | Minutes between event health checks |

Ignore patterns: `dir/` is a folder, `*` and `?` are wildcards inside one level, `**` goes across
levels. `.sftpx/` and `.git/` are always ignored. `.gitignore` is not read.

## Safety rules

- **The local folder is the master.** Auto sync only uploads.
- **No silent overwrite.** A file that is newer on the target is skipped unless you pass `-f`.
- **Conflicts stop one file, not the project.** The other files keep syncing.
- **Deletes are guarded.** Manual sync deletes only with `--delete`. Auto sync holds more than
  `deleteMax` deletes for a Yes/No answer.
- **Permissions are kept.** An existing server file keeps its mode and owner. New files get `644`,
  folders `755`, and files that start with `#!` get `755`.
- **No `sudo`, ever.** A path you cannot write is reported with its owner and a fix command.
- **Never above the server folder.** No command reads or writes outside `remotePath`.
- **One watcher per project.** A lock stops a second one.

## Questions

**Does it need anything on the server?** No. Only `ssh`, GNU `tar` and `find`, which a Linux
server has.

**Does it use the SFTP protocol?** No. It runs your `ssh` and streams `tar`, which is much faster
for many small files. The name comes from the tool it replaces.

**Does it read `.gitignore`?** No. Only the `ignore` list in the config, so what is sent is
always visible in one place.

**Can one project sync to two servers?** Not yet. One server per project.

**Where does it keep its state?** In `.sftpx/` inside the project (config, manifest, conflicts,
log) and in `~/.sftpx/projects` (the list of projects).

**What happens when the connection drops?** The watcher reconnects and sends what is pending.
`sftpx status` shows the state.

## Build

The build runs in a Go 1.26 container: `sh scripts/build.sh` checks the format, runs `go vet` and
the tests, and writes `dist/linux/sftpx`, `dist/windows/sftpx.exe` and the Mac files in `dist/macos/`.

## Status

Version 0.1.0. Tested against one Linux server so far. The tray icon and the Windows
notifications have not been checked on a real desktop yet. The macOS tray was never run: it was built
without a Mac. The full specification is
[SPEC.md](SPEC.md).

## License

Copyright (C) 2026 Egor.

sftpx is free software under the [GNU General Public License, version 3](LICENSE). Anyone,
a person or a business, may use it for any purpose. If you give a changed version to other people,
you must give them its source code under the same license. The program comes with no warranty.
The macOS tray uses github.com/ebitengine/purego (Apache-2.0).
