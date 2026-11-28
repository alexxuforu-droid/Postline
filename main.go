package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	dataFile := os.Getenv("DATA_FILE")
	if dataFile == "" {
		dataFile = filepath.Join("data", "state.json")
	}
	store, err := OpenStore(dataFile)
	if err != nil {
		log.Fatal(err)
	}
	reddit := NewRedditClient(store)
	scheduler := NewScheduler(store, reddit)
	address := os.Getenv("ADDR")
	if address == "" {
		address = "127.0.0.1:4142"
	}
	redirectURI := os.Getenv("REDDIT_REDIRECT_URI")
	if redirectURI == "" {
		redirectURI = "http://" + address + "/api/auth/reddit/callback"
	}
	app := NewServer(store, reddit, &OpenCodeGenerator{}, redirectURI)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := scheduler.RunDue(ctx); err != nil {
					log.Printf("scheduler: %v", err)
				}
			}
		}
	}()
	httpServer := &http.Server{
		Addr:              address,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      3 * time.Minute,
		IdleTimeout:       time.Minute,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()
	log.Printf("Postline is ready at http://%s", address)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
