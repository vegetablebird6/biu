package webapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"biu/internal/task"
)

const defaultOrigin = "http://127.0.0.1:5173"

func Run(args []string) error {
	flags := flag.NewFlagSet("biu serve", flag.ContinueOnError)
	origin := flags.String("origin", defaultOrigin, "allow this loopback frontend origin")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: biu serve [--origin URL]")
	}
	if !validOrigin(*origin) {
		return errors.New("origin must have the form http://127.0.0.1:PORT")
	}
	return serve(*origin, nil, false)
}

func serve(origin string, assets map[string]webAsset, open bool) error {
	view, err := task.OpenTaskView()
	if err != nil {
		return err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	host := listener.Addr().String()
	if assets != nil {
		origin = "http://" + host
	}
	address := fmt.Sprintf("%s/#port=%d&token=%s", origin, listener.Addr().(*net.TCPAddr).Port, token)
	fmt.Println(address)
	if assets != nil {
		fmt.Fprintln(os.Stderr, "可在浏览器打开上方完整地址。按 Ctrl+C 停止看板。")
	}
	if open {
		go func() {
			if err := openBrowser(address); err != nil {
				fmt.Fprintln(os.Stderr, "未能自动打开浏览器，请手动打开上方地址。")
			}
		}()
	}
	server := &http.Server{
		Handler:           api{host: host, origin: origin, token: token, tasks: view, assets: assets},
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return server.Serve(listener)
}

func validOrigin(origin string) bool {
	raw, ok := strings.CutPrefix(origin, "http://127.0.0.1:")
	port, err := strconv.Atoi(raw)
	return ok && err == nil && port > 0 && port <= 65535 && strconv.Itoa(port) == raw
}
