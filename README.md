# harness-as-a-code

Harness as Code: декларативное, воспроизводимое и тестируемое окружение для агентской разработки (Claude Code, Codex), по аналогии с Infrastructure as Code.

Статус: MVP в разработке. Дизайн-документ — в `docs/superpowers/specs/`, планы — в `docs/superpowers/plans/`.

## Сборка

```sh
make build           # bin/hac
make test            # юнит-тесты
make runtime-image   # hac-runtime:dev — hac для контейнеров песочницы (нужен Docker)
make e2e             # живые тесты песочницы (нужен Docker)
```

Go 1.24 (`GOTOOLCHAIN=local`).

## Харнесс

```sh
hac init        # стартовый harness.yaml
hac validate    # схема, политики, harness.lock
hac lock        # закрепить версии агентов, digest образов MCP, git-скиллы
hac plan        # что изменится в окружении агента
```

`harness.yaml` — командный слой, `harness.local.yaml` — личный (только добавляет, не ослабляет сеть и права, не коммитится).

## Песочница

Агент всегда работает внутри песочницы, собранной из `harness.yaml` и `harness.lock` (backend — Docker Compose).

```sh
hac up                    # собрать образы и поднять песочницу
hac up --build            # то же, если runtime.base — локальный Dockerfile
hac run claude-code       # запустить агента в терминале (codex — так же)
hac shell                 # bash в контейнере агента
hac exec -- npm test      # команда проекта в песочнице; код выхода передаётся наружу
hac drift                 # сравнить песочницу с декларацией, lock и последним hac up
hac down [--volumes]      # остановить; именованные тома остаются без --volumes
```

Что даёт песочница:

- **Сеть закрыта по умолчанию.** Агент и каждый MCP сидят во внутренних сетях без маршрута наружу. Выход только через свой Envoy по allowlist (`network.egress` агента, `mcp.<имя>.network` у MCP); на остальное прокси отвечает 403 и называет адресата. `host:port` доступны по TCP.
- **Реестры пакетов только на чтение.** Для хостов из `network.registries` Envoy расшифровывает TLS сертификатом CA песочницы и пропускает только GET/HEAD. CA создаётся на хосте, его ключ в контейнеры не попадает.
- **Харнесс только на чтение.** `harness.yaml`, `harness.lock`, `harness/`, `.claude/`, `.codex/`, `.mcp.json`, `CLAUDE.md`, `AGENTS.md`, `.devcontainer/`, `.vscode/`, а также `.git/hooks` и `.git/config` смонтированы read-only. Новый такой файл, созданный агентом, ловит `hac drift`. `hac run` с дрейфом не стартует, пока человек не посмотрит изменения и не выполнит `hac up --accept-changes`.
- **Секреты только у своего MCP**, файлами в `/run/hac/secrets`. У агента их нет, и в `docker inspect` их не видно.
- **Коммиты от имени человека.** Агент коммитит с git-идентичностью хоста, а пушит человек с хоста. Файлы, созданные агентом, принадлежат пользователю хоста.

Сгенерированное лежит в `.hac/` (compose, Envoy, Dockerfile, нативные конфиги агентов) и `.devcontainer/hac/devcontainer.json`. Оба каталога добавлены в `.gitignore`, руками их не правят: `drift` это заметит. Состояние песочницы (CA, ключи SSH, секреты) хранится в `$XDG_CACHE_HOME/hac/<проект>/`.

Подключение клиентов:

- терминал: `hac run`, `hac shell`;
- Claude Desktop и любой SSH-клиент: `hac up` добавляет хост `<проект>` в `~/.ssh/config` через `Include ~/.config/hac/ssh/config.d/*`. Переадресация портов и агента в SSH запрещена;
- IDE: devcontainer `.devcontainer/hac/devcontainer.json` подключается к контейнеру агента.

Требования: Docker с Compose v2. `hac` запускается обычным пользователем: пользователь агента в контейнере получает UID хоста, поэтому `hac up` под root отказывается работать. Базовый образ агента должен быть на Debian или Ubuntu с node ≥ 20 и npm. Если в базе уже есть `sshd`, `git`, `curl`, `bash` и `ca-certificates`, apt не вызывается (подойдёт для подготовленных и изолированных от интернета баз).

Производительность (Q7): каталоги зависимостей (`volumes:`, например `node_modules`) — именованные тома, а не bind-монтирования. Порог приёмки MVP проверяется вручную на macOS: `hac exec -- npm ci` в реальном проекте должен быть не медленнее нативного больше чем в 1,5 раза. `make e2e` печатает скорость записи в том и в bind-монтирование для сравнения.

### Живые тесты

`make e2e` поднимает песочницу из `e2e/testdata/repo` и проверяет сеть, мост MCP, секреты, read-only харнесс, дрейф, SSH и тома. Переменные окружения:

- `HAC_E2E_INTERNET=1` — ещё и доступ к реестру через перехват TLS (нужен прямой интернет из контейнеров);
- `HAC_E2E_PROXY_CA=<файл>` — для окружений, где интернет доступен только через HTTPS-прокси на loopback с перехватом TLS и без зеркал Debian: тесты берут подготовленную базу `e2e/testdata/prepared-base.Dockerfile` и пробрасывают прокси в сборки;
- `HAC_E2E_KEEP=1` — не удалять песочницу после тестов.
