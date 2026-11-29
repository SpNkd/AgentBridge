# AgentBridge — Universal AI Agent Memory

**AgentBridge** — это локальная утилита на Go (единый бинарный файл без CGO), которая даёт общую долговременную память и бесшовную передачу контекста между **Claude Code**, **Codex CLI/Desktop**, **Gemini CLI**, **Google Antigravity CLI/Desktop** и **OpenCode**.

Вы можете в любой момент сменить агента (или открыть вторую сессию того же агента), написать **«Продолжай»** — и новый агент восстановит цель проекта, принятые решения, открытые задачи, последнее требование пользователя и актуальное состояние Git даже после аварийного завершения предыдущей сессии.

---

## Архитектура

```
  Локальные логи агентов (read-only)          Управление / Потребители
  ┌─────────────────────────────┐             ┌──────────────────────────┐
  │ Claude Code (~/.claude)     │             │ CLI (`agentbridge ...`)  │
  │ Codex (~/.codex)            │             │ TUI (Bubble Tea, 9 табов)│
  │ Gemini CLI (~/.gemini/tmp)  │             │ MCP stdio (read / write) │
  │ Antigravity (~/.gemini/...) │             └────────────▲─────────────┘
  │ OpenCode (SQLite / XDG)     │                          │
  └──────────────┬──────────────┘                          │
                 │ Инкрементальный импорт                  │ Context Pack /
                 │ (watermarks + redaction)                │ Delta (--since)
                 ▼                                         │
  ┌────────────────────────────────────────────────────────┴─────────────┐
  │                 File-First Хранилище (~/.agentbridge/)                │
  │  projects/<id>/                                                      │
  │   ├── GOAL.md, STATE.md, TASKS.md, HANDOFF.md, ROLES.md              │
  │   ├── memory/*.md, decisions/*.md, checkpoints/*.md                  │
  │   └── events.jsonl, sessions/<agent>-<id>.jsonl                      │
  │  global/  (строго изолирована, подключается только по явному флагу)  │
  └──────────────┬───────────────────────────────────────────────────────┘
                 │ Перестраиваемый индекс (не источник истины)
                 ▼
  ┌──────────────────────────────────────────────────────────────────────┐
  │  SQLite FTS5 (`~/.agentbridge/index.db`, pure Go `modernc.org/sqlite`)│
  └──────────────────────────────────────────────────────────────────────┘
```

---

## Как это работает

1. **Инициализация и привязка проекта**: `Resolver` определяет проект по каноническому пути, Git-корню, worktree или алиасам. Разные проекты с одинаковым именем или remote никогда не смешиваются.
2. **Инкрементальный импорт (read-only)**: адаптеры читают новые строки из логов агентов с помощью byte-offset/line watermark-ов, защищены от недописанных JSONL-строк и маскируют известные форматы секретов (`RedactSecrets`) до записи.
3. **Синтез Context Pack**: перед выдачей контекста (`agentbridge context` или MCP `get_project_context`) движок автоматически синхронизирует свежие события, проигрывает незавершённые журналы сбоев, сверяется с `git status` и собирает сжатый пакет под заданный бюджет токенов.
4. **Дельта-синхронизация (`--since`)**: если передана ревизия (`Revision`), возвращаются только изменившиеся блоки (или компактный ответ `no_changes`).
5. **Фиксация результата (`finish`)**: короткий семантический отчёт (`agentbridge finish` / MCP `finish_iteration`) атомарно обновляет `STATE.md`, `TASKS.md`, `HANDOFF.md`, `decisions/` и чекпоинт через replayable-журнал.

---

## Роли без привязки к агенту (`ROLES.md`)

Любая сессия любого агента (включая две параллельные сессии одного и того же Codex) может работать в заданной вами роли:

```sh
# Задать роли
agentbridge roles set --name "Сол" --instructions "Проектируй архитектуру и разбивай задачи для более слабой модели."
agentbridge roles set --name "Луна" --instructions "Выполняй открытые задачи строго по плану."

# Получить Context Pack под конкретную роль (задачи этой роли поднимаются наверх)
agentbridge context --role "Луна"
```

