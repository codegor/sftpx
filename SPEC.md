# sftpx: folder sync over ssh

Status: the agreed specification of version 0.1.

## 1. Purpose

`sftpx` compares, uploads, downloads and auto-syncs a project folder with a folder on a
server over ssh. It replaces the VS Code "SFTP" extension for people who work in a terminal.

The local folder is the master. Auto-sync only uploads. Server changes reach the local
folder only when the user runs `down`.

## 2. Form and platform

- One Go program in one file: `sftpx.exe` on Windows, `sftpx` on Linux.
- Names: the file and the command are always `sftpx`. The display name is
  "SFTP for Claude Code". It is text only: the first line of `--help`, the README title, the
  title of toasts and of the Yes/No window, the tray icon tooltip, and the description inside
  the `.exe` file. The icon shows "SFTP". Nothing is ever installed under the name `sftp`.
- Client needs: `ssh` on the PC. Nothing else.
- Server needs: `bash`, `tar`, GNU `find`, GNU `stat`. No SFTP service, no agent install.
- The ssh connection must work without a password (key or ssh agent).
- Install on Windows: copy `sftpx.exe` to `C:\Users\<user>\bin` (already on `PATH`).
- `sftpx version` prints the version and the build date.

## 3. Files

In each synced project:

```
project/
└── .sftpx/
    ├── .gitignore     one line: *
    ├── config.json    the config (local to this machine, never committed)
    ├── manifest       last synced state: path, size, mtime
    ├── conflicts      open conflicts
    ├── log            auto-sync log
    ├── probe          health-check file, exists only for a moment
    └── lock/          one watch per folder; holds the pid
```

In the user's home folder:

```
~/.sftpx/
└── projects           the list of known projects: name, path
```

The repository of the tool:

```
sftp/
├── SPEC.md
├── README.md
├── go.mod
├── cmd/sftpx/         main package
├── internal/          config, scan, compare, transport, watch, ui
└── tests/             end-to-end test scripts (fake remote)
```

## 4. Config

`sftpx` reads `.sftpx/config.json` in the current folder or in the nearest folder above it.
If there is no such file, it reads `.vscode/sftp.json` (the same keys).
`start` and `stop` without a name look only in the current folder.

`sftpx init` writes this file, with all defaults visible:

