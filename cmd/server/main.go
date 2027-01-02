package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"aniwatchproxy/internal/api"
)

const shutdownTimeout = 10 * time.Second

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	warmupCtx, stopWarmup := context.WithCancel(context.Background())
	defer stopWarmup()
	srv := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           api.NewWithOptions(api.Options{Context: warmupCtx}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // HLS segments and long streams may take minutes
		IdleTimeout:       120 * time.Second,
	}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		log.Fatal(err)
	}

	// Graceful shutdown on SIGINT/SIGTERM so in-flight segments finish.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	log.Printf("listening on http://%s", srv.Addr)
	if err := serve(srv, ln, stop, stopWarmup); err != nil {
		log.Fatal(err)
	}
}

// serve runs srv on ln until stop fires, then waits for in-flight requests
// (up to shutdownTimeout) before returning.
func serve(srv *http.Server, ln net.Listener, stop <-chan os.Signal, beforeShutdown func()) error {
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-stop:
		if beforeShutdown != nil {
			beforeShutdown()
		}
		log.Println("shutting down…")
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("shutdown: %v", err)
			_ = srv.Close()
			return err
		}
		return nil
	}
}
