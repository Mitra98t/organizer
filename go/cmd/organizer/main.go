// The Organizer server (port of server/index.js): the same data folder, the same API and the same app as the Node
// server. Settings from the environment: PORT, HOST, DATA_DIR and the others in package config.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/folders"
	"organizer/internal/server"
)

func main() {
	log.SetFlags(0)
	// `organizer <command> …`: a maintenance command (cli.go), not the server.
	if len(os.Args) > 1 {
		os.Exit(runCommand(os.Args[1:], os.Stdout, os.Stderr))
	}
	accounts.Open()

	names, tasks := api.StartupTasks()
	for i, task := range tasks {
		func() {
			defer func() {
				if e := recover(); e != nil {
					log.Printf("Start-up task %s failed: %v", names[i], e)
				}
			}()
			task()
		}()
	}

	addr := net.JoinHostPort(config.Host, fmt.Sprint(config.Port))
	srv := &http.Server{
		Addr:    addr,
		Handler: server.Handler(),
		// No time limit on requests: large uploads and the event streams stay open (Node's requestTimeout = 0).
		ReadHeaderTimeout: 60 * time.Second,
		IdleTimeout:       5 * time.Minute,
	}
	srv.RegisterOnShutdown(events.CloseAll)
	srv.RegisterOnShutdown(folders.CloseAll)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Organizer listening on http://%s:%d  (data in %s)", config.Host, config.Port, config.DataDir)

	// Closing SQLite folds the WAL into the main file: backups of the folder stay a single .db per database.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-stop
		// The requests in progress get a few seconds (the event streams are closed at once), then out.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		db.CloseAll()
		accounts.Close()
		os.Exit(0)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	select {} // Shutdown in progress: the goroutine above exits
}
