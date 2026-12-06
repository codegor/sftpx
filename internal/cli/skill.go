package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const skillRel = ".claude/skills/sftpx/SKILL.md"

// skillTemplate uses ~ for a backtick (Go raw strings cannot hold one); skillText turns it into the real character.
const skillTemplate = `---
name: sftpx
description: Keep this project's server copy in sync with sftpx. Use it after you edit files and before you run anything on the server (tests, build, restart), and when the user talks about the server, upload, download, deploy or sync.
---
<!-- written by sftpx VERSION -->
# sftpx: the server copy of this project

The local folder is the master. A background watch uploads every local change to the server. The server never
changes the local folder unless you run ~sftpx down~.

## After you edit files
1. Run ~sftpx wait~ before any command that uses the server copy. Example:
   ~sftpx wait && ssh srv 'cd /var/www/project && ./run_tests'~
2. ~sftpx wait~ blocks until every change is on the server (at most 120 s; change it with ~--timeout SEC~).
   If no watch runs it uploads once by itself.
3. Exit code 0: go on. Exit code 1: a change could not go. Read the message, tell the owner, do not retry in a loop.
   Exit code 2: wrong usage or no config.

## Read the state, as JSON
- ~sftpx status --json~ - project, remote, watch state, open conflicts, last log lines.
- ~sftpx diff --json~ - the files that differ between local and server.
- ~sftpx wait --json~ - the same result as the exit code, with a ~reason~.
- ~sftpx ps --json~ - every known project and whether its watch runs.
- ~sftpx browse [path] --json~ - one folder level of the server (never plain ~sftpx browse~ without a terminal).
Use ~--json~ and read the fields. Do not scrape the tables.

## Files that the server made
Pull them with ~sftpx down <path> -y~. Check first with ~sftpx down -n <path>~ (a dry run, nothing changes).

## Start the watch
If ~sftpx status~ says ~stopped~, run ~sftpx start~ (safe). Do not run ~sftpx stop~, and never touch another
project's watch.

## No terminal, no questions
You have no terminal. sftpx never asks you ~y/N~. A command that needs an answer fails with exit code 2 and
~needs confirmation: add -y~. Add ~-y~ only after you looked at the plan (~-n~ shows it) and the owner wants it.
Never run ~sftpx ui~ (it needs a person at a terminal). Never run ~sftpx tray~ (it is an icon for the owner on Windows and macOS).
~sftpx browse~ only with ~--json~ or ~--plain~.

## Never, unless the owner asked for it in this chat
- ~-f~ (overwrite the newer side), ~--all~ (overwrite everything), ~--delete~ (remove files on the target).
  Without a terminal they are refused unless ~-y~ is also given. Do not add ~-y~ to get past the refusal.
- ~-y~ on ~browse~ or ~down~ when the remote folder does not exist: it creates that folder on the server. Only
  if the owner asked for the folder to be created.
- Do not edit or delete anything inside ~.sftpx/~.

## Conflicts, permission errors, held deletes
Stop and report them to the owner with the exact message. Do not fix them yourself.
- Conflict (the server file changed after the last sync): show ~sftpx diff "<path>"~. The owner decides:
  ~sftpx up -f <path>~ (local wins) or ~sftpx down -f <path>~ (server wins).
- Permission error (~! PERMISSION ...~): the message names the file and the fix the owner can run.
- Held deletes (~wait~ says ~delete(s) wait for an answer~): the owner answers the Yes/No window or runs
  ~sftpx up --delete~.

## Exit codes
0 success. 1 a transfer, a connection or a sync failed (~diff~: files differ). 2 wrong usage or config
(~diff~: an error).
`

// skillText is the skill for this version. The first line after the front matter names the version, so an old file
// can be recognised by eye.
func skillText(version string) string {
	return strings.ReplaceAll(strings.ReplaceAll(skillTemplate, "~", "`"), "VERSION", version)
}

// Skill write results: what writeSkill did, for the message of init --claude.
const (
	skillWritten   = "wrote"
	skillSame      = "same"
	skillOtherText = "other"
)

// writeSkill writes .claude/skills/sftpx/SKILL.md under root unless the file exists. It never overwrites.
func writeSkill(root, version string) (string, error) {
	path := filepath.Join(root, filepath.FromSlash(skillRel))
	want := []byte(skillText(version))
	have, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(have, want):
		return skillSame, nil
	case err == nil:
		return skillOtherText, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, want, 0o644); err != nil {
		return "", err
	}
	return skillWritten, nil
}
