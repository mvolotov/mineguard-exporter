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
- **Полная самодиагностика** (опционально, нужен write-ключ) — здоровье нод, статус API, Bedrock-пинг, пинг игроков, активность сети.
- **Фоновое обновление** — метрики обновляются в фоне по интервалу `-refresh`, а скрейп Prometheus всегда читает готовый кэш и никогда не блокируется на запросах к API (даже если MineGuard медленный или недоступен).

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

Ключ API (`mg_...`) создаётся в дашборде MineGuard на странице
**«API ключи»** (`https://mineguard.pro/api-keys`). Формат: `mg_` + 32 символа
(итого 36). Ключ должен быть полным — если он был обрезан при копировании,
API вернёт `401 Invalid API key format`.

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
| `-api.token` | *(пусто)* | API-ключ MineGuard (`mg_` + 32 символа). Создаётся в дашборде на странице «API ключи». Обязателен. |
| `-api.timeout` | `15s` | Таймаут одного запроса к API. Увеличьте, если MineGuard медленно отвечает и в логах появляется `context deadline exceeded` |
| `-network.name` | *(пусто)* | Имя сети; если пусто — берётся первая сеть из списка |
| `-web.listen-address` | `:9482` | Адрес и порт, на котором слушает экспортер |
| `-refresh` | `30s` | Базовый интервал обновления кэша |
| `-full.diagnostics` | `false` | Включить полную самодиагностику (нужен write-ключ) |
| `-version` | — | Вывести версию и выйти |

Токен можно передавать как флагом `-api.token`, так и переменной окружения
`MINEGUARD_TOKEN` — флаг имеет приоритет.

> **Важно.** Если у вашего тарифа выключен `api_access` (free/basic), ключ
> перестаёт принимать запросы — API вернёт `403`. После апгрейда доступ
> восстанавливается. Не путайте с `401 Invalid API key format`, который
> означает, что ключ обрезан/неверен.

## Метрики

Экспортер отдаёт метрики на `/metrics`. Основные из них:

| Метрика | Описание |
|---------|----------|
| `mineguard_up` | Успешность скрейпа API (1/0) |
| `mineguard_scrape_duration_seconds` | Длительность последнего скрейпа |
| `mineguard_players_online` | Текущий онлайн |
| `mineguard_players_p50_ms` / `mineguard_players_p90_ms` | Пинг игроков |
| `mineguard_backend_healthy` / `mineguard_backend_latency_ms` | Здоровье и задержка бэкендов (label'ы `backend_id`, `name`) |
| `mineguard_backend_info` | Инфо о бэкендах (name, IP, порт, протокол, статус) в label'ах. Поле `name` берётся из `domain_name` API (например, `asteria-mc.ru`) |
| `mineguard_node_api_ok` | Статус API фильтрующих нод |
| `mineguard_node_backends_healthy` / `_total` | Бэкенды на нодах |
| `mineguard_unique_players` / `mineguard_peak_players` | Уникальные/пиковые игроки (24ч) |
| `mineguard_attacks_mitigated` | Отражённые атаки (24ч) |
| `mineguard_total_bandwidth_bytes` | Трафик (24ч) |
| `mineguard_blocked_rejected` / `_accepted` | Заблокированные/пропущенные пакеты (24ч) |
| `mineguard_bandwidth_bytes_in` / `_out` / `_total` | Трафик по дням (30 дней) |

При включённом `-full.diagnostics` дополнительно появляются метрики
самодиагностики: `mineguard_network_active`, `mineguard_player_ping_median_ms`,
`mineguard_node_healthy`, `mineguard_node_api_ok_full`,
`mineguard_node_backend_healthy` и `mineguard_node_backend_latency_ms`,
а также Bedrock-пинг нод: `mineguard_node_bedrock_ok` и
`mineguard_node_bedrock_latency_ms`.

## Пример для Prometheus

```yaml
scrape_configs:
  - job_name: mineguard
    static_configs:
      - targets: ["127.0.0.1:9482"]
```

## Дашборд для Grafana

Готовые дашборды лежат в каталоге `grafana/`:

- `dashboard_example-v2-grafana.json` — для Grafana 11+ (формат
  `dashboard.grafana.app/v2`);
- `dashboard_example-v1-grafana.json` — для старых версий Grafana (классический
  формат `dashboard`).

Оба используют переменную датасорса `DS_PROMETHEUS`, поэтому импортируйте их
через **Dashboards → New → Import** (или Provisioning) и выберите свой
Prometheus в качестве источника данных.

В дашборде собраны: статус API, бэкенды (имя, здоровье, задержка, primary),
фильтрующие ноды, онлайн и пинг игроков, трафик и отражённые атаки, а также
здоровье самого экспортера.
