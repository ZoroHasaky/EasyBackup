// 回显服务（M4 验收，docs/05 §7）：把收到的每个请求追加到一个 JSON Lines 文件，返回 200 {"ok":true}。
// GET /requests 返回全部记录。只用标准库，交叉编译后挂进 easybackup 镜像运行：
//
//	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o echo dev/m4/echo.go
//	echo -addr :8080 -out /data/requests.jsonl
package main

import (
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	out := flag.String("out", "requests.jsonl", "output file")
	flag.Parse()
	var mu sync.Mutex
	http.HandleFunc("/requests", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := os.ReadFile(*out)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Write(b)
	})
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		rec, _ := json.Marshal(map[string]any{
			"time": time.Now().Format(time.RFC3339), "method": r.Method, "url": r.URL.String(), "headers": r.Header, "body": string(body),
		})
		mu.Lock()
		f, err := os.OpenFile(*out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			f.Write(append(rec, '\n'))
			f.Close()
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	})
	log.Fatal(http.ListenAndServe(*addr, nil))
}
