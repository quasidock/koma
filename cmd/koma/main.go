package main

import (
	"os"

	"github.com/quasidock/koma/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:]))
}
