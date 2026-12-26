package main

import (
    "flag"
    "log"
    "net/http"
    "time"

    "github.com/prometheus/client_golang/prometheus"
    "github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
    var (
        apiURL       = flag.String("api.url", "https://mineguard.pro/api/v1", "MineGuard API base URL")
        apiToken     = flag.String("api.token", "", "MineGuard API bearer token (mg_...)")
        networkName  = flag.String("network.name", "", "Optional network name; empty = first network")
        listenAddr   = flag.String("web.listen-address", ":9482", "Address to listen on")
        refresh      = flag.Duration("refresh", 30*time.Second, "Base cache refresh interval")
        fullDiag     = flag.Bool("full.diagnostics", false, "Enable full self-diagnostics (needs write scope)")
    )
    flag.Parse()

    if *apiToken == "" {
        log.Fatal("api.token is required (use -api.token or MINEGUARD_TOKEN)")
    }

    client := NewClient(*apiURL, *apiToken)
    c := NewCollector(client, *networkName, *refresh, *fullDiag)

    prometheus.MustRegister(c)
    http.Handle("/metrics", promhttp.Handler())
    http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
        w.Write([]byte(`<html><body><a href="/metrics">metrics</a></body></html>`))
    })

    log.Printf("mineguard-exporter listening on %s", *listenAddr)
    log.Fatal(http.ListenAndServe(*listenAddr, nil))
}
