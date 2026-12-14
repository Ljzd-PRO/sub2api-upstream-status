package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/monitor"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/publicapi"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/store"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

func main() {
	// Backups, journal files, and database sidecars contain private diagnostics.
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := command(ctx, os.Args[1:]); err != nil {
		slog.Error("model-monitor", "error", err)
		os.Exit(1)
	}
}

func command(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, "Usage: model-monitor <serve|validate|plan|pause-and-drain|resume|backup|restore> [-config path] [-file path] [-offline]")
		if len(args) == 0 {
			return errors.New("missing command")
		}
		return nil
	}
	mode := args[0]
	if !slices.Contains([]string{"serve", "validate", "plan", "pause-and-drain", "resume", "backup", "restore"}, mode) {
		return fmt.Errorf("unknown command %q", mode)
	}
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	configPath := flags.String("config", "/etc/model-monitor/config.yaml", "configuration file")
	file := flags.String("file", "", "database backup path")
	offline := flags.Bool("offline", false, "validate configuration syntax without accessing the network")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || (*offline && mode != "validate") ||
		((*file != "") != (mode == "backup" || mode == "restore")) {
		return errors.New("invalid flags for this command")
	}
	cfg, err := monitor.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	if *offline {
		fmt.Println("configuration is valid")
		return nil
	}
	if mode == "restore" {
		return store.Restore(ctx, *file, cfg.Storage.Path)
	}
	if mode != "serve" && mode != "validate" && mode != "plan" {
		return storageCommand(ctx, mode, cfg.Storage.Path, *file)
	}
	adminKey, err := monitor.Secret(cfg.Sub2API.AdminKeyEnv)
	if err != nil {
		return err
	}
	probeKey, err := monitor.Secret(cfg.Sub2API.ProbeAPIKeyEnv)
	if err != nil {
		return err
	}
	admin, err := sub2api.New(cfg.Sub2API.BaseURL, adminKey, &http.Client{Timeout: 12 * time.Second})
	if err != nil {
		return err
	}
	router := &sub2api.Router{Client: admin, GroupID: cfg.Sub2API.ProbeGroupID, KeyID: cfg.Sub2API.ProbeAPIKeyID, ProbeKey: probeKey}
	worker := &monitor.Worker{
		Config: cfg, Client: admin, Router: router, ProbeKey: probeKey,
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	if mode != "serve" {
		return report(ctx, mode, worker)
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Storage.Path), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(cfg.Storage.Path+".worker.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another executor owns this database: %w", err)
	}
	db, err := store.Open(cfg.Storage.Path)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.ConstrainPublication(ctx, cfg.Public.AccountIDs, cfg.Public.HideModels); err != nil {
		return err
	}
	worker.Store, router.Journal = db, db
	return serve(ctx, worker)
}

func report(ctx context.Context, mode string, worker *monitor.Worker) error {
	cfg := worker.Config
	if err := worker.Router.Preflight(ctx); err != nil {
		return fmt.Errorf("probe group preflight: %w", err)
	}
	targets, err := worker.Discover(ctx, time.Now())
	if err != nil {
		return err
	}
	ref, err := worker.CheckReference(ctx)
	if err != nil {
		return fmt.Errorf("reference preflight: %w", err)
	}
	type result struct {
		AccountID   int64     `json:"accountId"`
		Platform    string    `json:"platform"`
		AccountType string    `json:"accountType"`
		Requested   string    `json:"requestedModel"`
		Expected    []string  `json:"expectedModels"`
		Uncovered   []string  `json:"uncoveredExpectedModels,omitempty"`
		Protocol    string    `json:"protocol"`
		Interval    string    `json:"interval,omitempty"`
		Schedulable bool      `json:"schedulable"`
		Publish     bool      `json:"publish"`
		Earliest    time.Time `json:"earliestFirstRun"`
		Latest      time.Time `json:"latestFirstRun"`
	}
	results := make([]result, 0, len(targets))
	for _, target := range targets {
		var uncovered []string
		for _, model := range target.ExpectedModels {
			if _, ok := ref.Models[model]; !ok {
				uncovered = append(uncovered, model)
			}
		}
		var interval string
		if target.Schedule.Interval > 0 {
			interval = target.Schedule.Interval.String()
		}
		results = append(results, result{
			AccountID: target.AccountID, Platform: target.Account.Platform, AccountType: target.Account.Type,
			Requested: target.RequestedModel, Expected: target.ExpectedModels, Uncovered: uncovered,
			Protocol: target.Model.Protocol, Interval: interval, Schedulable: target.Account.Schedulable && target.Account.Status == "active",
			Publish: target.Published, Earliest: target.NextBase, Latest: target.Schedule.WindowEnd(target.NextBase),
		})
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(map[string]any{
		"command": mode, "instanceId": cfg.InstanceID, "referenceVersion": ref.Digest,
		"referenceBuiltAt": ref.BuiltAt, "targets": results, "regularRequestsPerSweep": 3 * len(results),
		"maxRequestsPerSweepWithRechecks": 6 * len(results),
	})
}

func storageCommand(ctx context.Context, mode, path, file string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	db, err := store.Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	switch mode {
	case "backup":
		return db.Backup(ctx, file)
	case "resume":
		return db.SetPaused(ctx, false)
	case "pause-and-drain":
		if err := db.SetPaused(ctx, true); err != nil {
			return err
		}
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			drained, err := db.Drained(ctx)
			if err != nil || drained {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
	}
	return nil
}

func serve(ctx context.Context, w *monitor.Worker) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{
		Addr: w.Config.Public.Listen,
		Handler: publicapi.New(w.Store, publicapi.Options{
			InstanceID: w.Config.InstanceID, AllowedOrigins: w.Config.Public.AllowedOrigins, Ready: w.Ready,
		}),
		ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	serverErr, workerErr := make(chan error, 1), make(chan error, 1)
	go func() { serverErr <- srv.ListenAndServe() }()
	go func() { workerErr <- w.Run(ctx) }()
	var result error
	workerExited := false
	select {
	case <-ctx.Done():
	case result = <-serverErr:
	case result = <-workerErr:
		workerExited = true
	}
	cancel()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	result = errors.Join(result, srv.Shutdown(shutdownCtx))
	stop()
	if !workerExited {
		result = errors.Join(result, <-workerErr)
	}
	return result
}
