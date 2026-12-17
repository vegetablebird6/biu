package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"strings"
)

//go:embed router-rules.md
var routerRules string

func writeRouterRules(out io.Writer, home string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'" }
	_, err = fmt.Fprintf(out, "本对话已选用 biu。以下是调用命令的 shell 前缀，按需在末尾加子命令和参数：\nBIU_HOME=%s %s\n\n%s", quote(home), quote(exe), routerRules)
	return err
}
