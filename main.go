package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// version задаётся при сборке через -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var (
		apiURL      = flag.String("api.url", "https://mineguard.pro/api/v1", "MineGuard API base URL")
		apiToken    = flag.String("api.token", "", "MineGuard API bearer token (mg_...)")
		networkName = flag.String("network.name", "", "Optional network name; empty = first network")
		listenAddr  = flag.String("web.listen-address", ":9482", "Address to listen on")
		refresh     = flag.Duration("refresh", 30*time.Second, "Base cache refresh interval")
		fullDiag    = flag.Bool("full.diagnostics", false, "Enable full self-diagnostics (needs write scope)")
		showVersion = flag.Bool("version", false, "Print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("mineguard-exporter %s\n", version)
		os.Exit(0)
	}

	// Токен можно задать флагом -api.token (приоритет) или переменной окружения
	// MINEGUARD_TOKEN. Флаг имеет приоритет над переменной окружения.
	token := *apiToken
	if token == "" {
		token = os.Getenv("MINEGUARD_TOKEN")
	}
	if token == "" {
		log.Fatal("api.token is required (use -api.token or MINEGUARD_TOKEN)")
	}

	client := NewClient(*apiURL, token)

	c := NewCollector(client, *networkName, *refresh, *fullDiag)

	prometheus.MustRegister(c)
	http.Handle("/metrics", promhttp.Handler())
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><body><a href="/metrics">metrics</a></body></html>`))
	})

	log.Printf("mineguard-exporter listening on %s", *listenAddr)
	log.Fatal(http.ListenAndServe(*listenAddr, nil))
}