```json
{
  "host": "srv",
  "remotePath": "/var/www/project",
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
|---|---|---|
| `host` | required | Host name or an alias from `~/.ssh/config` |
| `remotePath` | required | Project folder on the server |
| `name` | folder name | Project name in `ps`, `ui` and `start <name>` |
| `user` / `username` | ssh config | ssh user |
| `port` | ssh config | ssh port |
| `identityFile` / `privateKeyPath` | ssh config | Key file |
| `sshPath` | automatic | Full path of the `ssh` program to use |
| `ignore` | `[]` | Paths that are never listed, compared or sent |
| `mtimeToleranceSec` | 2 | Two times closer than this are "the same" |
| `fileMode`, `dirMode` | `644`, `755` | Permissions of NEW server files and folders |
| `watch.mode` | `events` | `events` or `poll` |
| `watch.fallback` | `poll` | What to do when events fail: `poll` or `stop` |
| `watch.create`, `watch.update`, `watch.delete` | all `true` | Switch each kind of change on or off |
| `watch.deleteMax` | 20 | More deletes than this in one batch need a Yes/No answer |
| `watch.quietMs` | 2000 | Send a batch after this long with no new change |
| `watch.maxWaitMs` | 10000 | Send a batch at the latest this long after its first change |
| `watch.pollMs` | 500 | Scan interval in `poll` mode |
| `watch.probeMin` | 10 | Minutes between event health checks |

Ignore patterns: `dir/` = a folder, `*` and `?` = wildcards inside one level, `**` = across
levels. `.sftpx/` and `.git/` are always ignored. `.gitignore` is not read.

`init` takes `host` and `remotePath` from `.vscode/sftp.json` when that file exists. It also
writes `.sftpx/.gitignore` and adds the project to `~/.sftpx/projects`.

A config error names the file, the key and the problem, and exits with code 2.

## 5. Commands

| Command | What it does |
|---|---|
| `sftpx` | Same as `sftpx browse` |
| `sftpx init` | Write `.sftpx/config.json` and `.sftpx/.gitignore` |
| `sftpx init --claude` | Also write the Claude Code skill (section 16) |
| `sftpx wait` | Block until all pending local changes are on the server (section 16) |
| `sftpx ls [path...]` | Every file with its status |
| `sftpx ls --remote [path...]` | The server tree, folders first |
| `sftpx diff [path...]` | Only the files that differ; a summary line at the end |
| `sftpx up [path...]` | Upload new and changed files |
| `sftpx down [path...]` | Download new and changed files |
| `sftpx browse` | Picker for server folders and files (section 9) |
| `sftpx watch` | Auto-sync in the foreground; Ctrl+C stops it |
| `sftpx start [name]` | Start auto-sync in the background |
| `sftpx stop [name]`, `sftpx stop --all` | Stop auto-sync |
| `sftpx log` | Live log of the auto-sync; Ctrl+C closes the log, the sync continues |
| `sftpx status` | This project: config, remote, ssh path, mode, pid, conflicts, last log lines |
| `sftpx ps` | All known projects in one table |
| `sftpx ui` | Live dashboard of all projects (section 10) |
| `sftpx version` | Version and build date |

File statuses: only local, only remote, local newer, remote newer, size differs, same,
ignored, skipped (symlink).

A path can be one or more folders or files. No path = the whole project. A path outside the
project is an error.

Options for `up` and `down`:

| Option | Meaning |
|---|---|
| `-n` | Dry run: show the plan, send nothing |
| `-y` | Do not ask `y/N` |
| `-f` | Overwrite files that are newer on the other side; also resolves a conflict |
| `--all` | Stream mode: take everything, compare nothing, overwrite |
| `--delete` | Also delete files that exist only on the target side |

Without `-f`, files that are newer on the other side are listed as "skipped" and not sent.

Exit codes: 0 = success, 1 = a transfer or connection failed, 2 = wrong usage or config.
`diff` exits 0 when all is the same and 1 when files differ, 2 on an error.

Every command has `--help` with one example. `ls`, `diff`, `status`, `ps` and `wait` accept
`--json`.

## 6. Transport

- `sftpx` starts the system `ssh` program. Search order on Windows: Git's
  `<Git>\usr\bin\ssh.exe`, then Windows OpenSSH, then an error that tells the user what to
  install. `sshPath` overrides the search. `status` shows the path in use, because Git's ssh
  and Windows ssh use different key agents.
- Files travel as ONE tar stream per transfer over ONE ssh call. The server packs and
  unpacks with its own `tar`. The local side writes and reads the tar stream inside the Go
  program, so no local `tar` is needed and progress is counted in bytes.
- Never one ssh connection per file.
- The server file list comes from ONE `find` for the whole tree: path, type, size, mtime,
  owner, and whether the ssh user can write it.
- In `watch` mode, one `ssh` process stays open for the whole run. Batches after the first
  pay no connection setup. If the process ends, `sftpx` opens a new one and logs it.
- The transport is an interface in the code. A second transport that uses a Go ssh library
  (no system `ssh`) is a later feature (section 14).
- `SFTPX_FAKE_REMOTE=1`: each remote command runs locally with `bash -c`, and `remotePath`
  is a local folder. All tests use this; they need no server.

## 7. Manual sync: `up` and `down`

The user must always see the state.

1. **Choose the mode.**
   - Target side missing or empty → **stream mode**: the transfer starts at once, with no
     listing. Progress shows files and bytes so far, without a percent. `ignore` applies.
   - Otherwise → **compare mode**: list both sides, send only the differences.
   - `--all` forces stream mode onto a target that has files. The question warns that newer
     files on the target will be overwritten.
2. **Show the plan** as a table, then ask `y/N` (unless `-y`). The plan lists files to send,
   files skipped as newer on the other side, files to delete (`--delete`), and files that
   the ssh user cannot write: `not writable: config/app.php (owner root, you are alex)`.
3. **Start line:** `starting: upload 3 file(s), 293.0 KB  (local -> srv:/var/www/project)`.
   For a download the route is `srv:/var/www/project -> local`.
4. **Progress line**, updated by bytes, also inside one big file:
   `uploading [ 99%] 2/3  293.0 KB / 293.0 KB  ↑ big.bin`.
   When the output is not a terminal (a pipe or a file), print one plain line per finished file.
5. **End line:** `done: upload 3 file(s), 293.0 KB in 2 s`.
6. Nothing differs: `done: nothing to up, all files are the same`.
7. After a good transfer, write the synced state to `.sftpx/manifest`.
8. A failed transfer says which files arrived and which did not, and exits with code 1.

## 8. Permissions

Windows has no Linux permission bits, so:

- A file that already exists on the server keeps its permissions and its owner. `sftpx`
  reads them before the upload and restores them after it, in the same ssh call.
- A new file gets `fileMode`, a new folder `dirMode`.
- A new file that starts with `#!` gets `755`.
- On download, permissions are ignored on Windows and kept on a Linux client.
- Permissions are never compared. A file that differs only in its mode is "same".
- `sftpx` never runs `sudo`.

