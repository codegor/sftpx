package main

import (
	"os"

	"sftpx/internal/cli"
)

var (
	version   = "dev"
	buildDate = "unknown"
)

func main() {
	cli.Version = version
	cli.BuildDate = buildDate
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
