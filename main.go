package main

import (
	"os"

	"github.com/noeltz/nlzOS-cc/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
