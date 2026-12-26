# mineguard-exporter

Prometheus-экспортер для [MineGuard](https://mineguard.pro/) — сервиса защиты
Minecraft-серверов от DDoS. Экспортер собирает метрики из публичного API
MineGuard и отдаёт их в формате Prometheus, чтобы их можно было смотреть в
Grafana и настраивать алерты.

## Возможности

- **Онлайн и пинг игроков** — текущий онлайн, медианный (p50) и верхний (p90) пинг.
- **Состояние бэкендов** — здоровье и задержка каждого бэкенда сети.
- **Состояние фильтрующих нод** — статус API, количество здоровых/всего бэкендов по каждой локации.
- **Статистика за 24 часа** — уникальные игроки, пиковый онлайн, отражённые атаки, трафик, заблокированные/пропущенные пакеты.
- **Трафик по дням** — входящий/исходящий трафик за 30 дней.
- **Полная самодиагностика** (опционально, нужен write-ключ) — здоровье нод, пинг игроков, активность сети.
- **Кэширование** — каждое API-запросов кэшируется на свой интервал, чтобы не дёргать MineGuard при каждом скрейпе.

Все метрики имеют префикс `mineguard_`.

## Запуск

### Через Docker

```bash
docker run -d \
  --name mineguard-exporter \
  -p 9482:9482 \
  -e MINEGUARD_TOKEN="mg_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" \
  ghcr.io/mvolotov/mineguard-exporter:latest
```

### Через docker-compose

Скопируй `docker-compose.yaml.example` в `docker-compose.yaml`, подставь токен
и запусти:

```bash
docker compose up -d
```

### Собрать из исходников

```bash
go build -o mineguard-exporter .
./mineguard-exporter -api.token "mg_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
```

## Конфигурация (флаги)

| Флаг | По умолчанию | Описание |
|------|--------------|----------|
| `-api.url` | `https://mineguard.pro/api/v1` | Базовый URL API MineGuard |
| `-api.token` | *(пусто)* | Bearer-токен MineGuard (`mg_...`). Обязателен. |
| `-network.name` | *(пусто)* | Имя сети; если пусто — берётся первая сеть из списка |
| `-web.listen-address` | `:9482` | Адрес и порт, на котором слушает экспортер |
| `-refresh` | `30s` | Базовый интервал обновления кэша |
| `-full.diagnostics` | `false` | Включить полную самодиагностику (нужен write-ключ) |
| `-version` | — | Вывести версию и выйти |

Токен можно передавать как флагом `-api.token`, так и переменной окружения
`MINEGUARD_TOKEN` — флаг имеет приоритет.

## Метрики

Экспортер отдаёт метрики на `/metrics`. Основные из них:

| Метрика | Описание |
|---------|----------|
| `mineguard_up` | Успешность скрейпа API (1/0) |
| `mineguard_scrape_duration_seconds` | Длительность последнего скрейпа |
| `mineguard_players_online` | Текущий онлайн |
| `mineguard_players_p50_ms` / `mineguard_players_p90_ms` | Пинг игроков |
| `mineguard_backend_healthy` / `mineguard_backend_latency_ms` | Здоровье и задержка бэкендов |
| `mineguard_backend_info` | Инфо о бэкендах (IP, порт, протокол, статус) в label'ах |
| `mineguard_node_api_ok` | Статус API фильтрующих нод |
| `mineguard_node_backends_healthy` / `_total` | Бэкенды на нодах |
| `mineguard_unique_players` / `mineguard_peak_players` | Уникальные/пиковые игроки (24ч) |
| `mineguard_attacks_mitigated` | Отражённые атаки (24ч) |
| `mineguard_total_bandwidth_bytes` | Трафик (24ч) |
| `mineguard_blocked_rejected` / `_accepted` | Заблокированные/пропущенные пакеты (24ч) |
| `mineguard_bandwidth_bytes_in` / `_out` / `_total` | Трафик по дням (30 дней) |

При включённом `-full.diagnostics` дополнительно появляются метрики
самодиагностики: `mineguard_network_active`, `mineguard_player_ping_median_ms`,
`mineguard_node_healthy`, `mineguard_node_backend_healthy` и
`mineguard_node_backend_latency_ms`.

## Сборка и публикация образа

Образ собирается автоматически в GitHub Actions и публикуется в
**публичный** GitHub Container Registry (GHCR): `ghcr.io/mvolotov/mineguard-exporter`.

Сборка запускается при пуше в `main`/`master`, при создании тега `v*`, а также
вручную через **Actions → Build and Publish Container → Run workflow**.

Теги образа: `latest` (дефолтная ветка), версия из файла `VERSION`, по имени ветки и по тегу `v*`.

### Выкачать образ с другого сервера

```bash
docker pull ghcr.io/mvolotov/mineguard-exporter:latest

docker run -d \
  --name mineguard-exporter \
  -p 9482:9482 \
  -e MINEGUARD_TOKEN="mg_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" \
  ghcr.io/mvolotov/mineguard-exporter:latest
```

## Пример для Prometheus

```yaml
scrape_configs:
  - job_name: mineguard
    static_configs:
      - targets: ["127.0.0.1:9482"]
```
