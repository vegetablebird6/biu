package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
)

//go:embed router-rules.md
var routerRules string

func writeRouterRules(out io.Writer, home string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	shell := "sh"
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'" }
	prefix := fmt.Sprintf("BIU_HOME=%s %s", quote(home), quote(exe))
	if runtime.GOOS == "windows" {
		shell = "PowerShell"
		quotes := strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’")
		// Keep environment and console changes local to one invocation. The block
		// accepts a pipeline so callers can send the request as UTF-8 JSON.
		prefix = fmt.Sprintf(`& { $biuHome = $env:BIU_HOME; $biuEncoding = [Console]::OutputEncoding; `+
			`$OutputEncoding = [System.Text.UTF8Encoding]::new($false); `+
			`try { $env:BIU_HOME = '%s'; [Console]::OutputEncoding = $OutputEncoding; $input | & '%s' @args } `+
			`finally { [Console]::OutputEncoding = $biuEncoding; $env:BIU_HOME = $biuHome } }`, quotes.Replace(home), quotes.Replace(exe))
	}
	_, err = fmt.Fprintf(out, "本对话已选用 biu。以下是 %s 调用前缀，请在末尾加子命令和参数。派工时将 JSON 通过管道传入该命令。\n%s\n\n%s", shell, prefix, routerRules)
	return err
}
