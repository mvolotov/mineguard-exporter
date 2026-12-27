package main

import (
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ---- API data types ----

type Network struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	IsActive bool   `json:"is_active"`
}

type networksResp struct {
	Data []Network `json:"data"`
}

type healthResp struct {
	Data struct {
		Backends []struct {
			ID        int  `json:"id"`
			IsHealthy bool `json:"is_healthy"`
			LatencyMs int  `json:"latency_ms"`
		} `json:"backends"`
		Nodes struct {
			De struct{ Available bool }  `json:"de"`
			Ru *struct{ Available bool } `json:"ru"`
		} `json:"nodes"`
	} `json:"data"`
}

type backendsResp struct {
	Data []struct {
		ID            int    `json:"id"`
		Name          string `json:"name"`
		IP            string `json:"ip"`
		Port          int    `json:"port"`
		Protocol      string `json:"protocol"`
		IsPrimary     bool   `json:"is_primary"`
		Status        string `json:"status"`
		ProxyProtocol bool   `json:"proxy_protocol"`
	} `json:"data"`
}

type diagnosticsResp struct {
	Data []struct {
		Location        string `json:"location"`
		Country         string `json:"country"`
		IP              string `json:"ip"`
		APIOk           bool   `json:"api_ok"`
		BackendsTotal   int    `json:"backends_total"`
		BackendsHealthy int    `json:"backends_healthy"`
	} `json:"data"`
}

type playersResp struct {
	Data struct {
		Count int `json:"count"`
		P50Ms int `json:"p50_ms"`
		P90Ms int `json:"p90_ms"`
	} `json:"data"`
}

type statsResp struct {
	Data struct {
		UniquePlayers    int   `json:"unique_players"`
		PeakPlayers      int   `json:"peak_players"`
		AttacksMitigated int   `json:"attacks_mitigated"`
		TotalBandwidth   int64 `json:"total_bandwidth"`
		BlockedStats     struct {
			Rejected int `json:"rejected"`
			Accepted int `json:"accepted"`
		} `json:"blocked_stats"`
	} `json:"data"`
}

type bandwidthResp struct {
	Data []struct {
		Date       string `json:"date"`
		BytesIn    int64  `json:"bytes_in"`
		BytesOut   int64  `json:"bytes_out"`
		TotalBytes int64  `json:"total_bytes"`
	} `json:"data"`
}

type fullDiagnosticsResp struct {
	Data struct {
		NetworkActive bool `json:"network_active"`
		PlayerPing    struct {
			P50Ms int `json:"p50_ms"`
			P90Ms int `json:"p90_ms"`
			Count int `json:"count"`
		} `json:"player_ping"`
		Nodes []struct {
			Country     string `json:"country"`
			NodeHealthy bool   `json:"node_healthy"`
			APIOk       bool   `json:"api_ok"`
			Backends    []struct {
				Address   string `json:"address"`
				Healthy   bool   `json:"healthy"`
				LatencyMs int    `json:"latency_ms"`
			} `json:"backends"`
		} `json:"nodes"`
	} `json:"data"`
}

// ---- Collector ----

type collector struct {
	client      *Client
	networkName string
	refresh     time.Duration
	fullDiag    bool

	mu        sync.Mutex
	cache     map[string]cachedEntry
	inFlight  map[string]*sync.Mutex
	networkID int
}

type cachedEntry struct {
	value     interface{}
	timestamp time.Time
}

// baseTTL возвращает интервал обновления для «быстрых» метрик: если задан
// -refresh, он переопределяет дефолтный интервал, иначе используется fallback.
func (c *collector) baseTTL(fallback time.Duration) time.Duration {
	if c.refresh > 0 {
		return c.refresh
	}
	return fallback
}

func NewCollector(client *Client, networkName string, refresh time.Duration, fullDiag bool) *collector {
	return &collector{
		client:      client,
		networkName: networkName,
		refresh:     refresh,
		fullDiag:    fullDiag,
		cache:       make(map[string]cachedEntry),
		inFlight:    make(map[string]*sync.Mutex),
	}
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	// метрики создаются динамически через MustNewConstMetric,
	// поэтому Describe можно оставить пустым (unchecked collector).
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	start := time.Now()
	ok := 1.0

	c.ensureNetworkID()
	if c.networkID == 0 {
		ok = 0
	}

	if c.networkID != 0 {
		c.collectHealth(ch)
		c.collectDiagnostics(ch)
		c.collectPlayers(ch)
		c.collectStats(ch)
		c.collectBandwidth(ch)
		c.collectBackends(ch)
		if c.fullDiag {
			c.collectFullDiagnostics(ch)
		}
	}

	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_scrape_duration_seconds", "Duration of the last scrape.", nil, nil),
		prometheus.GaugeValue, time.Since(start).Seconds())
	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_up", "Whether the MineGuard API scrape succeeded.", nil, nil),
		prometheus.GaugeValue, ok)
}

