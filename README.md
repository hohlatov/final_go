# Домашние задания по Go — Gateway и Ledger

Два независимых Go-сервиса в одном репозитории, у каждого свой `go.mod`.

```
.
├── Makefile                  # make test / make cover для обоих модулей
├── gateway/                  # HTTP-шлюз (REST API)
│   ├── go.mod                # require ledger + replace ledger => ../ledger
│   ├── main.go               # HTTP-сервер на :8080 с корректной остановкой по Ctrl+C
│   ├── main_test.go          # запуск и остановка сервера
│   └── internal/api/
│       ├── dto.go            # DTO запросов/ответов и функции-преобразователи DTO ↔ домен
│       ├── handlers.go       # обработчики эндпоинтов
│       ├── router.go         # маршруты /ping и /api/...
│       ├── middleware.go     # Logging, Recover, JSONContentType
│       ├── respond.go        # единый формат ответов и ошибок, разбор JSON
│       ├── handlers_test.go  # интеграционные тесты API (httptest)
│       ├── dto_test.go       # unit-тесты преобразователей DTO
│       └── middleware_test.go # unit-тесты middleware
└── ledger/                   # бизнес-логика
    ├── go.mod
    ├── main.go               # консольная демонстрация сценариев
    ├── main_test.go          # тест демонстрации
    ├── budgets.json          # бюджеты, загружаемые при запуске
    └── pkg/ledger/           # пакет, который импортирует Gateway
        ├── validation.go     # интерфейс Validatable, CheckValid, ValidationError, ошибки валидации
        ├── transaction.go    # модель Transaction и её метод Validate
        ├── budget.go         # модель Budget и её метод Validate
        ├── ledger.go         # хранилище и бизнес-логика: AddTransaction, CreateTransaction, SetBudget...
        ├── loader.go         # LoadBudgets — загрузка бюджетов из JSON
        ├── reset.go          # Reset() — очистка хранилища для тестов
        ├── ledger_test.go    # unit-тесты домена: Validate, правило бюджета
        └── *_test.go         # остальные тесты
```

Нужен Go 1.22 или новее.

## Gateway — REST API (ДЗ 1 и ДЗ 5)

Gateway импортирует пакет `ledger/pkg/ledger` из соседнего модуля. Связь задана в `gateway/go.mod`:

```
require ledger v0.0.0
replace ledger => ../ledger
```

Хранилище находится в памяти процесса Gateway, поэтому после перезапуска данные пропадают.

### Запуск

```bash
cd gateway
go run .              # слушает :8080
go run . -addr :9090  # другой порт
```

Остановить сервер: `Ctrl+C`. Активные запросы успевают завершиться.

### Эндпоинты

| Метод | Путь                | Описание                          | Успех           |
|-------|---------------------|-----------------------------------|-----------------|
| GET   | `/ping`             | проверка доступности              | `200` `{"message":"pong"}` |
| POST  | `/api/transactions` | создать транзакцию                | `201` транзакция |
| GET   | `/api/transactions` | список транзакций                 | `200` массив (`[]`, если пусто) |
| POST  | `/api/budgets`      | создать бюджет или обновить лимит | `201` бюджет     |
| GET   | `/api/budgets`      | список бюджетов                   | `200` массив (`[]`, если пусто) |

**Все** ответы, включая ошибки, 404 и 405, приходят с заголовком `Content-Type: application/json; charset=utf-8`.
Ошибки возвращаются в едином формате `{"error":"..."}`:

| Статус | Когда |
|--------|-------|
| `400 Bad Request` | ошибка валидации (`Validate()`), битый JSON, неверный тип поля, неизвестное поле, неверный формат даты |
| `409 Conflict` | транзакция превышает бюджет категории: `{"error":"budget exceeded"}` |
| `404 Not Found` / `405 Method Not Allowed` | неизвестный маршрут / неподдерживаемый метод (с заголовком `Allow`) |
| `413 Request Entity Too Large` | тело запроса больше 1 МБ |
| `500 Internal Server Error` | любая другая внутренняя ошибка или паника: `{"error":"internal server error"}`, причина пишется в лог |

Поля JSON:

- транзакция: `amount` (число > 0), `category` (непустая строка), `description` (строка),
  `date` (`ГГГГ-ММ-ДД`, необязательно, по умолчанию сегодня). В ответе ещё есть `id`;
- бюджет: `category` (непустая строка), `limit` (число > 0).

### Примеры cURL

