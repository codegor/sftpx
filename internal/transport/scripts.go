package transport

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// PathExpr turns a remote path into one shell word. "~" and "~/rest" start at $HOME.
func PathExpr(p string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return `"$HOME"/` + ShellQuote(rest)
	}
	return ShellQuote(p)
}

// RootProbeScript prints FOUND or MISSING for the remote folder. The check is -d only: a folder that exists but
// cannot be entered is an access error for the listing, not a missing folder.
func RootProbeScript(root string) string {
	return "if [ -d " + PathExpr(root) + " ]; then printf FOUND; else printf MISSING; fi"
}

// MkRootScript creates the remote folder and its missing parents as the login user (never sudo). The mode is
// 755 for the folder itself; the parents get the umask.
func MkRootScript(root string) string {
	return "mkdir -p -m 755 -- " + PathExpr(root)
}

const findListing = `find . -mindepth 1 \( -type f -o -type d -o -type l \) \
  \( -writable -printf 'w' -o -printf '-' \) -printf '\t%y\t%s\t%T@\t%u\t%P\0'
`

const probeHead = `set -uo pipefail
cd -- @ROOT@ 2>/dev/null || { printf 'MISSING\0'; exit 0; }
printf 'USER\t%s\0' "$(id -un)"
printf 'ROOT\t%s\t%s\0' "$([ -w . ] && echo w || echo -)" "$(stat --printf '%U' -- .)"
`

const syncTail = `nonempty=0
for s in @SCOPES@; do
  [ -e "$s" ] || [ -L "$s" ] || continue
  if [ -d "$s" ] && [ -z "$(find "$s" -mindepth 1 -print -quit 2>/dev/null)" ]; then continue; fi
  nonempty=1; break
done
if [ "$nonempty" = 0 ]; then printf 'STATE\tempty\0'; exit 0; fi
printf 'STATE\tnonempty\0'
@LISTING@`

// ListScript output format is parsed by scan.ParseRemote: change both together.
func ListScript(remotePath string) string {
	return strings.ReplaceAll(probeHead, "@ROOT@", PathExpr(remotePath)) + findListing
}

// SyncListScript is the probe of "up": the target state, and the listing when withListing is set.
func SyncListScript(root string, scopes []string, withListing bool) string {
	if len(scopes) == 0 {
		scopes = []string{"."}
	}
	quoted := make([]string, len(scopes))
	for i, s := range scopes {
		quoted[i] = ShellQuote(s)
	}
	listing := ""
	if withListing {
		listing = findListing
	}
	script := strings.ReplaceAll(probeHead, "@ROOT@", PathExpr(root)) + syncTail
	return strings.NewReplacer("@SCOPES@", strings.Join(quoted, " "), "@LISTING@", listing).Replace(script)
}

// UpRecord is one request record of UpScript. Type d, f, x or r; size and mtime are 0 for d, x and r.
type UpRecord struct {
	Type  byte
	Size  int64
	Mtime int64
	Path  string
}

// CheckRemotePath refuses any path that cannot come from a scan: the guard in front of the scripts.
func CheckRemotePath(p string) error {
	switch {
	case p == "":
		return errors.New("empty path in the request")
	case strings.IndexByte(p, 0) >= 0:
		return fmt.Errorf("path with a NUL byte: %q", p)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("absolute path in the request: %s", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("path with .. in the request: %s", p)
		}
	}
	return nil
}

