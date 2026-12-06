package transport

import (
	"errors"
	"path"
	"strconv"
	"strings"
)

// MaxDirEntries caps the entries of one folder; a bigger folder is listed up to the cap and marked truncated.
const MaxDirEntries = 5000

// CheckDir cleans a project-relative folder path and refuses anything that could leave the remote root.
func CheckDir(dir string) (string, error) {
	if strings.ContainsRune(dir, 0) {
		return "", errors.New("the folder name holds a NUL byte")
	}
	if strings.HasPrefix(dir, "/") {
		return "", errors.New("the folder must be relative to the project")
	}
	clean := path.Clean(dir)
	if clean == "" || clean == "." {
		return ".", nil
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == ".." {
			return "", errors.New("the folder must not go above the project")
		}
	}
	return clean, nil
}

// DirScript lists ONE level of root/dir. Its output is parsed by scan.ParseDir: change both together.
func DirScript(root, dir string, max int) (string, error) {
	clean, err := CheckDir(dir)
	if err != nil {
		return "", err
	}
	if max < 1 {
		return "", errors.New("the entry cap must be at least 1")
	}
	return strings.NewReplacer(
		"@ROOT@", PathExpr(root),
		"@DIR@", ShellQuote(clean),
		"@MAX1@", strconv.Itoa(max+1),
		"@MAX@", strconv.Itoa(max),
	).Replace(dirScript), nil
}

// The order of the tests matters: -d first (missing and file differ), then -x and -r before cd, so a folder
// without the x or r bit gives DENIED and not NODIR.
const dirScript = `set -uo pipefail
cd -- @ROOT@ 2>/dev/null || { printf 'MISSING\0'; exit 0; }
printf 'USER\t%s\0' "$(id -un)"
D=@DIR@
base=$(pwd -P)
if [ "$D" != . ]; then
  acc=
  IFS=/ read -r -d '' -a parts < <(printf '%s\0' "$D")
  for c in "${parts[@]}"; do
    acc=${acc:+$acc/}$c
    if [ -L "$acc" ]; then printf 'LINK\t%s\0' "$acc"; exit 0; fi
  done
fi
if [ ! -d "$D" ]; then
  if [ -e "$D" ]; then printf 'FILE\0'; else printf 'NODIR\0'; fi
  exit 0
fi
{ [ -x "$D" ] && [ -r "$D" ]; } || { printf 'DENIED\t%s\0' "$(stat --printf '%U' -- "$D")"; exit 0; }
cd -- "$D" 2>/dev/null || { printf 'NODIR\0'; exit 0; }
here=$(pwd -P)
case $here in "$base"|"$base"/*) ;; *) printf 'OUT\0'; exit 0;; esac
printf 'DIR\t%s\t%s\0' "$([ -w . ] && echo w || echo -)" "$(stat --printf '%U' -- .)"
T=$(mktemp "${TMPDIR:-/tmp}/sftpx.XXXXXX") || { echo "cannot create a temp file" >&2; exit 4; }
trap 'rm -f "$T"' EXIT
find . -mindepth 1 -maxdepth 1 \( -type f -o -type d -o -type l \) \
  \( -writable -printf 'w' -o -printf '-' \) -printf '\t%y\t%s\t%T@\t%u\t%P\0' 2>/dev/null | head -z -n @MAX1@ > "$T"
n=$(tr -cd '\0' < "$T" | wc -c)
if [ "$n" -gt @MAX@ ]; then head -z -n @MAX@ "$T"; printf 'TRUNC\t%s\0' @MAX@; else cat "$T"; fi
printf 'END\0'
`