Permission problems are reported twice:

- Before the transfer, in the plan (section 7, step 2). A folder that the ssh user cannot
  write is reported for each new file that would go into it.
- During the transfer, one line per file:
  `! PERMISSION config/app.php  owner root:root  fix: ssh srv "sudo chown alex config/app.php"`.
  The other files of the transfer still go. In auto mode this also shows one toast and
  appears in `status`.

`status` and `browse` mark paths that the ssh user cannot write.

## 9. Browse

`sftpx browse` (or `sftpx` alone) opens a picker inside the terminal. It shows `remotePath`
and below, never above it.

```
srv:/var/www/project                      type to filter, Enter = open, Space = select
  ▸ app/            214 files   1.2 MB   same
  ▸ config/          18 files    40 KB   differs (3)
> ▸ storage/logs/     9 files   8.1 MB   only remote
  ▸ vendor/        4120 files    38 MB   ignored
    .env                        1.1 KB   remote newer

  d = download selected   u = upload   c = compare   q = quit
```

- One server `find` loads the whole tree, so moving and filtering need no further request.
- Each row shows its state against the local copy.
- Typing filters across all levels.
- `d`, `u` and `c` run the same code as `down`, `up` and `diff`, with the same plan and question.

## 10. Auto sync

### 10.1 Start and stop

```
cd C:\work\myproject
sftpx start
  started: myproject -> srv:/var/www/myproject   mode events   pid 8412
  12 old differences are not sent; see: sftpx diff

sftpx stop
  stopped: myproject (pid 8412)
```

- `start` launches a detached background process. Closing the terminal does not stop it.
- A second `start` prints `already running (pid 8412)`. `stop` with nothing running prints
  `not running`. Both exit with code 0.
- `sftpx start <name>` and `sftpx stop <name>` work from any folder, with a name from `ps`.
- One watch per folder: the lock folder `.sftpx/lock` holds the pid. A lock whose process no
  longer exists is removed at the next `start`.
- `stop` asks the process to end, waits up to 5 s, then kills it, and removes the lock.
- `start` and `stop` never touch another project.
- A reboot or logoff ends all watches. Until the tray icon exists (section 14), the user
  starts them again; `ps` shows what is stopped.
- At start: write the manifest from the files that are already the same, print a summary of
  the old differences, and say that watch sends only NEW changes.

### 10.2 All projects

`init` and `start` add the project to `~/.sftpx/projects`.

```
sftpx ps
  PROJECT       STATE     MODE     REMOTE                    LAST SYNC   ISSUES
  myproject     running   events   srv:/var/www/myproject    12 s ago    -
  shop          running   poll !   srv:/var/www/shop         3 min ago   1 conflict
  blog          stopped   -        srv:~/work/blog           yesterday   -
```

`sftpx ui` shows the same table live in the terminal. Keys: arrows to move, `s` = start or
stop the selected project, `l` = its log, `d` = its diff, `q` = quit. A project whose folder
no longer exists is shown as "missing" and can be removed from the list.

### 10.3 Change source

- `events` (default): native file system events for the folder and its subfolders. This is
  the same operating system service that VS Code uses (Windows: directory change
  notifications; Linux: inotify). No PowerShell, no extra install.
- `poll`: scan the tree every `pollMs`. Used only when the user sets it, or as the fallback.

### 10.4 Health check of events

1. The probe: create the empty file `.sftpx/probe`, wait for its "created" event, delete it,
   wait for its "deleted" event. Both events within 5 s = events work.
2. Run the probe at start and every `probeMin` minutes.
3. Probe fails → restart the event watcher and probe again.
4. Still failing → follow `watch.fallback`: switch to `poll`, or stop with an error.
5. While in `poll`, the probe still runs every `probeMin` minutes. When it passes, return to
   `events`.
