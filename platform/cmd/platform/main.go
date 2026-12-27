// Command platform is the AMDL Platform server and its operator CLI.
//
// Subcommands:
//
//	serve            run the HTTP API, scheduler and workers (default)
//	migrate          apply pending migrations and exit
//	backup           take a consistent metadata snapshot
//	restore-check    validate a backup in isolation
//	seed-fixture     load a synthetic demo catalog (development/test only)
//	create-owner     bootstrap the first owner account
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/app"
	"github.com/kadirjohn/amdl-platform/internal/backup"
	"github.com/kadirjohn/amdl-platform/internal/config"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/seed"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
		args = args[1:]
	}
	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		fmt.Print(usage)
		return nil
	}
	switch cmd {
	case "serve":
		if len(args) > 0 && args[0] == "--healthcheck" {
			return healthcheck()
		}
		return serve()
	case "migrate":
		return migrate()
	case "backup":
		return backupCmd(args)
	case "restore-check":
		return restoreCheckCmd(args)
	case "seed-fixture":
		return seedCmd()
	case "create-owner":
		return createOwnerCmd()
	default:
		fmt.Print(usage)
		return fmt.Errorf("unknown command %q", cmd)
	}
}

const usage = `platform — AMDL Platform server

usage:
  platform serve                    run the API, scheduler and workers (default)
  platform migrate                  apply pending migrations and exit
  platform backup [--kind manual]   take a metadata snapshot
  platform restore-check --id ID    validate a backup in isolation
  platform seed-fixture             load the synthetic demo catalog (non-production)
  platform create-owner             create the first owner from PLATFORM_BOOTSTRAP_OWNER_*

configuration is read from PLATFORM_* environment variables (see .env.example).
`

func loadConfig() (config.Config, *slog.Logger, error) {
	cfg, err := config.Load()
	if err != nil {
		return cfg, nil, err
	}
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	return cfg, logger, nil
}

// healthcheck probes the local /healthz endpoint and exits non-zero when unhealthy.
// It runs inside the same image, so containers need no curl/wget.
func healthcheck() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	host := cfg.Listen
	if host == "" {
		host = "127.0.0.1:8080"
	}
	if i := strings.LastIndex(host, ":"); i >= 0 && (host[:i] == "0.0.0.0" || host[:i] == "[::]") {
		host = "127.0.0.1" + host[i:]
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + host + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz status %d", resp.StatusCode)
	}
	return nil
}

func serve() error {
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a, err := app.New(ctx, cfg, logger)
	if err != nil {
		return err
	}
	return a.Run(ctx)
}

func migrate() error {
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	d, res, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return err
	}
	defer d.Close()
	logger.Info("migrations", "applied", res.Applied, "version", res.Version)
	return nil
}

func backupCmd(args []string) error {
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	kind := "manual"
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--kind" {
			kind = args[i+1]
		}
	}
	d, _, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return err
	}
	defer d.Close()
	svc, err := backup.NewService(d, cfg.BackupDir, "cli")
	if err != nil {
		return err
	}
	svc.Passphrase = cfg.BackupPassphrase
	run, err := svc.Create(context.Background(), kind, "cli")
	if err != nil {
		return err
	}
	logger.Info("backup complete", "id", run.ID, "sha256", run.Checksum, "bytes", run.Bytes)
	return nil
}

func restoreCheckCmd(args []string) error {
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	var id string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--id" {
			id = args[i+1]
		}
	}
	if id == "" {
		return errors.New("restore-check requires --id")
	}
	d, _, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return err
	}
	defer d.Close()
	svc, err := backup.NewService(d, cfg.BackupDir, "cli")
	if err != nil {
		return err
	}
	svc.Passphrase = cfg.BackupPassphrase
	report, err := svc.RestoreCheck(context.Background(), domain.BackupID(id))
	if err != nil {
		return err
	}
	out, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(out))
	if !report.OK {
		return errors.New("restore check failed")
	}
	return nil
}

func seedCmd() error {
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Env == config.EnvProduction {
		return errors.New("seed-fixture is disabled in production")
	}
	d, _, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return err
	}
	defer d.Close()
	n, err := seed.Fixture(context.Background(), d)
	if err != nil {
		return err
	}
	logger.Info("fixture catalog seeded", "tracks", n)
	return nil
}

func createOwnerCmd() error {
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	d, _, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return err
	}
	defer d.Close()
	created, err := seed.CreateOwner(context.Background(), d, cfg.BootstrapOwnerUser, cfg.BootstrapOwnerPassword)
	if err != nil {
		return err
	}
	if created {
		logger.Info("owner created", "username", cfg.BootstrapOwnerUser)
	} else {
		logger.Info("owner already exists; nothing to do")
	}
	return nil
}

var _ = time.Second