// WriteUpHeader writes "<N>\n" and the records, ordered for UpScript: folders, files, deletes, folder removals.
func WriteUpHeader(w io.Writer, recs []UpRecord) error {
	rank := map[byte]int{'d': 0, 'f': 1, 'x': 2, 'r': 3}
	sorted := slices.Clone(recs)
	for _, r := range sorted {
		if _, ok := rank[r.Type]; !ok {
			return fmt.Errorf("bad record type %q", r.Type)
		}
		if err := CheckRemotePath(r.Path); err != nil {
			return err
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if rank[a.Type] != rank[b.Type] {
			return rank[a.Type] < rank[b.Type]
		}
		if a.Type == 'r' && strings.Count(a.Path, "/") != strings.Count(b.Path, "/") {
			return strings.Count(a.Path, "/") > strings.Count(b.Path, "/")
		}
		return a.Path < b.Path
	})
	var b strings.Builder
	fmt.Fprintf(&b, "%d\n", len(sorted))
	for _, r := range sorted {
		fmt.Fprintf(&b, "%c\t%d\t%d\t%s\x00", r.Type, r.Size, r.Mtime, r.Path)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteDownHeader writes "<N>\n" and one NUL-ended path per record.
func WriteDownHeader(w io.Writer, paths []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%d\n", len(paths))
	for _, p := range paths {
		if err := CheckRemotePath(p); err != nil {
			return err
		}
		b.WriteString(p)
		b.WriteByte(0)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func fillScript(script, root, fileMode, dirMode string) string {
	return strings.NewReplacer(
		"@ROOT@", PathExpr(root),
		"@FM@", ShellQuote(fileMode),
		"@DM@", ShellQuote(dirMode),
	).Replace(script)
}

// UpScript reads the request of WriteUpHeader and the tar stream of the new files on stdin.
func UpScript(root, fileMode, dirMode string) string {
	return fillScript(upScript, root, fileMode, dirMode)
}

// DownScript reads the request of WriteDownHeader on stdin and writes a tar stream to stdout.
func DownScript(root string) string {
	return fillScript(downScript, root, "", "")
}

const upScript = `set -uo pipefail
R=@ROOT@
FILEMODE=@FM@
DIRMODE=@DM@
emit() { local IFS=$'\t'; printf '\0@sftpx\t%s\0' "$*" >&2; }
T=$(mktemp -d "${TMPDIR:-/tmp}/sftpx.XXXXXX") || { echo "cannot create a temp folder" >&2; exit 4; }
trap 'rm -rf "$T"' EXIT
for m in "$FILEMODE" "$DIRMODE"; do
  case $m in [0-7][0-7][0-7]|[0-7][0-7][0-7][0-7]) ;; *) echo "bad mode in the request" >&2; exit 4;; esac
done
ME=$(id -un)
IFS= read -r N || exit 4
case $N in ''|*[!0-9]*) echo "bad request header" >&2; exit 4;; esac
K=(); S=(); M=(); P=()
for ((i = 0; i < N; i++)); do
  IFS= read -r -d '' r || exit 4
  K[i]=${r%%$'\t'*}; r=${r#*$'\t'}
  S[i]=${r%%$'\t'*}; r=${r#*$'\t'}
  M[i]=${r%%$'\t'*}; P[i]=${r#*$'\t'}
  case ${K[i]} in d|f|x|r) ;; *) echo "bad record type" >&2; exit 4;; esac
  case ${S[i]} in ''|*[!0-9]*) echo "bad number in the request" >&2; exit 4;; esac
  case ${M[i]} in ''|*[!0-9]*) echo "bad number in the request" >&2; exit 4;; esac
done
mkdir -p -m "$DIRMODE" -- "$R" 2>/dev/null
cd -- "$R" 2>/dev/null || { emit ROOT "$R"; exit 3; }

culprit() {
  CUL=$1
  while [ ! -e "$CUL" ]; do case $CUL in */*) CUL=${CUL%/*};; *) CUL=.;; esac; done
  COWN=$(stat --printf '%U:%G' -- "$CUL" 2>/dev/null || echo '?')
}

# A folder on the path that is a link would send mkdir and tar outside the root.
linked() {
  local q=$1 up=${1%/*}
  while [ "$up" != "$q" ]; do
    [ -L "$up" ] && return 0
    q=$up; up=${q%/*}
  done
  return 1
}

for ((i = 0; i < N; i++)); do
  case ${K[i]} in f|d) printf '%s\0' "${P[i]}";; esac
done > "$T/paths"
xargs -0 -r stat --printf '%F\t%a\t%U:%G\t%Y\t%n\0' -- < "$T/paths" > "$T/before" 2>/dev/null
declare -A BT BM BO BY BAD
while IFS= read -r -d '' r; do
  t=${r%%$'\t'*}; r=${r#*$'\t'}; m=${r%%$'\t'*}; r=${r#*$'\t'}; o=${r%%$'\t'*}; r=${r#*$'\t'}
  y=${r%%$'\t'*}; n=${r#*$'\t'}
  BT[$n]=$t; BM[$n]=$m; BO[$n]=$o; BY[$n]=$y
done < "$T/before"

for ((i = 0; i < N; i++)); do
  [ "${K[i]}" = d ] || continue
  p=${P[i]}
  if linked "$p"; then BAD[$p]=1; emit FAIL "a folder on the path is a link" "$p"; continue; fi
  if [ -n "${BT[$p]+x}" ]; then
    [ "${BT[$p]}" = directory ] || { BAD[$p]=1; emit FAIL "the server has a file here, not a folder" "$p"; }
    continue
  fi
  par=${p%/*}; [ "$par" = "$p" ] && par=.
  if [ -n "${BAD[$par]+x}" ] || ! mkdir -m "$DIRMODE" -- "$p" 2>/dev/null; then
    BAD[$p]=1; culprit "$par"; emit PERM "$COWN" "$CUL" "$p"
  fi
done

: > "$T/keep"
for ((i = 0; i < N; i++)); do
  [ "${K[i]}" = f ] || continue
  p=${P[i]}
  if linked "$p"; then BAD[$p]=1; emit FAIL "a folder on the path is a link" "$p"; continue; fi
  if [ -n "${BT[$p]+x}" ]; then
    case ${BT[$p]} in
      "regular file"|"regular empty file") ;;
      *) BAD[$p]=1; emit FAIL "the server has a folder or link here, not a file" "$p"; continue;;
    esac
    if [ ! -w "$p" ]; then BAD[$p]=1; emit PERM "${BO[$p]}" "$p" "$p"; continue; fi
  else
    par=${p%/*}; [ "$par" = "$p" ] && par=.
    if [ -n "${BAD[$par]+x}" ] || [ ! -d "$par" ] || [ ! -w "$par" ] || [ ! -x "$par" ]; then
      BAD[$p]=1; culprit "$par"; emit PERM "$COWN" "$CUL" "$p"; continue
    fi
  fi
  printf '%s\0' "$p" >> "$T/keep"
done

if [ -s "$T/keep" ]; then
  tar -x -f - --null --verbatim-files-from -T "$T/keep" --no-wildcards --overwrite --no-same-owner --no-same-permissions 2> "$T/tarerr"
  if [ $? -ne 0 ]; then
    grep -v -e 'Cannot utime' -e 'Cannot change mode' -e 'Exiting with failure status' "$T/tarerr" | head -n 3 |
      while IFS= read -r l; do emit TARERR "$l"; done
  fi
else
  cat > /dev/null
fi

: > "$T/after"
[ -s "$T/keep" ] && xargs -0 -r stat --printf '%a\t%s\t%Y\t%n\0' -- < "$T/keep" > "$T/after" 2>/dev/null
declare -A AM AS AT
while IFS= read -r -d '' r; do
  m=${r%%$'\t'*}; r=${r#*$'\t'}; s=${r%%$'\t'*}; r=${r#*$'\t'}; t=${r%%$'\t'*}; n=${r#*$'\t'}
  AM[$n]=$m; AS[$n]=$s; AT[$n]=$t
done < "$T/after"
for ((i = 0; i < N; i++)); do
  [ "${K[i]}" = f ] || continue
  p=${P[i]}
  [ -n "${BAD[$p]+x}" ] && continue
  if [ -z "${AS[$p]+x}" ]; then emit FAIL "not on the server after the transfer" "$p"; continue; fi
  as=${AS[$p]}; at=${AT[$p]}; am=${AM[$p]}; ws=${S[i]}; wt=${M[i]}
  if [ "$as" != "$ws" ]; then emit FAIL "size on the server is $as, expected $ws" "$p"; continue; fi
  foreign=0
  if [ -n "${BO[$p]+x}" ] && [ "${BO[$p]%%:*}" != "$ME" ]; then foreign=1; fi
  d=$((at - wt)); d=${d#-}
  if [ "$d" -gt 2 ]; then
    if [ "$foreign" = 1 ] && [ "$at" != "${BY[$p]}" ]; then emit NOTE mtime "${BO[$p]}" "$p"
    else emit FAIL "not replaced: the server mtime is still $at" "$p"; continue; fi
  fi
  if [ -n "${BM[$p]+x}" ]; then want=${BM[$p]}
  else
    two=; IFS= read -r -N 2 two < "$p"
    if [ "$two" = '#!' ]; then want=755; else want=$FILEMODE; fi
  fi
  if [ $((8#$am)) -ne $((8#$want)) ] && ! chmod -- "$want" "$p" 2>/dev/null; then
    if [ "$foreign" = 1 ]; then emit NOTE mode "${BO[$p]}" "$p"
    else emit FAIL "cannot set mode $want" "$p"; continue; fi
  fi
  emit OK "$as" "$at" "$p"
done

for ((i = 0; i < N; i++)); do
  p=${P[i]}
  case ${K[i]} in
    x) if linked "$p"; then emit FAIL "a folder on the path is a link" "$p"
       elif rm -f -- "$p" 2>/dev/null && [ ! -e "$p" ] && [ ! -L "$p" ]; then emit DEL "$p"
       else par=${p%/*}; [ "$par" = "$p" ] && par=.; culprit "$par"; emit DELFAIL "$COWN" "$CUL" "$p"; fi;;
    r) if linked "$p"; then emit FAIL "a folder on the path is a link" "$p"
       elif rmdir -- "$p" 2>/dev/null; then emit RMDIR "$p"; fi;;
  esac
done
emit END "$N"
exit 0
`

// --hard-dereference: without it GNU tar sends the second name of a hard-linked file as a link
// entry, which tarx.Extract skips, so that file would never download.
const downScript = `set -uo pipefail
R=@ROOT@
emit() { local IFS=$'\t'; printf '\0@sftpx\t%s\0' "$*" >&2; }
T=$(mktemp -d "${TMPDIR:-/tmp}/sftpx.XXXXXX") || { echo "cannot create a temp folder" >&2; exit 4; }
trap 'rm -rf "$T"' EXIT
cd -- "$R" 2>/dev/null || { emit ROOT "$R"; exit 3; }
IFS= read -r N || exit 4
case $N in ''|*[!0-9]*) echo "bad request header" >&2; exit 4;; esac
: > "$T/keep"
for ((i = 0; i < N; i++)); do
  IFS= read -r -d '' p || exit 4
  if [ -f "$p" ] && [ -r "$p" ]; then printf '%s\0' "$p" >> "$T/keep"
  elif [ -e "$p" ] || [ -L "$p" ]; then
    if [ ! -r "$p" ]; then
      o=$(stat --printf '%U:%G' -- "$p" 2>/dev/null || echo '?'); emit PERMREAD "$o" "$p"
    else emit TYPE "$p"; fi
  else emit GONE "$p"; fi
done
if [ -s "$T/keep" ]; then
  tar -c -f - --hard-dereference --null --verbatim-files-from --no-recursion --no-wildcards --format=posix -T "$T/keep" 2> "$T/tarerr"
  [ $? -ne 0 ] && head -n 3 "$T/tarerr" | while IFS= read -r l; do emit TARERR "$l"; done
fi
emit END "$N"
exit 0
`

// WriteCheckHeader writes the request of CheckScript: the same frame as the download request.
func WriteCheckHeader(w io.Writer, paths []string) error {
	return WriteDownHeader(w, paths)
}

// ServeScript is the long-lived process of Conn: it reads requests on stdin and runs each script in a child bash.
// Its records and the script's stderr go to its stdout; the script's stdout comes back after the script ends, as OUT
// records of 256 KiB each. A request "RUN <id> P" also gets a PROG record with the number of NUL-ended records in
// that stdout every second while the script runs (Conn.RunProgress). The script's stdout is kept in a file and not
// streamed, because OUT data written next to the script's own stderr writes on one pipe could be cut by them;
// a PROG record is one short write, which a pipe never splits.
func ServeScript() string {
	return serveScript
}

// CheckScript reports the size, mtime and kind of the paths of the request (see WriteCheckHeader) on stderr,
// as ST and ABSENT records. It changes nothing.
func CheckScript(root string) string {
	return fillScript(checkScript, root, "", "")
}

const serveScript = `set -uo pipefail
exec 3>&1 1>/dev/null
emit() { local IFS=$'\t'; printf '\0@sftpx\t%s\0' "$*" >&3; }
T=$(mktemp -d "${TMPDIR:-/tmp}/sftpx.XXXXXX") || { echo "cannot create a temp folder" >&2; exit 4; }
trap 'rm -rf "$T"' EXIT
dechunk() {
  local n
  while IFS= read -r n; do
    case $n in 0) return 0;; ''|*[!0-9a-f]*) return 1;; esac
    [ "${#n}" -le 8 ] || return 1
    head -c "$((16#$n))" || return 1
  done
  return 1
}
progress() {
  local last=0 n
  while sleep 1 3>&-; do
    n=$(tr -cd '\0' < "$T/out" 3>&- | wc -c)
    [ "$n" -gt "$last" ] || continue
    last=$n
    emit PROG "$id" "$n"
  done
}
emit HELLO "$(id -un)" "$$"
while IFS= read -r -d '' req; do
  prog=
  case $req in
    BYE) break;;
    RUN\ [0-9]*\ P) id=${req#RUN }; id=${id% P}; prog=1;;
    RUN\ [0-9]*) id=${req#RUN };;
    *) echo "bad request" >&2; exit 4;;
  esac
  case $id in *[!0-9]*) echo "bad request id" >&2; exit 4;; esac
  dechunk > "$T/script" || { echo "bad script frame" >&2; exit 4; }
  : > "$T/out"; echo 255 > "$T/rc"
  pp=
  if [ -n "$prog" ]; then progress & pp=$!; fi
  { bash "$T/script" 2>&3 > "$T/out"; echo $? > "$T/rc"; cat > /dev/null; } < <(dechunk)
  if [ -n "$pp" ]; then kill "$pp" 2>/dev/null; wait "$pp" 2>/dev/null; fi
  rc=$(cat "$T/rc")
  size=$(stat --printf '%s' "$T/out")
  if [ "$size" -gt 67108864 ]; then emit OUTBIG "$id"
  else
    for ((i = 0; i * 262144 < size; i++)); do
      printf '\0@sftpx\tOUT\t%s\t' "$id" >&3
      dd if="$T/out" bs=262144 skip="$i" count=1 2>/dev/null | base64 -w0 >&3
      printf '\0' >&3
    done
  fi
  emit DONE "$id" "$rc"
done
exit 0
`

const checkScript = `set -uo pipefail
R=@ROOT@
emit() { local IFS=$'\t'; printf '\0@sftpx\t%s\0' "$*" >&2; }
T=$(mktemp -d "${TMPDIR:-/tmp}/sftpx.XXXXXX") || { echo "cannot create a temp folder" >&2; exit 4; }
trap 'rm -rf "$T"' EXIT
IFS= read -r N || exit 4
case $N in ''|*[!0-9]*) echo "bad request header" >&2; exit 4;; esac
P=()
for ((i = 0; i < N; i++)); do
  IFS= read -r -d '' p || exit 4
  P[i]=$p
  printf '%s\0' "$p"
done > "$T/paths"
cd -- "$R" 2>/dev/null || { emit ROOT "$R"; exit 3; }
xargs -0 -r stat --printf '%F\t%s\t%Y\t%n\0' -- < "$T/paths" > "$T/out" 2>/dev/null
declare -A SEEN
while IFS= read -r -d '' r; do
  t=${r%%$'\t'*}; r=${r#*$'\t'}; s=${r%%$'\t'*}; r=${r#*$'\t'}; y=${r%%$'\t'*}; n=${r#*$'\t'}
  case $t in "regular file"|"regular empty file") k=f;; directory) k=d;; "symbolic link") k=l;; *) k=o;; esac
  SEEN[$n]=1
  emit ST "$k" "$s" "$y" "$n"
done < "$T/out"
for ((i = 0; i < N; i++)); do
  p=${P[i]}
  [ -n "${SEEN[$p]+x}" ] || emit ABSENT "$p"
done
emit END "$N"
exit 0
`
