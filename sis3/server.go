package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	serverAddress   = "localhost:8080"
	shutdownTimeout = 5 * time.Second
)

func runServer(out io.Writer) error {
	signalContext, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	listener, err := net.Listen("tcp", serverAddress)
	if err != nil {
		return err
	}
	defer listener.Close()

	store := NewTaskStore()
	pool, err := NewWorkerPool(store, DefaultWorkerCount, DefaultQueueCapacity)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:     taskHandler(pool),
		ReadTimeout: 5 * time.Second,
	}
	serverError := make(chan error, 1)
	go func() { serverError <- server.Serve(listener) }()

	fmt.Fprintf(out, "GameStats listening on http://%s\n", serverAddress)
	select {
	case <-signalContext.Done():
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := shutdownHTTP(ctx, server, pool); err != nil {
			return err
		}
		if err := <-serverError; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		fmt.Fprintln(out, "Server and workers stopped")
		return nil
	case err := <-serverError:
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return errors.Join(err, shutdownHTTP(ctx, server, pool))
	}
}

func shutdownHTTP(ctx context.Context, server *http.Server, pool *WorkerPool) error {
	pool.beginStop()
	if err := server.Shutdown(ctx); err != nil {
		pool.cancel()
		closeErr := server.Close()
		<-pool.done
		return errors.Join(fmt.Errorf("HTTP shutdown: %w", err), closeErr)
	}
	select {
	case <-pool.done:
		return nil
	case <-ctx.Done():
		pool.cancel()
		// Workers now skip queued calculations and record a canceled result.
		<-pool.done
		return fmt.Errorf("worker shutdown: %w", ctx.Err())
	}
}
