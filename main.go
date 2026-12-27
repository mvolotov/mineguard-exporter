package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// version задаётся при сборке через -ldflags "-X main.version=...".
var version = "dev"

// validateAPIKey проверяет, что ключ похож на валидный ключ MineGuard:
// префикс mg_ и 32 символа после него (итого 36). Возвращает ошибку с
// подсказкой, если формат не сходится — чаще всего ключ был обрезан при
// копировании или в него попали лишние символы/пробелы.
func validateAPIKey(token string) error {
	const prefix = "mg_"
	const payloadLen = 32
	if !strings.HasPrefix(token, prefix) {
		return fmt.Errorf("expected prefix %q, got %q (copy the full key from the MineGuard \"API keys\" page)", prefix, token[:min(len(token), 8)])
	}
	payload := token[len(prefix):]
	if len(payload) != payloadLen {
		return fmt.Errorf("key payload is %d chars, want %d (the key looks truncated — copy it again from the dashboard)", len(payload), payloadLen)
	}
	for _, r := range payload {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return fmt.Errorf("key contains unexpected character %q; make sure there are no spaces or newlines around it", r)
		}
	}
	return nil
}

func main() {
	var (
		apiURL      = flag.String("api.url", "https://mineguard.pro/api/v1", "MineGuard API base URL")
		apiToken    = flag.String("api.token", "", "MineGuard API key (mg_ + 32 chars); from the \"API keys\" dashboard page")
		apiTimeout  = flag.Duration("api.timeout", 15*time.Second, "Timeout for each MineGuard API request")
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

	// Ключ MineGuard имеет формат mg_ + 32 символа (итого 36). Заранее
	// проверяем очевидные ошибки (лишние пробелы, обрезанный ключ), чтобы
	// вместо загадочного 401 "Invalid API key format" сразу увидеть причину.
	if err := validateAPIKey(token); err != nil {
		log.Fatalf("invalid api.token: %v", err)
	}

	client := NewClient(*apiURL, token, *apiTimeout)

	c := NewCollector(client, *networkName, *refresh, *fullDiag)
	c.Start()
	defer c.Stop()

	prometheus.MustRegister(c)
	http.Handle("/metrics", promhttp.Handler())
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><body><a href="/metrics">metrics</a></body></html>`))
	})

	log.Printf("mineguard-exporter listening on %s", *listenAddr)
	log.Fatal(http.ListenAndServe(*listenAddr, nil))
}
