// Command monobank is the Family Hub module "monobank": the balance of one monobank card per family. It reads
// the environment the hub's deployer gives every module (family-hub docs/CONTRACT.md, "Runtime").
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the image has no zoneinfo

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/monobank/internal/bank"
	"github.com/devXpro/monobank/internal/core"
	"github.com/devXpro/monobank/internal/server"
	"github.com/devXpro/monobank/internal/store"
	"github.com/devXpro/monobank/internal/vault"
)

var version = "1.0.0"

const listenAddr = ":8080" // http.port in hub-module.yaml

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("monobank stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	kek, err := vault.LoadKEK(os.Getenv(contract.EnvKEKFile))
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(os.Getenv(contract.EnvDBURLFile)) //nolint:gosec // G703: the deployer's secret file
	if err != nil {
		return errors.New("the database URL file cannot be read")
	}
	dbURL := strings.TrimSpace(string(raw))
	openCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	st, err := store.OpenMongo(openCtx, dbURL, databaseName(dbURL))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close(context.Background()) }()
	svc, err := core.New(core.Config{Store: st, Bank: bank.New(), KEK: kek, Log: log})
	if err != nil {
		return err
	}
	v, err := contract.NewVerifierFromEnv()
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: listenAddr, Handler: server.New(server.Config{Service: svc, Verifier: v, Log: log, Version: version}),
		ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("monobank listening", "addr", listenAddr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelShutdown()
	return srv.Shutdown(shutdown)
}

// databaseName is the database the URL names, else store.DefaultDatabase.
func databaseName(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		if name := strings.Trim(u.Path, "/"); name != "" {
			return name
		}
	}
	return store.DefaultDatabase
}
