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

type backend struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	DomainName    string `json:"domain_name"`
	IP            string `json:"ip"`
	Port          int    `json:"port"`
	Protocol      string `json:"protocol"`
	IsPrimary     bool   `json:"is_primary"`
	Status        string `json:"status"`
	ProxyProtocol bool   `json:"proxy_protocol"`
}

type backendsResp struct {
	Data []backend `json:"data"`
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
			IP          string `json:"ip"`
			IsNew       bool   `json:"is_new"`
			NodeHealthy bool   `json:"node_healthy"`
			APIOk       bool   `json:"api_ok"`
			Backends    []struct {
				Address   string `json:"address"`
				Healthy   bool   `json:"healthy"`
				LatencyMs int    `json:"latency_ms"`
			} `json:"backends"`
			Bedrock *struct {
				Ok        bool `json:"ok"`
				LatencyMs int  `json:"latency_ms"`
			} `json:"bedrock"`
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
	stop      chan struct{}
	wg        sync.WaitGroup
}

type cachedEntry struct {
	value     interface{}
	timestamp time.Time
}

// baseTTL возвращает интервал обновления для метрики. Если задан -refresh,
// он может только УВЕЛИЧИТЬ интервал (но не уменьшить) — это гарантирует,
// что «быстрые» эндпоинты никогда не дёргаются чаще их безопасного минимума,
// и мы не упираемся в rate limit API (например, самодиагностика — 12 req/min).
func (c *collector) baseTTL(fallback time.Duration) time.Duration {
	if c.refresh > fallback {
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
		stop:        make(chan struct{}),
	}
}

// Start запускает фоновый цикл обновления: периодически (каждый refresh,
// но не реже 5 секунд) дёргает API и складывает результат в кэш. Скрейп
// Prometheus при этом только читает кэш и никогда не блокируется на HTTP —
// это исключает таймауты скрейпа, когда API MineGuard медленный/недоступен.
func (c *collector) Start() {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		interval := c.refresh
		if interval < 5*time.Second {
			interval = 5 * time.Second
		}
		// Первый проход сразу, чтобы данные появились как можно скорее.
		c.refreshAll()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				c.refreshAll()
			case <-c.stop:
				return
			}
		}
	}()
}