В MCP-инструменте `get_project_context` также доступен параметр `role`, а для управления ролями и задачами — `list_roles`, `set_role` и `update_task(..., role="Луна")`.

---

## Преимущества

- **Один статический бинарник (`CGO_ENABLED=0`)**: не требует Python, Node.js, Docker, локального HTTP-сервера или платных LLM API.
- **File-first источник истины**: все знания лежат в обычных Markdown/JSONL/TOML-файлах; удаление `index.db` ничего не теряет (`agentbridge reindex`).
- **Восстановление без ручного handoff**: если предыдущий агент упал без `HANDOFF.md`, контекст собирается из импортированных событий, памяти, задач и `git status`.
- **Безопасность**: pre-write фильтрация токенов/ключей, пропуск `.env`/`auth.json`/`*.pem`, привязка MCP-сессии к одному проекту, режим `--read-only`.

---

## Сколько токенов ест (реальные замеры)

Вместо передачи агенту мегабайтов сырых логов (на этом проекте — **~6.48 МБ** импортированной истории в 17 сессиях), AgentBridge сжимает состояние в контролируемый бюджет (оценка: `Unicode chars / 3`, замеры `agentbridge stats --json`):

| Режим / Артефакт | Бюджет / Фактический размер | Оценка токенов |
|---|---|---|
| `context --level minimal` | до 500 токенов (1 548 байт) | **~500** |
| `context --level standard` | до 1 500 токенов (4 712 байт) | **~1 500** |
| `context --level detailed` | до 4 000 токенов (13 133 байта) | **~3 983** |
| `context --level full` | до 12 000 токенов (20 745 байт) | **~6 217** |
| Семантическая дельта (`finish`) | 896 байт | **~299** |
| Описания MCP-инструментов | 1 178 байт (описания) / 4 704 байт (схемы) | **~393** (описания) |

---

## Установка и сборка

```sh
# Сборка из исходников (Go >= 1.26, без CGO)
CGO_ENABLED=0 go build -o agentbridge ./cmd/agentbridge

# Установка в PATH (опционально)
install -m 0755 agentbridge /usr/local/bin/agentbridge
```

---

## Быстрый старт и подключение агентов

```sh
# Инициализация в текущем проекте
agentbridge init --goal "Ваша цель проекта"

# Диагностика окружения и найденных хранилищ
agentbridge doctor

# Контекст (Markdown или JSON) и статистика токенов
agentbridge context --level standard
agentbridge stats --json

# Интерактивный TUI
agentbridge
```

### Подключение MCP stdio

- **Claude Code**:
  ```sh
  claude mcp add agentbridge -- agentbridge mcp --project /path/to/repo
  ```
  Удаление: `claude mcp remove agentbridge`
- **Codex CLI / Desktop** (`~/.codex/config.toml`):
  ```toml
  [mcp_servers.agentbridge]
  command = "agentbridge"
  args = ["mcp"]
  ```
- **Gemini CLI / Antigravity** (`mcp_config.json`):
  ```json
  {
    "mcpServers": {
      "agentbridge": {
        "command": "agentbridge",
        "args": ["mcp"]
      }
    }
  }
  ```
- **Fallback без MCP**: `agentbridge context --level standard` или чтение `~/.agentbridge/projects/<id>/` (описано в [AGENTS.md](AGENTS.md)).

---

## Документация

- [AGENTS.md](AGENTS.md) — протокол продолжения работы («Продолжай») и правила репозитория
- [RESEARCH.md](RESEARCH.md) — сравнение `showagent`, `cli-continues`, `icm` и выбор архитектуры
- [ARCHITECTURE.md](ARCHITECTURE.md) — модули, хранилище, блокировки и восстановление
- [COMPATIBILITY.md](COMPATIBILITY.md) — матрица совместимости провайдеров
- [SECURITY.md](SECURITY.md) — модель угроз и фильтрация секретов
- [STATUS.md](STATUS.md) и [TEST_REPORT.md](TEST_REPORT.md) — текущий статус и отчёт о проверках

---

## Лицензия

[MIT License](LICENSE) — Copyright (c) 2026 Sergey Polozov.
