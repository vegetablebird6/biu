package webapi

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
)

//go:embed console.zip
var webSnapshot []byte

type webAsset struct {
	contentType string
	data        []byte
}

func RunWeb(args []string) error {
	flags := flag.NewFlagSet("biu web", flag.ContinueOnError)
	noOpen := flags.Bool("no-open", false, "只显示地址，不自动打开浏览器")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("用法：biu web [--no-open]")
	}
	assets, err := readWebAssets()
	if err != nil {
		return fmt.Errorf("无法加载内嵌看板资源：%w", err)
	}
	return serve("", assets, !*noOpen)
}

func readWebAssets() (map[string]webAsset, error) {
	archive, err := zip.NewReader(bytes.NewReader(webSnapshot), int64(len(webSnapshot)))
	if err != nil {
		return nil, err
	}
	assets := make(map[string]webAsset, 3)
	for _, file := range []struct{ route, name, contentType string }{
		{"/", "index.html", "text/html; charset=utf-8"},
		{"/app.js", "app.js", "text/javascript; charset=utf-8"},
		{"/style.css", "style.css", "text/css; charset=utf-8"},
	} {
		data, err := fs.ReadFile(archive, file.name)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%s 为空", file.name)
		}
		assets[file.route] = webAsset{contentType: file.contentType, data: data}
	}
	return assets, nil
}

func serveAsset(w http.ResponseWriter, r *http.Request, asset webAsset) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(asset.data)))
	if r.Method == http.MethodGet {
		w.Write(asset.data)
	}
}
