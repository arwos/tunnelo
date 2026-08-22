# tunnelo

`tunnelo` публикует локальный HTTP-сервис или каталог со статическими файлами
в интернете через исходящее WebSocket-соединение. Это self-hosted MVP, похожий
по назначению на ngrok: локальной машине не нужен публичный IP-адрес и не
нужно открывать входящие порты.

Проект состоит из двух программ:

- `tunnelo` — центральный сервер с публичным доменом;
- `tunnelo-cli` — локальная утилита, которая подключает порт или каталог к этому
  серверу.

На текущем этапе поддерживается только HTTP(S). Проброс произвольных TCP-
соединений и потоковая передача больших тел будут отдельными этапами.

## Как это работает

```text
Браузер
  │ GET https://demo.example.com/api/health
  ▼
tunnelo
  │ определяет "demo" из заголовка Host
  │ находит активный WebSocket-туннель
  ▼
WebSocket-туннель (клиент сам открыл исходящее соединение)
  ▼
tunnelo-cli на локальной машине
  │ проксирует запрос на 127.0.0.1:<порт>
  │ или читает файл из опубликованного каталога
  ▼
Локальный сервис / файлы
```

1. Администратор запускает `tunnelo` и привязывает wildcard DNS
   `*.example.com` к его IP-адресу.
2. Для каждого клиентского токена сервер задаёт разрешённые поддомены.
3. Пользователь запускает `tunnelo-cli` с токеном и одним из этих поддоменов.
4. `tunnelo-cli` создаёт исходящее WebSocket-подключение к `/tunnel`.
5. Публичный запрос на `demo.example.com` превращается в `TunnelRequest`,
   передаётся через WebSocket локальному клиенту и возвращается как
   `TunnelResponse`.

Исходящее соединение обычно проходит NAT и корпоративные firewall-правила
лучше, чем входящее подключение к локальной машине.

## Быстрый старт

### 1. Соберите программы

```bash
go build -o tunnelo ./cmd/tunnelo
go build -o tunnelo-cli ./cmd/tunnelo-cli
```

Либо для разработки используйте `go run ./cmd/tunnelo` и
`go run ./cmd/tunnelo-cli`.

### 2. Создайте токен

Токен должен быть URL-safe Base64-представлением 32 случайных байтов. Например,
в POSIX shell:

```bash
export TUNNELO_TOKEN="$(head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=\n')"
```

Не передавайте токен в логи, историю shell или публичные конфигурации.

### 3. Настройте DNS и TLS

Для домена `example.com` нужна wildcard DNS-запись:

```text
*.example.com  A  <публичный IP tunnelo>
```

В production используйте TLS. Сертификат должен покрывать `*.example.com`.
Обычно это wildcard-сертификат, выпущенный через DNS-01 challenge ACME.

### 4. Запустите центральный сервер

```bash
tunnelo \
  --listen :443 \
  --domain example.com \
  --tls-cert /etc/letsencrypt/live/example.com/fullchain.pem \
  --tls-key /etc/letsencrypt/live/example.com/privkey.pem \
  --credential "$TUNNELO_TOKEN:demo,docs"
```

Эта команда даёт владельцу токена право публиковать только
`demo.example.com` и `docs.example.com`.

Для локальной отладки TLS необязателен:

```bash
tunnelo \
  --listen 127.0.0.1:8080 \
  --domain example.test \
  --credential "$TUNNELO_TOKEN:demo"
```

### 5. Опубликуйте локальный HTTP-сервис

Если приложение работает на `localhost:3000`:

```bash
tunnelo-cli \
  --server wss://example.com/tunnel \
  --token "$TUNNELO_TOKEN" \
  --subdomain demo \
  port 3000
```

Утилита выведет источник публикации, ожидаемый URL и статус подключения.
После подключения сайт будет доступен по `https://demo.example.com`.

Для локального сервера без TLS:

```bash
tunnelo-cli \
  --server ws://127.0.0.1:8080/tunnel \
  --token "$TUNNELO_TOKEN" \
  --subdomain demo \
  port 3000
```

### 6. Опубликуйте статические файлы

```bash
tunnelo-cli \
  --server wss://example.com/tunnel \
  --token "$TUNNELO_TOKEN" \
  --subdomain docs \
  files ./public
```

Файловый режим использует стандартный Go file server и добавляет:

```text
Access-Control-Allow-Origin: *
Access-Control-Allow-Methods: GET, HEAD, OPTIONS
```

## Команды и параметры

### `tunnelo-cli`

```text
tunnelo-cli [флаги] port <порт>
tunnelo-cli [флаги] files <каталог>
```

| Флаг | Назначение |
| --- | --- |
| `--server` | Обязательный URL WebSocket-сервера: `ws://` или `wss://`. |
| `--token` | Токен клиента. Если флаг не задан, берётся из `TUNNELO_TOKEN`. |
| `--subdomain` | Обязательный зарезервированный поддомен. |
| `--public-domain` | Публичный базовый домен для отображаемого URL; по умолчанию берётся hostname из `--server`. |

Флаги должны идти перед подкомандой `port` или `files`, как в приведённых
примерах.

### `tunnelo`

```text
tunnelo --domain <домен> --credential <токен:поддомены> [флаги]
```

