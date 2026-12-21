package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "nas" {
		if err := nasCommand(os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		if err := adminCommand(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "backup" || os.Args[1] == "restore") {
		if err := maintenanceCommand(os.Args[1:]); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Local Git data verified and copied.")
		return
	}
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
	if err = app.expireTrash(time.Now()); err != nil {
		return err
	}
	stopTrash, trashDone := make(chan struct{}), make(chan struct{})
	go app.trashWorker(stopTrash, trashDone)
	defer func() { close(stopTrash); <-trashDone }()
	server := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		WriteTimeout:      10 * time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
	log.Printf("Local Git listening at http://%s (data: %s)", listener.Addr(), store.root)
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	var serveErr error
	select {
	case serveErr = <-served:
	case <-stopping.Done():
		log.Print("Stopping Local Git after active requests finish")
	}
	if err := server.Shutdown(context.Background()); err != nil {
		return err
	}
	if serveErr == nil {
		serveErr = <-served
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		return nil
	}
	return serveErr
}