func (c *collector) getCached(key string, ttl time.Duration, fetch func() (interface{}, error)) (interface{}, error) {
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.timestamp) < ttl {
		c.mu.Unlock()
		return e.value, nil
	}
	// Блокировка на конкретный ключ: параллельные скрейпы одного и того же
	// эндпоинта не будут одновременно дёргать API, а разные ключи — наоборот,
	// не блокируют друг друга (например, медленная самодиагностика не мешает
	// сбору остальных метрик).
	kl, ok := c.inFlight[key]
	if !ok {
		kl = &sync.Mutex{}
		c.inFlight[key] = kl
	}
	kl.Lock()
	c.mu.Unlock()

	defer kl.Unlock()

	// Пока ждали блокировку, другой вызов мог уже заполнить кэш.
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.timestamp) < ttl {
		c.mu.Unlock()
		return e.value, nil
	}
	c.mu.Unlock()

	v, err := fetch()
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.cache[key] = cachedEntry{value: v, timestamp: time.Now()}
	c.mu.Unlock()
	return v, nil
}

func (c *collector) ensureNetworkID() {
	c.mu.Lock()
	if c.networkID != 0 {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	var resp networksResp
	if err := c.client.get("/networks", &resp); err != nil {
		log.Printf("failed to list networks: %v", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range resp.Data {
		if c.networkName == "" || n.Name == c.networkName {
			c.networkID = n.ID
			log.Printf("selected network id=%d name=%q", n.ID, n.Name)
			return
		}
	}
}

func (c *collector) collectHealth(ch chan<- prometheus.Metric) {
	v, err := c.getCached("health", c.baseTTL(30*time.Second), func() (interface{}, error) {
		var r healthResp
		err := c.client.get("/monitoring/health", &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(healthResp)
	for _, b := range r.Data.Backends {
		l := prometheus.Labels{"backend_id": strconv.Itoa(b.ID)}
		healthy := 0.0
		if b.IsHealthy {
			healthy = 1.0
		}
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_backend_healthy", "Backend health as seen by MineGuard.", nil, l),
			prometheus.GaugeValue, healthy)
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_backend_latency_ms", "Backend latency in ms.", nil, l),
			prometheus.GaugeValue, float64(b.LatencyMs))
	}
}

func (c *collector) collectDiagnostics(ch chan<- prometheus.Metric) {
	v, err := c.getCached("diagnostics", c.baseTTL(30*time.Second), func() (interface{}, error) {
		var r diagnosticsResp
		err := c.client.get(fmt.Sprintf("/networks/%d/diagnostics", c.networkID), &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(diagnosticsResp)
	for _, d := range r.Data {
		l := prometheus.Labels{"country": d.Country, "location": d.Location, "ip": d.IP}
		apiOK := 0.0
		if d.APIOk {
			apiOK = 1.0
		}
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_node_api_ok", "Filter node API status.", nil, l),
			prometheus.GaugeValue, apiOK)
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_node_backends_healthy", "Healthy backends per filter node.", nil, l),
			prometheus.GaugeValue, float64(d.BackendsHealthy))
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_node_backends_total", "Total backends per filter node.", nil, l),
			prometheus.GaugeValue, float64(d.BackendsTotal))
	}
}

func (c *collector) collectPlayers(ch chan<- prometheus.Metric) {
	v, err := c.getCached("players", c.baseTTL(15*time.Second), func() (interface{}, error) {
		var r playersResp
		err := c.client.get(fmt.Sprintf("/networks/%d/players", c.networkID), &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(playersResp)
	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_players_online", "Currently online players.", nil, nil),
		prometheus.GaugeValue, float64(r.Data.Count))
	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_players_p50_ms", "Player ping p50 in ms.", nil, nil),
		prometheus.GaugeValue, float64(r.Data.P50Ms))
	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_players_p90_ms", "Player ping p90 in ms.", nil, nil),
		prometheus.GaugeValue, float64(r.Data.P90Ms))
}

func (c *collector) collectStats(ch chan<- prometheus.Metric) {
	v, err := c.getCached("stats", 5*time.Minute, func() (interface{}, error) {
		var r statsResp
		err := c.client.get(fmt.Sprintf("/networks/%d/stats?timeframe=24h", c.networkID), &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(statsResp)
	g := func(name, help string, val float64) {
		ch <- prometheus.MustNewConstMetric(prometheus.NewDesc(name, help, nil, nil), prometheus.GaugeValue, val)
	}
	g("mineguard_unique_players", "Unique players (24h).", float64(r.Data.UniquePlayers))
	g("mineguard_peak_players", "Peak players (24h).", float64(r.Data.PeakPlayers))
	g("mineguard_attacks_mitigated", "Attacks mitigated (24h).", float64(r.Data.AttacksMitigated))
	g("mineguard_total_bandwidth_bytes", "Total bandwidth (24h).", float64(r.Data.TotalBandwidth))
	g("mineguard_blocked_rejected", "Blocked/rejected (24h).", float64(r.Data.BlockedStats.Rejected))
	g("mineguard_blocked_accepted", "Blocked/accepted (24h).", float64(r.Data.BlockedStats.Accepted))
}

func (c *collector) collectBandwidth(ch chan<- prometheus.Metric) {
	v, err := c.getCached("bandwidth", 10*time.Minute, func() (interface{}, error) {
		var r bandwidthResp
		err := c.client.get(fmt.Sprintf("/networks/%d/bandwidth?days=30", c.networkID), &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(bandwidthResp)
	for _, d := range r.Data {
		l := prometheus.Labels{"date": d.Date}
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_bandwidth_bytes_in", "Daily bytes in.", nil, l),
			prometheus.GaugeValue, float64(d.BytesIn))
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_bandwidth_bytes_out", "Daily bytes out.", nil, l),
			prometheus.GaugeValue, float64(d.BytesOut))
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_bandwidth_total_bytes", "Daily total bytes.", nil, l),
			prometheus.GaugeValue, float64(d.TotalBytes))
	}
}

func (c *collector) collectFullDiagnostics(ch chan<- prometheus.Metric) {
	v, err := c.getCached("fulldiag", 60*time.Second, func() (interface{}, error) {
		var r fullDiagnosticsResp
		err := c.client.post(fmt.Sprintf("/networks/%d/diagnostics/run", c.networkID), &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(fullDiagnosticsResp)
	active := 0.0
	if r.Data.NetworkActive {
		active = 1.0
	}
	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_network_active", "Whether the network is active.", nil, nil),
		prometheus.GaugeValue, active)
	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc("mineguard_player_ping_median_ms", "Median player ping from full diagnostics.", nil, nil),
		prometheus.GaugeValue, float64(r.Data.PlayerPing.P50Ms))
	// API может вернуть один и тот же бэкенд несколько раз (под разными
	// странами или в дублирующихся нодах). Так как метрики ключуются только
	// по {country, address} / {country}, одинаковые наборы label'ов приводят
	// к ошибке «collected before with the same name and label values».
	// Дедуплицируем по набору label'ов перед отправкой.
	seenNodes := make(map[string]struct{})
	seenBackends := make(map[string]struct{})
	for _, n := range r.Data.Nodes {
		nodeKey := n.Country
		if _, dup := seenNodes[nodeKey]; !dup {
			seenNodes[nodeKey] = struct{}{}
			l := prometheus.Labels{"country": n.Country}
			healthy := 0.0
			if n.NodeHealthy {
				healthy = 1.0
			}
			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc("mineguard_node_healthy", "Node health (full diagnostics).", nil, l),
				prometheus.GaugeValue, healthy)
		}
		for _, b := range n.Backends {
			backendKey := n.Country + "\x00" + b.Address
			if _, dup := seenBackends[backendKey]; dup {
				continue
			}
			seenBackends[backendKey] = struct{}{}
			bl := prometheus.Labels{"country": n.Country, "address": b.Address}
			bh := 0.0
			if b.Healthy {
				bh = 1.0
			}
			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc("mineguard_node_backend_healthy", "Backend health per node.", nil, bl),
				prometheus.GaugeValue, bh)
			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc("mineguard_node_backend_latency_ms", "Backend latency per node.", nil, bl),
				prometheus.GaugeValue, float64(b.LatencyMs))
		}
	}
}

func (c *collector) collectBackends(ch chan<- prometheus.Metric) {
	v, err := c.getCached("backends", 10*time.Minute, func() (interface{}, error) {
		var r backendsResp
		err := c.client.get(fmt.Sprintf("/networks/%d/backends", c.networkID), &r)
		return r, err
	})
	if err != nil {
		return
	}
	r := v.(backendsResp)
	for _, b := range r.Data {
		isPrimary := 0.0
		if b.IsPrimary {
			isPrimary = 1.0
		}
		l := prometheus.Labels{
			"backend_id": strconv.Itoa(b.ID),
			"name":       b.Name,
			"ip":         b.IP,
			"port":       strconv.Itoa(b.Port),
			"protocol":   b.Protocol,
			"status":     b.Status,
			"is_primary": strconv.FormatBool(b.IsPrimary),
		}
		// info-метрика: всегда 1, вся информация в label'ах
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_backend_info", "Static info about a MineGuard backend.", nil, l),
			prometheus.GaugeValue, 1)
		// отдельно is_primary как удобный числовой признак
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc("mineguard_backend_is_primary", "Whether the backend is primary.", nil,
				prometheus.Labels{"backend_id": strconv.Itoa(b.ID), "name": b.Name}),
			prometheus.GaugeValue, isPrimary)
	}
}
