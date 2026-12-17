package main

import (
	_ "embed"
	"fmt"
	"os"

	"biu/internal/task"
	"biu/internal/webapi"
)

//go:embed router-rules.md
var routerRules string

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "biu:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			return webapi.Run(args[1:])
		case "web":
			return webapi.RunWeb(args[1:])
		}
	}
	return task.Run(args, routerRules)
}
