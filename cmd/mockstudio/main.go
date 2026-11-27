package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"mockstudio/internal/studio"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		mcp(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "api" {
		api(os.Args[2:])
		return
	}
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	f := flag.NewFlagSet("serve", flag.ExitOnError)
	admin := f.Int("admin-port", 18880, "admin port")
	mock := f.Int("mock-port", 18881, "mock port")
	home, _ := os.UserConfigDir()
	data := f.String("data", filepath.Join(home, "MockStudio", "workspace.json"), "workspace file")
	remote := f.Bool("allow-remote", false, "allow outbound non-loopback upstreams and webhook targets")
	token := f.String("token", os.Getenv("MOCKSTUDIO_TOKEN"), "admin token (or env)")
	f.Parse(args)
	if *token == "" {
		b := make([]byte, 32)
		if _, e := rand.Read(b); e != nil {
			log.Fatal(e)
		}
		*token = hex.EncodeToString(b)
	}
	s, e := studio.New(*data, *token, *remote)
	if e != nil {
		log.Fatal(e)
	}
	defer s.Close()
	a, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *admin))
	if e != nil {
		log.Fatal(e)
	}
	m, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *mock))
	if e != nil {
		a.Close()
		log.Fatal(e)
	}
	base := "http://" + m.Addr().String()
	as := &http.Server{Handler: s.Admin(base), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second}
	ms := &http.Server{Handler: http.HandlerFunc(s.Mock), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second}
	go as.Serve(a)
	go ms.Serve(m)
	fmt.Printf("MockStudio ready: http://%s\nMock endpoints: %s/s/<service>/...\n", a.Addr(), base)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	<-ch
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = as.Shutdown(ctx)
	_ = ms.Shutdown(ctx)
}
func api(args []string) {
	f := flag.NewFlagSet("api", flag.ExitOnError)
	base := f.String("url", "http://127.0.0.1:18880", "admin base")
	token := f.String("token", os.Getenv("MOCKSTUDIO_TOKEN"), "API token")
	file := f.String("file", "", "JSON body file; '-' for stdin")
	f.Parse(args)
	a := f.Args()
	if len(a) != 2 || *token == "" {
		log.Fatal("usage: mockstudio api [--file path] METHOD /api/path (set MOCKSTUDIO_TOKEN)")
	}
	var body io.Reader
	if *file == "-" {
		body = os.Stdin
	} else if *file != "" {
		b, e := os.ReadFile(*file)
		if e != nil {
			log.Fatal(e)
		}
		body = strings.NewReader(string(b))
	}
	r, e := http.NewRequest(a[0], strings.TrimRight(*base, "/")+a[1], body)
	if e != nil {
		log.Fatal(e)
	}
	r.Header.Set("Authorization", "Bearer "+*token)
	r.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: 30 * time.Second}
	res, e := c.Do(r)
	if e != nil {
		log.Fatal(e)
	}
	defer res.Body.Close()
	io.Copy(os.Stdout, res.Body)
	if res.StatusCode >= 400 {
		os.Exit(1)
	}
}