6. A mode switch is never silent. Each switch, in both directions, gives:
   - a log line: `! EVENTS FAILED (probe: no create event in 5 s) -> poll mode`;
   - the mode, the reason and the time in `status`, and a `!` mark in `ps` and `ui`;
   - the same line on the terminal for `sftpx watch`;
   - a desktop toast.

### 10.5 Batches

- Collect changes. Send one batch when there is no new change for `quietMs`, or when
  `maxWaitMs` has passed since the first change.
- The last event of a path wins: a delete cancels a pending upload of that path, and the
  reverse.
- Stable files only: read size and mtime twice, 0.3 s apart. A file that still changes waits
  for the next batch. No half-written file goes to the server.
- Full check at each batch: compare a full local scan with the last scan. This finds changes
  that an event missed (buffer overflow, sleep, editor save tricks).
- A change kind that is switched off (`create`, `update`, `delete`) is logged and not sent.
  A path that was in the last scan is an update; otherwise it is a create.
- Echo guard: files that `sftpx down` writes while a watch runs are not uploaded back.
- A failed batch keeps its files pending for the next batch.
- Each batch is logged to `.sftpx/log` with a time stamp: files sent, time in ms, skips,
  conflicts, deletes.

### 10.6 Conflicts

- Before a batch upload, read the server size and mtime of each file. If the server file
  changed since the last sync (compare with the manifest), do not overwrite it.
- Log `! CONFLICT <path>  server changed since last sync  see: sftpx diff "<path>"`.
- The conflicted path leaves auto-sync. Later local saves of it are not sent.
- The user resolves it: `sftpx up -f <path>` (local wins) or `sftpx down -f <path>` (server
  wins). After that the path is in auto-sync again.
- `status` lists open conflicts; `ps` and `ui` show their count. One toast per new conflict.
- Auto mode never downloads.

### 10.7 Deletes

- `watch.delete` is `true` by default: a local delete removes the server file.
- Delete guard: if the local file exists again when the batch runs (editor "atomic save"),
  the delete is dropped.
- A batch with `deleteMax` deletes or fewer sends them at once, with no question.
- A batch with more deletes opens a window that stays until the user answers:

  ```
  sftpx: project
  Delete 340 files on srv:/var/www/project ?
    storage/cache/a1.php
    storage/cache/a2.php
    ... and 338 more
                         [ Yes ]   [ No ]
  ```

  - While it waits, uploads continue. Only these deletes are held.
  - Yes → the files are deleted on the server.
  - No → they stay on the server and `diff` shows them as "only remote". `sftpx` does not
    ask about the same files again.
  - No desktop (Linux server, ssh session): the deletes are held, and the log says how to
    confirm them: `sftpx up --delete`.

## 11. Other rules

- Symlinks are not followed and not sent. `ls` marks them "skipped (symlink)".
- Compare by size and mtime, with `mtimeToleranceSec`. File systems and tar round times
  differently. No content hash in the first version.
- On the server, read file data with `find -printf` or `stat --printf '%n\t%s\t%Y\n'`.
  `stat -c` does not expand `\t`, and `%t` is not a tab in `stat`.
- Remote commands run with `set -uo pipefail`, so a failed `tar` in a pipe is not hidden.
- Every path is quoted for the remote shell in one function. File names with spaces, quotes
  and non-ASCII letters must work; a test covers them.
- Error messages say what failed, on which path, and what the user can do next.

## 12. Tests

Build and logic tests run in a Go container on Linux. The Windows-only tests run on Windows
with the built `sftpx.exe` and the test binaries in `dist/windows`. No automatic test connects
to a real server; the tests use a fake remote (a local `bash`).

All tests below use the fake remote.

- Config: defaults, the `.vscode/sftp.json` fallback, a wrong key, a missing required key.
- Manual: `up` of a folder (start line, progress, done line); `up` of one unchanged file
  ("nothing to up"); `down` of two paths; dry run; `-f` with a newer remote file; stream mode
  into an empty folder; `--all` over existing files; `--delete`; odd file names.
- Permissions: an existing executable server file keeps its mode after an upload; a new `#!`
  file gets `755`; a non-writable file gives the plan warning and the `! PERMISSION` line.
- Auto, poll: a new file is sent; an update with `update: false` is logged and not sent; a
  delete reaches the server; ignored files are never sent; more than `deleteMax` deletes are
  held.
- Auto, events (Windows and Linux): the same cases; the probe passes; a dead watcher is
  restarted; a probe that keeps failing switches to poll with the log line; a passing probe
  returns to events.