```bash
# Проверка доступности
curl -i http://localhost:8080/ping

# Установить бюджет: 201
curl -X POST http://localhost:8080/api/budgets \
  -H "Content-Type: application/json" \
  -d '{"category":"еда","limit":5000}'
# {"category":"еда","limit":5000}

# Создать транзакцию: 201
curl -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}'
# {"id":1,"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}

# Превышение бюджета: 409
curl -i -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":4600,"category":"еда","description":"банкет"}'
# {"error":"budget exceeded"}

# Ошибка валидации: 400
curl -i -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":-10,"category":""}'
# {"error":"некорректная транзакция: сумма должна быть больше 0 (получено -10); категория не может быть пустой"}

# Некорректный бюджет: 400
curl -i -X POST http://localhost:8080/api/budgets \
  -H "Content-Type: application/json" \
  -d '{"category":"транспорт","limit":0}'
# {"error":"некорректная запись бюджета: лимит должен быть больше 0 (получено 0)"}

# Списки: 200
curl http://localhost:8080/api/transactions
# [{"id":1,"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}]
curl http://localhost:8080/api/budgets
# [{"category":"еда","limit":5000}]
```

### Middleware

Подключены ко всем маршрутам: `Logging(Recover(JSONContentType(mux)))`.

- `Logging` пишет в консоль метод, путь, статус и длительность обработки:
  ```
  2026/11/27 11:08:39 POST /api/transactions -> 201 (80.125µs)
  2026/11/27 11:08:39 POST /api/transactions -> 409 (91.375µs)
  ```
- `Recover` превращает панику в обработчике в ответ `500`, сервер при этом не падает.
- `JSONContentType` выставляет единый `Content-Type: application/json; charset=utf-8`.

### Как устроен HTTP-слой

DTO (`CreateTransactionRequest`, `TransactionResponse`, `CreateBudgetRequest`, `BudgetResponse`) отделены
от доменных `ledger.Transaction` и `ledger.Budget`. Преобразуют их функции `ToDomain()` и `NewTransactionResponse()` / `NewBudgetResponse()`.
Поэтому формат JSON (имена полей в нижнем регистре, дата строкой) не проникает в бизнес-логику.

Обработчик создания транзакции работает так: JSON → `CreateTransactionRequest` → `ToDomain()` → `tx.Validate()` (400) →
`ledger.CreateTransaction(tx)` → `ErrBudgetExceeded` (409) / другая ошибка (500) / `201` с `TransactionResponse`.
`CreateTransaction` добавлена в ledger в дополнение к `AddTransaction`: она возвращает созданную транзакцию
вместе с назначенным `id`.

## ДЗ 2. Транзакции в Ledger

- `Transaction` — структура с полями `ID`, `Amount`, `Category`, `Description`, `Date` (`time.Time`).
- Хранилище — срез `[]Transaction` в памяти, при запуске он пустой. Доступ защищён `sync.RWMutex`.
- `AddTransaction(tx Transaction) error` — назначает `ID = len(slice)+1` и добавляет транзакцию.
  Если дата не указана, подставляет текущее время. Проверку данных с ДЗ 4 выполняет `Transaction.Validate()`.
- `ListTransactions() []Transaction` — возвращает копию всех транзакций.

## ДЗ 3. Бюджеты и обработка ошибок в Ledger

- `Budget{Category, Limit}` — бюджет на категорию.
- Хранилище — `map[string]Budget`. Ключ — название категории в нижнем регистре без пробелов по краям,
  поэтому «Еда», «еда» и « ЕДА » считаются одной категорией.
- `SetBudget(b Budget) error` — добавляет бюджет или обновляет лимит. Проверку данных выполняет `Budget.Validate()`.
- `AddTransaction` теперь проверяет бюджет. Если для категории задан бюджет, а сумма уже сохранённых
  транзакций вместе с новой больше `Limit`, функция возвращает ошибку `budget exceeded` (`ErrBudgetExceeded`,
  её можно проверить через `errors.Is`) и **не сохраняет** транзакцию. Можно потратить ровно до лимита.
  Суммы сравниваются с точностью до копеек. Проверка и добавление выполняются под одной блокировкой.
- `LoadBudgets(r io.Reader) error` — читает JSON-массив бюджетов и применяет каждый через `SetBudget`.
  Ошибки возвращаются с понятным описанием: пустой ввод, синтаксическая ошибка с позицией, неверный тип поля,
  неизвестное поле (например, опечатка `limt`), не массив, некорректный лимит с номером элемента.
  Если хотя бы один элемент некорректен, ни один бюджет из файла не применяется.

Формат файла `ledger/budgets.json`:

```json
[
  { "category": "Транспорт", "limit": 2000 },
  { "category": "Образование", "limit": 6000 },
  { "category": "Развлечения", "limit": 1500 }
]
```

