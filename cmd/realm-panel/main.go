// realm-panel: one program for both roles. With "role": "panel" it runs the
// website and keeps the DNS records; with "role": "agent" it runs on a
// forwarding server and drives the local gost.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"realmpanel/internal/app"
)

func main() {
	cfgPath := flag.String("config", "/etc/realm-panel/config.json", "config file")
	checkDB := flag.Bool("check-db", false, "panel: connect to the database, create tables, print status and exit")
	flag.Parse()
	log.SetFlags(0)
	cfg, err := app.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.Role == "agent" {
		ag, err := app.NewAgent(cfg)
		if err != nil {
			log.Fatal(err)
		}
		if err := ag.Run(ctx); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *checkDB {
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err := app.CheckDB(cctx, cfg); err != nil {
			log.Fatal(err)
		}
		return
	}
	a, err := app.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	if err := a.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