| Флаг | По умолчанию | Назначение |
| --- | --- | --- |
| `--listen` | `:8080` | Адрес публичного HTTP(S)-входа и WebSocket endpoint. |
| `--domain` | — | Обязательный базовый домен, например `example.com`. |
| `--tunnel-path` | `/tunnel` | Путь WebSocket endpoint. |
| `--credential` | — | Обязательная повторяемая связка `TOKEN:sub1,sub2`. |
| `--tls-cert`, `--tls-key` | — | Пути к PEM-сертификату и ключу. Задаются только вместе. |
| `--tls-client-ca` | — | PEM CA для включения обязательной проверки клиентских TLS-сертификатов (mTLS). |
| `--max-concurrent-requests` | `100` | Максимум одновременно проксируемых публичных запросов. |
| `--tunnel-rate-limit` | `60` | Попыток открытия туннеля в минуту на IP. |
| `--public-rate-limit` | `600` | Публичных HTTP-запросов в минуту на IP. |

`--credential` можно указывать несколько раз для разных пользователей:

```bash
tunnelo \
  --domain example.com \
  --credential "$ALICE_TOKEN:alice" \
  --credential "$BOB_TOKEN:bob,docs"
```

## Протокол туннеля

В MVP один WebSocket переносит несколько параллельных HTTP-запросов. Сообщения
кодируются JSON. Тела имеют тип `[]byte`, поэтому в JSON передаются в Base64.

Запрос сервера клиенту:

```json
{
  "type": "request",
  "id": "correlation-id",
  "method": "GET",
  "path": "/api/health?full=true",
  "headers": {"Accept": ["application/json"]},
  "body": ""
}
```

Ответ клиента серверу:

```json
{
  "type": "response",
  "id": "correlation-id",
  "status": 200,
  "headers": {"Content-Type": ["application/json"]},
  "body": "eyJvayI6dHJ1ZX0="
}
```

Также есть события `ping`, `pong`, `close`, `log`, `heartbeat`. Для контроля
живости обе стороны используют протокольный `ping`/`pong` и нативный WebSocket
ping/pong. После разрыва `tunnelo-cli` переподключается с экспоненциальной
задержкой и jitter.


## HTTP-поведение и ограничения

- Каждый JSON-запрос или ответ ограничен **1 MiB**. Это защищает память, но
  пока не подходит для крупных upload/download.
- `tunnelo-cli` не следует HTTP redirect локального сервиса сам: он возвращает
  redirect публичному клиенту.
- Из HTTP-сообщений убираются hop-by-hop заголовки, включая `Connection`,
  `Transfer-Encoding` и `Upgrade`.
- Сервер удаляет пришедшие от внешнего клиента `Forwarded` и
  `X-Forwarded-*`, затем устанавливает собственные `X-Forwarded-For`,
  `X-Forwarded-Host` и `X-Forwarded-Proto` перед передачей локальному сервису.
- Если поддомен корректен, но туннель не подключён, сервер возвращает `502`.
- При таймауте ожидания ответа туннеля сервер возвращает `504`.
- При превышении конкурентного лимита возвращается `503`, rate limit — `429`.

## Безопасность

- Токены содержат 256 бит случайности и в памяти реестра сервера хранятся как
  SHA-256-хэши.
- Токен не даёт доступ ко всем именам: он связан с явным whitelist поддоменов.
- Для production используйте `wss://` и защищайте ключи TLS правами файловой
  системы.
- Ограничивайте доступ к порту `tunnelo` firewall-правилами по
  необходимости.
- `--tls-client-ca` включает mTLS. При его использовании WebSocket-клиент
  должен предоставить сертификат, подписанный указанным CA; текущая CLI пока
  не имеет флагов для клиентского сертификата, поэтому этот режим требует
  клиента с соответствующей TLS-конфигурацией.
- Не публикуйте административные интерфейсы, базы данных или сервисы без
  собственной аутентификации просто потому, что они стали доступны извне.

## Разработка и проверка

```bash
make fmt
make build
make test

go vet ./...
go test -race ./...
```

Тесты охватывают протокол, токены, клиент, сервер, CLI, reconnect, CORS,
публичный rate limit и полный HTTP round-trip через локальный WebSocket-туннель.

## Текущие ограничения MVP

- Динамический выбор случайного поддомена сервером ещё не реализован: имя
  должно быть заранее добавлено в `--credential` и передано как `--subdomain`.
- Нет raw TCP-туннелей: поддерживается только HTTP(S).
- Нет бинарного потокового протокола; тела более 1 MiB отклоняются.
- Реестр токенов хранится в памяти и задаётся флагами при запуске сервера;
  нет пользователей, БД, панели управления или ротации токенов.
- TLS-сертификаты и wildcard DNS настраиваются вне приложения.

## Структура проекта

```text
cmd/
  tunnelo-cli/        # локальная CLI
  tunnelo/            # центральный сервер
internal/
  auth/               # токены и whitelist поддоменов
  client/             # WebSocket-клиент и локальный relay
  protocol/           # JSON-контракт туннеля
  server/             # tunnel manager, HTTP proxy, rate limits
  e2e/        # e2e-тесты
  util/               # конфигурация, IDs, сигналы
ROADMAP.md            # этапы реализации
```
