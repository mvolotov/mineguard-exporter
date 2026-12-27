package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// TestCollectFullDiagnosticsDedup проверяет, что при дублирующихся нодах и
// бэкендах collectFullDiagnostics не отдаёт одинаковые наборы label'ов
// (иначе Prometheus падает с ошибкой «collected before with the same name
// and label values»).
func TestCollectFullDiagnosticsDedup(t *testing.T) {
	// Поддельный API возвращает:
	//  - ноду RU с IP 185.1.1.1 дважды (дубль) — должна схлопнуться в одну;
	//  - бэкенд 45.132.178.151:25565 дважды внутри одной ноды (неразличимы
	//    по label'ам) — должен схлопнуться в один;
	//  - ноду DE с тем же адресом бэкенда, но другим IP ноды — отдельный семпл.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":{
			"network_active": true,
			"player_ping": {"p50_ms": 40, "p90_ms": 90, "count": 5},
			"nodes": [
				{"country":"RU","ip":"185.1.1.1","node_healthy":true,"api_ok":true,
				 "bedrock":{"ok":true,"latency_ms":21},"backends":[
					{"address":"45.132.178.151:25565","healthy":true,"latency_ms":2},
					{"address":"45.132.178.151:25565","healthy":true,"latency_ms":3}
				]},
				{"country":"RU","ip":"185.1.1.1","node_healthy":true,"api_ok":true,"backends":[
					{"address":"45.132.178.151:25565","healthy":true,"latency_ms":2}
				]},
				{"country":"RU","ip":"185.1.1.2","node_healthy":true,"api_ok":true,"backends":[
					{"address":"45.132.178.151:25565","healthy":true,"latency_ms":5}
				]},
				{"country":"DE","ip":"203.0.113.1","node_healthy":true,"api_ok":true,"backends":[
					{"address":"45.132.178.151:25565","healthy":true,"latency_ms":46}
				]}
			]
		}}`))
	}))
	defer srv.Close()

	c := NewCollector(NewClient(srv.URL, "mg_test", 0), "", 0, true)
	c.mu.Lock()
	c.networkID = 1 // ID сети задаём напрямую, минуя refreshNetworkID
	c.mu.Unlock()

	// Заполняем кэш через фоновое обновление (refreshAll).
	c.refreshAll()

	// Собираем через Registry: если бы в канал ушли одинаковые наборы
	// label'ов, Gather вернул бы ошибку дублирования.
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)

	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather returned error (duplicate metrics): %v", err)
	}
	// Проверяем, что ноды считаются по IP (3 уникальных IP: 185.1.1.1,
	// 185.1.1.2, 203.0.113.1), а не по стране (было бы 2).
	count := 0
	for _, mf := range mfs {
		if mf.GetName() == "mineguard_node_healthy" {
			count += len(mf.GetMetric())
		}
	}
	if count != 3 {
		t.Fatalf("expected 3 unique nodes by IP, got %d", count)
	}
}
