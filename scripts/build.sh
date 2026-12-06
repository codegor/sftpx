#!/bin/sh
# Runs inside a Go 1.26 container: format check, vet, tests, then the binaries into dist/,
# the Windows test binaries, and the permission tests as an unprivileged user.
# The two binaries go into separate folders: Git Bash treats "sftpx" and "sftpx.exe" in one
# folder as the same file, so unpacking both there loses the .exe.
set -eu

VERSION=${VERSION:-0.1.0}
LDFLAGS="-s -w -X main.version=$VERSION -X main.buildDate=$(date -u +%Y-%m-%d)"

go mod tidy

unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
  echo "gofmt needed:"; echo "$unformatted"; exit 1
fi

go vet ./...
GOOS=windows GOARCH=amd64 go vet ./...
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./...
GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go vet ./...
go test ./...

rm -rf dist/* && mkdir -p dist/linux dist/windows dist/macos
GOOS=linux GOARCH=amd64 go build -ldflags "$LDFLAGS" -o dist/linux/sftpx ./cmd/sftpx
GOOS=windows GOARCH=amd64 go build -ldflags "$LDFLAGS" -o dist/windows/sftpx.exe ./cmd/sftpx
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -ldflags "$LDFLAGS" -o dist/macos/sftpx-arm64 ./cmd/sftpx
GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "$LDFLAGS" -o dist/macos/sftpx-amd64 ./cmd/sftpx
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go test -c -o dist/macos/sftpx.tray.test-arm64 ./internal/tray
GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go test -c -o dist/macos/sftpx.tray.test-amd64 ./internal/tray
go version -m dist/macos/sftpx-arm64 | grep -q "CGO_ENABLED=0" || { echo "macOS binary was built with cgo"; exit 1; }
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.e2e.test.exe ./tests
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.cli.test.exe ./internal/cli
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.watch.test.exe ./internal/watch
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.state.test.exe ./internal/state
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.proj.test.exe ./internal/proj
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.term.test.exe ./internal/term
GOOS=windows GOARCH=amd64 go test -c -o dist/windows/sftpx.tray.test.exe ./internal/tray
ls -l dist/linux dist/windows dist/macos

# The go pass above already runs the permission tests when the container is not root (the build
# image may run as uid 1000 without capabilities). The foreign-owner fixture needs root, so the extra
# pass below runs only when root is available: root makes the fixture, then the tests run as 65534.
PERM=/tmp/sftpx-perm
FOREIGN=/tmp/sftpx-foreign
if [ "$(id -u)" != 0 ]; then
  echo "permission tests: uid $(id -u); foreign-owner test skipped (no root to make its fixture)"
else
  rm -rf "$PERM" "$FOREIGN"
  mkdir -p "$PERM" && chmod 755 "$PERM"
  go test -c -o "$PERM/e2e.test" ./tests
  cp dist/linux/sftpx "$PERM/sftpx"
  chmod 755 "$PERM/sftpx" "$PERM/e2e.test"

  install -d -o 65534 -g 65534 "$FOREIGN"
  printf 'older' > "$FOREIGN/f.txt"
  chown 65533:65534 "$FOREIGN/f.txt"
  chmod 664 "$FOREIGN/f.txt"
  touch -d @1000000000 "$FOREIGN/f.txt"

  PERM_TESTS='Perm|NotWritable|Unreadable|ForeignOwner'
  if command -v setpriv >/dev/null 2>&1; then
    setpriv --reuid=65534 --regid=65534 --clear-groups env SFTPX_EXE="$PERM/sftpx" \
      SFTPX_FOREIGN_FIXTURE="$FOREIGN" "$PERM/e2e.test" -test.v -test.run "$PERM_TESTS"
    echo "permission tests: ran as uid 65534"
  elif command -v su >/dev/null 2>&1; then
    su -m -s /bin/sh nobody -c "SFTPX_EXE='$PERM/sftpx' SFTPX_FOREIGN_FIXTURE='$FOREIGN' '$PERM/e2e.test' -test.v -test.run '$PERM_TESTS'"
    echo "permission tests: ran as nobody"
  else
    echo "permission tests: skipped (no way to drop root)"
  fi
fi

echo "BUILD OK $VERSION"