- Conflict: change the server file after a sync, then change it locally → CONFLICT, not
  sent; `up -f` resolves it.
- `start` and `stop` in two project folders at the same time: each touches only its own
  folder; `ps` shows both.
- Windows only, on the laptop: native events, the toast, the Yes/No window.
- Use by a program (no terminal): `up` without `-y` fails with the hint and sends nothing;
  `-f`, `--all` and `--delete` without `-y` are refused; `--json` output is valid JSON; `wait`
  returns 0 after a pending change arrives, 1 on a conflict, and does one `up` when no watch runs.
- Tests that wait must wait long enough for a batch (`quietMs` plus the transfer), and poll
  for the result instead of sleeping a fixed time.

## 13. Build order

Each part fits one day or less and gives a result that can be used.

| # | Part | Size | The user can then |
|---|---|---|---|
| 1 | Config, `init`, `ls`, `diff`, `status`, fake remote | half day | see what differs |
| 2 | `up`, `down`: plan, progress, stream mode, `--all`, `--delete`, permissions | 1 day | sync by hand, safely |
| 3 | `watch` in the foreground: events, batches, conflicts, deletes with the window | 1 day | auto-sync while a terminal is open |
| 4 | `start`, `stop`, `log`, `ps`, `ui`, `wait`, `init --claude`, the probe, poll fallback, toasts | 1 day | auto-sync in the background; the VS Code plugin is replaced |
| 5 | `browse` | half to 1 day | pick server folders on screen |
| 6 | Windows tray icon | 1 day | see all states near the clock |

## 14. Later features

- **Tray icon (part 6):** an icon near the clock; green, yellow or red by state; a menu with
  the projects and Start/Stop; restart of the watches after a reboot.
- **Second transport:** a Go ssh library in place of the system `ssh`, as a backup.
- **Profiles:** more than one server per project. The first version has one.

## 15. Design choices where the simplest safe behaviour was taken

1. `watch.fallback` exists, with `"stop"` as the choice that forbids polling.
2. The local side makes the tar stream inside the Go program, with no local `tar`. This gives
   the byte progress inside one big file.
3. On Linux, events use inotify directly, with no `inotifywait` install.
4. The echo guard, the delete guard and "last event wins" are taken from the VS Code plugin.
5. Symlinks are skipped.
6. Install folder `C:\Users\<user>\bin`.
7. The `multiplex` key from the first prompt is removed; the long-lived ssh process in watch
   mode does that job.
8. The toast has no Linux form in the first version; Linux gets the log, `status` and the
   terminal line.
9. The project name is the folder name; the `name` key overrides it when two projects have
   the same folder name.

## 16. Use by Claude Code and other programs

The main flow: an agent edits files in the local folder, waits for the sync, then runs the
code on the server. Rules 2 to 5 and 7 apply to every part from part 1 on.

1. **`sftpx wait`** blocks until every pending local change is on the server, then exits 0.
   - It exits 1 and prints the reason when a change cannot go: an open conflict, a permission
     error, held deletes, or a lost connection.
   - When no watch runs for the project, it does one `up -y` itself and reports that.
   - `--timeout <sec>` (default 120) ends the wait with exit code 1.
   - Typical use: `sftpx wait && ssh srv '<run the tests>'`.
2. **No questions without a terminal.** When the input is not a terminal, `sftpx` never asks
   `y/N` and never opens `browse` or `ui`. A command that needs an answer fails with exit
   code 2 and one line that names the flag to add: `needs confirmation: add -y`.
   `sftpx` alone prints `status`.
3. **`--json`** on `ls`, `diff`, `status`, `ps` and `wait` prints one JSON document with the
   same data as the table, and nothing else on standard output.
4. **Plain output when piped:** no colours, no moving progress line, one line per finished
   file and one summary line. Errors go to standard error.
5. **Stable exit codes** (section 5) and one-line errors that say what to do next.
6. **The skill.** `sftpx init --claude` writes `.claude/skills/sftpx/SKILL.md` in the project.
   It tells an agent:
   - run `sftpx wait` after edits and before any command on the server;
   - pull files that the server made with `sftpx down <path> -y`;
   - read state with `sftpx status --json` and `sftpx diff --json`;
   - never use `-f`, `--all` or `--delete` unless the user asked for it;
   - on a conflict or a permission error, stop and report it to the user.
7. **Safe by default for programs.** Without a terminal, `-f`, `--all` and `--delete` are
   refused unless `-y` is also given.
