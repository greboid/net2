package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/csmith/envflag/v2"
	"github.com/csmith/slogflags"
	"github.com/greboid/net2/api"
	"github.com/greboid/net2/config"
	"github.com/greboid/net2/net2"
	"github.com/samber/lo"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

var (
	configFile = flag.String("config", "./config.yml", "Path to the config file")
)

func main() {
	envflag.Parse()
	logger := slogflags.Logger(slogflags.WithSetDefault(true))
	loadedConfig, err := config.LoadConfig(*configFile)
	if err != nil {
		slog.Error("Unable to load config", "error", err)
		os.Exit(1)
	}
	sites := net2.GetSites(loadedConfig, logger)
	run(sites, loadedConfig.APIPort, logger)
}

func run(sites []*net2.Site, apiPort int, logger *slog.Logger) {
	slog.Info("Starting net2 proxy")
	slog.Info("Loaded sites", "Sites", strings.Join(lo.Map(sites, func(item *net2.Site, index int) string {
		return fmt.Sprintf("%s", item.Name)
	}), ","))
	siteManager := &net2.SiteManager{Logger: logger}
	err := siteManager.Start(sites)
	if err != nil {
		slog.Error("Unable to start sites", "error", err)
		os.Exit(1)
	}
	ws := api.Server{
		Sites: siteManager,
	}
	ws.Init(apiPort, ws.GetRoutes())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = ws.Run(ctx); err != nil {
		slog.Error("error running web server", "error", err)
	}
	slog.Info("Exiting.")
}
