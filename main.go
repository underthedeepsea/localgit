package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8080", "loopback address")
	directory := flag.String("data", "./data", "private data directory")
	flag.Parse()
	if err := run(*address, *directory); err != nil {
		log.Fatal(err)
	}
}

func run(address, directory string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("use a loopback address, e.g. 127.0.0.1:8080")
	}

	git, err := findGit()
	if err != nil {
		return err
	}
	store, err := openStore(directory)
	if err != nil {
		return err
	}
	defer store.close()

	listener, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	defer listener.Close()
	app := newApp(store, git, listener.Addr().String(), log.New(os.Stderr, "localgit: ", log.LstdFlags))
	server := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	log.Printf("Local Git listening at http://%s (data: %s)", listener.Addr(), store.root)
	return server.Serve(listener)
}
