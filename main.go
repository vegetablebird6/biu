package main

import (
	_ "embed"
	"fmt"
	"os"

	"biu/internal/task"
)

//go:embed router-rules.md
var routerRules string

func main() {
	if err := task.Run(os.Args[1:], routerRules); err != nil {
		fmt.Fprintln(os.Stderr, "biu:", err)
		os.Exit(1)
	}
}
