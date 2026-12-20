// TidyNAS finds duplicates and large files on a Synology NAS.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// "tidynas cgi <socket>" answers a single request from the page in DSM.
	if len(os.Args) == 3 && os.Args[1] == "cgi" {
		if err := newBridge(os.Args[2]).serve(parseEnvironment(os.Environ()), os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}

	socket := flag.String("socket", "tidynas.sock", "socket for the requests from DSM")
	volumes := flag.String("volumes", "/volume[0-9]*", "pattern of the volumes that hold the shared folders")
	data := flag.String("data", ".", "folder for the database")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}

	listener, err := listen(*socket)
	if err != nil {
		log.Fatal(err)
	}
	app, err := newApp(*volumes, *data)
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Handler: app.handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	log.Printf("TidyNAS %s is running", version)

	select {
	case err := <-failed:
		log.Fatal(err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("shutdown: %v", err)
	}
	if err := app.close(); err != nil {
		log.Printf("close: %v", err)
	}
}

// listen opens a socket that only the user of the package can use.
func listen(socket string) (net.Listener, error) {
	// A crash leaves the old one behind.
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	return net.Listen("unix", socket)
}