## ДЗ 4. Интерфейсы и валидация в Ledger

Проверка данных отделена от бизнес-логики: каждая модель проверяет себя сама,
а `ledger.go` отвечает только за хранение и бизнес-правила (бюджеты).

- **`Validatable`** (`validation.go`) — интерфейс с единственным методом `Validate() error`.
- **`Transaction.Validate()`** (`transaction.go`): сумма > 0 (0, отрицательные, NaN и бесконечность отклоняются),
  категория не пустая, дата указана.
- **`Budget.Validate()`** (`budget.go`): категория не пустая, лимит > 0.
- `Validate()` ничего не логирует, а только возвращает ошибку. Выводит её вызывающий код (`main`).
  Возвращается `*ValidationError` со **всеми** найденными проблемами сразу:
  ```
  некорректная транзакция: сумма должна быть больше 0 (получено -300); категория не может быть пустой; дата не указана
  ```
  Каждую проблему можно проверить через `errors.Is(err, ledger.ErrInvalidAmount)` и т. п.
- **`AddTransaction`** и **`SetBudget`** вызывают `Validate()` перед добавлением. При ошибке объект не сохраняется,
  а ошибка возвращается вызывающему коду. `LoadBudgets` проверяет через `Validate()` каждый элемент JSON.
  Валидация выполняется **до** проверки бюджета, поэтому некорректная транзакция не может дать ошибку `budget exceeded`.
- **`CheckValid(v Validatable) error`** — функция, работающая с любым типом через интерфейс.
  В `main` (раздел 4) она вызывается для `Transaction`, `Budget` и `*Budget` — это полиморфизм через интерфейс.

Логика ДЗ 3 не изменилась: все сценарии с бюджетами дают тот же результат.
Единственное намеренное изменение — отрицательная сумма транзакции теперь тоже ошибка (раньше отклонялся только 0).

## Запуск Ledger (консольная демонстрация)

Запускать нужно из папки `ledger`, потому что `budgets.json` открывается по относительному пути:

```bash
cd ledger
go run .                              # использует budgets.json
go run . -budgets /path/to/other.json # другой файл бюджетов
```

Что делает `main`:

1. Задаёт начальные бюджеты через `SetBudget`: Еда — 5000, Транспорт — 3000.
2. Загружает `budgets.json` через `os.Open` + `bufio.NewReader` + `LoadBudgets`. Транспорт меняется на 2000,
   добавляются Образование и Развлечения.
3. Показывает ошибки загрузки: отсутствующий файл, битый JSON, неверный тип, опечатку в поле, отрицательный лимит.
4. Вызывает `CheckValid` для корректных и некорректных транзакций и бюджетов.
5. Прогоняет сценарии добавления транзакций, в том числе с нулевой и отрицательной суммой и пустой категорией. Для каждого печатается `ПРИНЯТО` или `ОТКАЗ` с причиной,
   а `✓` означает, что результат совпал с ожидаемым.
6. Увеличивает лимит «Транспорт» через `SetBudget` до 2500 и повторяет отклонённую транзакцию, теперь успешно.
7. Выводит сохранённые транзакции и исполнение бюджетов. В конце проверяет, что отклонённых транзакций
   в списке нет.

Фрагмент ожидаемого вывода:

```
=== 4. Проверка через интерфейс Validatable (CheckValid) ===
✓ ledger.Transaction   корректно
✗ ledger.Transaction   некорректная транзакция: сумма должна быть больше 0 (получено -300); категория не может быть пустой; дата не указана
✓ ledger.Budget        корректно
✗ ledger.Budget        некорректная запись бюджета: лимит должен быть больше 0 (получено 0)
✗ *ledger.Budget       некорректная запись бюджета: категория не может быть пустой; лимит должен быть больше 0 (получено -10)

=== 5. Добавление транзакций ===
✓ ПРИНЯТО Еда            1250.50  Покупки в супермаркете
✓ ПРИНЯТО Еда            3200.00  Закупка на неделю
✓ ОТКАЗ   Еда             800.00  Ресторан (превышение бюджета)
           причина: budget exceeded: категория "Еда", лимит 5000.00, уже потрачено 4450.50, транзакция 800.00 (доступно 549.50)
✓ ПРИНЯТО еда             549.50  Ровно до лимита
...
=== 8. Исполнение бюджетов ===
Категория         Лимит  Потрачено    Остаток
Еда             5000.00    5000.00       0.00
Образование     6000.00    4990.00    1010.00
Развлечения     1500.00       0.00    1500.00
Транспорт       2500.00    2150.00     350.00

Проверка пройдена: в хранилище 7 транзакций, все отклонённые отсутствуют.
```