// Stop останавливает фоновый цикл обновления.
func (c *collector) Stop() {
	close(c.stop)
	c.wg.Wait()
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	// метрики создаются динамически через MustNewConstMetric,
	// поэтому Describe можно оставить пустым (unchecked collector).
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	start := time.Now()
	ok := 1.0

	networkID := c.getNetworkID()
	if networkID == 0 {
		ok = 0
	}

	if networkID != 0 {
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

// getCached возвращает значение из кэша. Если запись есть — она возвращается
// даже когда уже «протухла» (последнее известное значение): так скрейп всегда
// отдаёт стабильное количество семплов, а не теряет метрики, пока фоновый
// запрос к API ещё не завершился. Ошибка возвращается только если данных нет
// вообще (самый первый скрейп до первого ответа API). TTL здесь не важен —
// он управляет лишь частотой фоновых запросов (см. fetch), а не чтением.
func (c *collector) getCached(key string, ttl time.Duration, fetch func() (interface{}, error)) (interface{}, error) {
	_ = fetch
	_ = ttl
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.cache[key]; ok {
		return e.value, nil
	}
	return nil, errNoCache
}

var errNoCache = fmt.Errorf("no cached data")

// fetch выполняет запрос к API и кладёт результат в кэш, но только если
// запись с ключом key ещё не актуальна (свежее ttl). Это защищает от
// превышения rate limit API: каждый эндпоинт дёргается не чаще своего TTL,
// даже если фоновый цикл тикает чаще.
func (c *collector) fetch(key string, ttl time.Duration, do func() (interface{}, error)) {
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.timestamp) < ttl {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	kl, ok := c.inFlight[key]
	if !ok {
		kl = &sync.Mutex{}
		c.inFlight[key] = kl
	}
	kl.Lock()
	defer kl.Unlock()

	// Пока ждали блокировку, другой вызов мог уже заполнить кэш.
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.timestamp) < ttl {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	v, err := do()
	if err != nil {
		log.Printf("refresh %s failed: %v", key, err)
		return
	}
	c.mu.Lock()
	c.cache[key] = cachedEntry{value: v, timestamp: time.Now()}
	c.mu.Unlock()
}

// refreshAll обновляет networkID и все метрики в фоне. Каждый эндпоинт
// обновляется только если его кэш устарел (см. fetch), поэтому вызовы
// refreshAll можно делать часто без риска упереться в rate limit.
func (c *collector) refreshAll() {
	c.refreshNetworkID()
	id := c.getNetworkID()
	if id == 0 {
		return
	}
	// Запросы последовательные, но это не блокирует скрейп — он читает только
	// кэш. TTL каждого эндпоинта совпадает с тем, что используется в
	// collect-методах при чтении кэша.
	c.fetch("health", c.baseTTL(30*time.Second), func() (interface{}, error) {
		var r healthResp
		err := c.client.get("/monitoring/health", &r)
		return r, err
	})
	c.fetch("diagnostics", c.baseTTL(30*time.Second), func() (interface{}, error) {
		var r diagnosticsResp
		err := c.client.get(fmt.Sprintf("/networks/%d/diagnostics", id), &r)
		return r, err
	})
	c.fetch("players", c.baseTTL(15*time.Second), func() (interface{}, error) {
		var r playersResp
		err := c.client.get(fmt.Sprintf("/networks/%d/players", id), &r)
		return r, err
	})
	c.fetch("stats", 5*time.Minute, func() (interface{}, error) {
		var r statsResp
		err := c.client.get(fmt.Sprintf("/networks/%d/stats?timeframe=24h", id), &r)
		return r, err
	})
	c.fetch("bandwidth", 10*time.Minute, func() (interface{}, error) {
		var r bandwidthResp
		err := c.client.get(fmt.Sprintf("/networks/%d/bandwidth?days=30", id), &r)
		return r, err
	})
	c.fetch("backends", 10*time.Minute, func() (interface{}, error) {
		var r backendsResp
		err := c.client.get(fmt.Sprintf("/networks/%d/backends", id), &r)
		return r, err
	})
	if c.fullDiag {
		c.fetch("fulldiag", 60*time.Second, func() (interface{}, error) {
			var r fullDiagnosticsResp
			err := c.client.post(fmt.Sprintf("/networks/%d/diagnostics/run", id), &r)
			return r, err
		})
	}
}

func (c *collector) refreshNetworkID() {
	c.mu.Lock()
	already := c.networkID
	c.mu.Unlock()
	if already != 0 {
		return
	}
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

func (c *collector) getNetworkID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.networkID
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
		l := prometheus.Labels{"backend_id": strconv.Itoa(b.ID), "name": c.backendName(b.ID)}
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

// backendName возвращает имя бэкенда по ID из кэша /networks/{id}/backends.
// /monitoring/health отдаёт только id (без name), поэтому имя подтягивается
// отдельно. Если данных ещё нет или бэкенд не найден — возвращает пустую строку.
func (c *collector) backendName(id int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache["backends"]
	if !ok {
		return ""
	}
	r, ok := e.value.(backendsResp)
	if !ok {
		return ""
	}
	for _, b := range r.Data {
		if b.ID == id {
			return backendLabel(b)
		}
	}
	return ""
}

// backendLabel возвращает человекочитаемое имя бэкенда. API отдаёт
// domain_name (например, asteria-mc.ru); поля name может не быть, поэтому
// предпочитаем domain_name, а name оставляем как fallback.
func backendLabel(b backend) string {
	if b.DomainName != "" {
		return b.DomainName
	}
	return b.Name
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
	// странами или в дублирующихся нодах). Нода идентифицируется IP
	// (у каждой фильтр-ноды уникальный IP), бэкенд — IP ноды + адрес.
	// Дедуплицируем по этим ключам перед отправкой, чтобы не получить
	// одинаковые наборы label'ов (иначе Prometheus упадёт с ошибкой
	// «collected before with the same name and label values»).
	seenNodes := make(map[string]struct{})
	seenBackends := make(map[string]struct{})
	for _, n := range r.Data.Nodes {
		nodeKey := n.IP
		if nodeKey == "" {
			nodeKey = n.Country
		}
		if _, dup := seenNodes[nodeKey]; !dup {
			seenNodes[nodeKey] = struct{}{}
			l := prometheus.Labels{"country": n.Country, "ip": n.IP}
			healthy := 0.0
			if n.NodeHealthy {
				healthy = 1.0
			}
			apiOK := 0.0
			if n.APIOk {
				apiOK = 1.0
			}
			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc("mineguard_node_healthy", "Node health (full diagnostics).", nil, l),
				prometheus.GaugeValue, healthy)
			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc("mineguard_node_api_ok_full", "Node API reachability (full diagnostics).", nil, l),
				prometheus.GaugeValue, apiOK)
			// Bedrock-пинг ноды (может отсутствовать для Java-only сетей).
			if n.Bedrock != nil {
				bedrockOK := 0.0
				if n.Bedrock.Ok {
					bedrockOK = 1.0
				}
				ch <- prometheus.MustNewConstMetric(
					prometheus.NewDesc("mineguard_node_bedrock_ok", "Node Bedrock reachability (full diagnostics).", nil, l),
					prometheus.GaugeValue, bedrockOK)
				ch <- prometheus.MustNewConstMetric(
					prometheus.NewDesc("mineguard_node_bedrock_latency_ms", "Node Bedrock ping latency in ms (full diagnostics).", nil, l),
					prometheus.GaugeValue, float64(n.Bedrock.LatencyMs))
			}
		}
		for _, b := range n.Backends {
			// Бэкенд идентифицируется IP ноды + адресом: одна и та же нода может
			// отдавать один адрес несколько раз (несколько бэкенд-конфигов на
			// одном IP), и по label'ам их не различить — оставляем первый.
			backendKey := nodeKey + "\x00" + b.Address
			if _, dup := seenBackends[backendKey]; dup {
				continue
			}
			seenBackends[backendKey] = struct{}{}
			bl := prometheus.Labels{"country": n.Country, "ip": n.IP, "address": b.Address}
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
			"name":       backendLabel(b),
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
				prometheus.Labels{"backend_id": strconv.Itoa(b.ID), "name": backendLabel(b)}),
			prometheus.GaugeValue, isPrimary)
	}
}