## Тестирование (ДЗ 6)

**Покрытие тестами: Ledger ~93%, Gateway ~87%.**

| Модуль / пакет            | Покрытие |
|---------------------------|----------|
| `ledger/pkg/ledger`       | 96.4%    |
| `ledger` (main)           | 87.3%    |
| **ledger, итог**          | **92.7%** |
| `gateway/internal/api`    | 92.0%    |
| `gateway` (main)          | 63.0%    |
| **gateway, итог**         | **87.2%** |

Не покрыты в основном `main()` (разбор флагов и обработка сигналов) и редкие ветки обработки ошибок.

### Запуск

Gateway и Ledger — разные Go-модули, поэтому команды запускаются в папке каждого модуля
(`go test ./...` из корня репозитория не сработает, это ограничение Go):

```bash
# все тесты
cd ledger  && go test -race ./...
cd gateway && go test -race ./...

# покрытие и HTML-отчёт (в каждом модуле)
go test ./... -cover -coverprofile=cover.out
go tool cover -html=cover.out -o cover.html
go tool cover -func=cover.out | tail -1   # итоговый процент
```

То же самое для обоих модулей сразу:

```bash
make test    # все тесты с -race
make cover   # cover.out + cover.html в ledger/ и gateway/, итоговый процент
```

Отчёт с подтестами: `go test -v ./...`. Файлы `cover.out` и `cover.html` в репозиторий не коммитятся.

### Что проверяется

**Ledger — unit-тесты домена** (`ledger/pkg/ledger/ledger_test.go`):

- `TestTransactionValidate` — таблица случаев: `valid`, `zero_amount`, `negative_amount`, `nan_amount`,
  `empty_category`, `blank_category`, `missing_date`, `all_invalid` и др.
- `TestBudgetValidate` — таблица: `valid`, `zero_limit`, `negative_limit`, `empty_category` и др.
- `TestBudgetRule` — сценарий: `SetBudget(Budget{Category:"еда", Limit:5000})` → `within_limit` (nil) →
  `exceeded` (`budget exceeded`, количество в `ListTransactions()` не увеличилось) → `exactly_to_limit`.
- `AddTransaction`, `CreateTransaction`, `ListTransactions` (возвращает копию), `Reset`.

Остальные файлы: бюджеты, регистр категорий, погрешность float64, параллельное добавление (`budget_test.go`),
`LoadBudgets` на корректных и 10 видах некорректных данных, полиморфизм `CheckValid` (`validation_test.go`),
консольная демонстрация (`main_test.go`).

**Gateway — интеграционные тесты** (`gateway/internal/api/handlers_test.go`): настоящий роутер со всеми middleware
поверх настоящего пакета ledger, через `httptest.NewRecorder` + `httptest.NewRequest`, а в `TestServerEndToEnd`
через `httptest.NewServer`.

- `TestBudgetsAPI`: `create_ok` (201 + JSON), `create_then_list` (бюджет есть в `GET /api/budgets`), `update_limit`,
  `list_empty` (`[]`), негативные `zero_limit`, `negative_limit`, `empty_category`, `bad_json`, `wrong_type`... → 400 + `{"error":"…"}`.
- `TestTransactionFlow` — основная цепочка: `create_budget` → `ok` (201 + JSON транзакции) → `list` (200 + массив) →
  `exceeded` (409 + `{"error":"budget exceeded"}`, транзакция не сохранилась) → `bad_json` (400) → `exactly_to_limit`.
- `TestTransactionsAPI`: 12 негативных случаев (400), пустой список, дата по умолчанию, тело больше 1 МБ (413).
- `TestRoutingErrors`: 404 и 405 с заголовком `Allow`.
- В **каждом** ответе проверяется `Content-Type: application/json; charset=utf-8` и валидность JSON.

Unit-тесты Gateway: преобразователи DTO (`dto_test.go`), middleware Logging/Recover/JSONContentType/Chain (`middleware_test.go`),
запуск и корректная остановка сервера на свободном порту (`main_test.go`).

### Изоляция и параллельность

- Хранилище ledger глобальное, поэтому в пакет добавлена `ledger.Reset()`. Тесты, которые работают с хранилищем,
  вызывают её в начале теста или подтеста и в `t.Cleanup(ledger.Reset)`. Такие тесты **не** параллельные.
- Тесты, которые не трогают общее состояние (`Validate`, `CheckValid`, DTO, middleware), помечены `t.Parallel()`,
  как и их подтесты.
- Используется только стандартная библиотека, без testify.
