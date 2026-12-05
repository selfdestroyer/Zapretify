# Техническая архитектура Zapretify

Документ описывает внутреннее устройство, архитектурные слои, механизм совмещения двух ключевых технологий (**`zapret`** и **`tg-ws-proxy`**), межпроцессное взаимодействие (IPC) и спецификацию внутренних API приложения **Zapretify**.

---

## 1. Архитектурная концепция: объединение двух разных технологий

Главная инженерная задача Zapretify — устранить фрагментацию инструментов обхода цензуры и объединить **два принципиально различных механизма** в один стабильный процесс:

1. **L3/L4/L7 Пакетная десинхронизация (`zapret`)**:
   - Работает на уровне сетевого адаптера через драйвер ядра **WinDivert**.
   - Не направляет трафик на сторонние прокси/VPN-серверы, сохраняя 100% скорости домашнего канала.
   - Модифицирует заголовки TCP/UDP пакетов (TLS ClientHello, QUIC, STUN), ослепляя системы ТСПУ/DPI для YouTube, Discord и веб-сайтов.

2. **L7 Прикладной транспортный туннель (`tg-ws-proxy`)**:
   - Работает как локальный прокси-сервер на уровне приложения.
   - Перехватывает бинарный протокол Telegram MTProto и упаковывает его в защищенное соединение **WebSocket (WSS)** через Cloudflare CDN/Workers.
   - Обеспечивает бесперебойную работу Telegram даже в условиях полной блокировки официальных IP-адресов дата-центров (DC1–DC5) или сигнатур протокола MTProto.

---

## 2. Общая схема потоков данных и сетевого разделения

```mermaid
graph TD
    subgraph "Клиентские приложения"
        Browser["Веб-браузеры / Приложения"]
        Discord["Discord (Чат / Медиа / Голос)"]
        Telegram["Telegram Desktop (MTProto)"]
    end

    subgraph "Zapretify (Единый Go Host Process)"
        API["Встроенный HTTP REST API (127.0.0.1:порт)"]
        UI["WebView2 Frontend (Edge Chromium)"]
        Tray["Win32 Shell Notify Icon"]
        
        AppCtrl["Главный оркестратор (app.go)"]
        
        subgraph "Ядро 1: Zapret Manager"
            ZapretProc["Process Runner / Service Runner"]
            StratReg["Реестр стратегий Flowseal"]
            Bench["AutoBenchmark движок"]
            Upstream["Flowseal Updater"]
        end
        
        subgraph "Ядро 2: tg-ws-proxy Server"
            TCPListener["Локальный TCP Listener (:1080)"]
            WSTunnel["WebSocket / H2 Dialer"]
            PayloadPipe["Pipelining & Buffering"]
        end
    end

    subgraph "Драйверы и системный уровень"
        WinDivertDriver["Драйвер ядра WinDivert64.sys"]
        WinwsBin["winws.exe (bol-van)"]
    end

    subgraph "Внешние сети"
        YouTubeCDN["YouTube / Google CDN"]
        DiscordVoice["Discord Voice Servers"]
        CFEdge["Cloudflare Edge CDN / Workers (WSS)"]
        TGDatacenters["Telegram DCs (DC1..DC5)"]
    end

    UI --- API
    Tray --> AppCtrl
    API --> AppCtrl

    AppCtrl --> ZapretProc
    AppCtrl --> TCPListener

    %% Zapret Path
    Browser -->|"TCP 80/443"| WinDivertDriver
    Discord -->|"TCP/UDP Голос и STUN"| WinDivertDriver
    WinDivertDriver ---|"Перехват и десинхронизация"| WinwsBin
    WinwsBin -->|"Фальшивые пакеты / Сплит TLS / Fake QUIC"| YouTubeCDN
    WinwsBin -->|"STUN десинхронизация"| DiscordVoice

    %% Telegram WS Proxy Path
    Telegram -->|"Прямой MTProto TCP"| TCPListener
    TCPListener --> WSTunnel
    WSTunnel -->|"WSS over TLS (Маскировка HTTPS)"| CFEdge
    CFEdge -->|"Форвардинг пакетов"| TGDatacenters
```

---

## 3. Ключевые подсистемы ядра

### 3.1. Подсистема Zapret (`core/zapret`)

- **Zapret 1** запускается через `bin/winws.exe`. Для этого ядра доступен обычный запуск и системная служба Windows.
- **Zapret 2** запускается через `bin/zapret2/2.0.0/bin/winws2.exe`. Его каталог стратегий и Lua-модули загружаются из комплекта Flowseal. Для запуска используется обычный процесс.
- Когда в настройках Windows включён запуск свёрнутым, приложение использует `app.launch_zapret` и `app.launch_telegram` для автозапуска компонентов. Ошибка запуска одного компонента не мешает попытке запуска другого. Если стратегия ещё не выбрана, Zapret не запускается.
- Режим ядра фильтрует реестр стратегий и кандидатов подбора. Комбинированный режим включает стратегии обоих ядер. Конкретный процесс определяется выбранной стратегией.
- Для путей и диапазонов портов применяются макросы `%BIN%`, `%LISTS%`, `%GameFilterTCP%` и `%GameFilterUDP%`. Для Zapret 2 команда также подставляет путь к Lua и параметры YouTube WS. Настройка YouTube WS видна при выбранной стратегии Zapret 2.

### 3.2. Подсистема `tg-ws-proxy` (`core/tgproxy`)

- Локальный MTProto-прокси работает на Go с использованием `gorilla/websocket`. По умолчанию он слушает `127.0.0.1:1443`.
- Для Cloudflare-маршрута транспорт **«Авто»** пробует WSS и при предусмотренном сбое переходит на WS. Режимы **«Только WSS»** и **«Только WS»** фиксируют транспорт. Маршруты берутся из встроенного набора и настроек пользователя.
- В полном подборе доступность Telegram-маршрута по WSS и получение 64 КиБ данных через Cloudflare проверяются отдельно. Результат WSS описывает доступность маршрута по этому транспорту. Работа приложения Telegram зависит и от других доступных путей.

### 3.3. Автоматический подбор стратегий (`core/zapret/tester.go`)

1. Запоминается состояние Zapret. На Windows после временной остановки обхода выполняется базовый замер.
2. Приложение поочерёдно запускает стратегии выбранного ядра. После проверки целей тестовый процесс останавливается.
3. На Windows до пяти лидеров проходят ещё два прогона. Рейтинг учитывает успешные замеры и потерю доступа к контрольному сайту. Измеренная скорость видео может повлиять на порядок близких результатов.
4. На финальном прогоне отдельно выводятся доступность видеосервера YouTube по IPv4 и IPv6 и результат запроса HTTP/3. Если доступен видеопоток, скачивание до 256 КиБ используется для замера скорости. Отсутствие образца отображается как отдельный статус. Результат QUIC выводится как диагностика.
5. Результаты сохраняются в `test_results.txt`, рекомендация — в `last_benchmark.json`. После завершения или отмены восстанавливается предыдущее состояние Zapret.

### 3.4. Обновления (`core/updater`)

- **Приложение Windows** опрашивает список релизов GitHub, пропускает черновики и предварительные релизы. Версия определяется по имени Windows Setup или Portable. Из подходящих файлов выбирается самая новая версия. При одинаковой версии приоритет у Setup.
- **Базы Flowseal** подготавливаются отдельно от рабочих файлов. Перед применением сохраняется снимок списков, каталога стратегий и бинарных шаблонов. Неполная загрузка не применяется. Откат меняет рабочие базы и сохранённый снимок местами. Пользовательские списки в снимок не входят.
- При запуске синхронизатор стартует в фоне, если включена настройка `app.auto_update_assets`.
- На Windows ручное обновление может восстановить **комплект Zapret 2**. Архив закреплён по версии и SHA-256. Перед заменой проверяются контрольные суммы файлов. Результат проверки комплекта отображается отдельно от результата обновления баз.

### 3.5. Win32 и оконный уровень (`window_windows.go`)
- **WebView2 Integration**: встраивание легковесного веб-движка Microsoft Edge Chromium.
- **Windows DWM Dark Mode**: вызов `DwmSetWindowAttribute(hwnd, DWMWA_USE_IMMERSIVE_DARK_MODE, ...)` для отображения нативного тёмного заголовка окна.
- **Системный трей Windows**:
  - Регистрация иконки через `Shell_NotifyIconW`.
  - Обработка клика правой кнопкой мыши (`WM_RBUTTONUP`) с вызовом нативного меню (`TrackPopupMenuEx`).
  - Асинхронные команды включения/выключения Zapret и Telegram прокси.

---

### 3.6. Архитектура внедрения зависимостей (Dependency Injection)
- Структура `App` инкапсулирует состояние и зависимости приложения:
  - `cfg *config.Config` — конфигурационный профиль;
  - `runner *zapret.ProcessRunner` — жизненный цикл фонового процесса `winws.exe`;
  - `registry *zapret.StrategyRegistry` — реестр доступных стратегий десинхронизации;
  - `tgServer *tgproxy.Server` — встроенный сервер MTProto WebSocket прокси.
- Конструктор `NewAppWith(cfg, runner, registry, tgServer)` позволяет изолированно создавать экземпляры приложения в unit-тестах с использованием mock-объектов и `httptest.Server`, без глобальных побочных эффектов.

### 3.7. Модель безопасности локального API (`security_middleware.go`)
- **Защита от DNS Rebinding**:
  - Строгая валидация заголовка `Host`. Разрешены только `127.0.0.1:<port>` и `localhost:<port>`. Любые внешние домены отклоняются с кодом `403 Forbidden`.
- **Защита от CSRF и межсайтовых запросов из браузера**:
  - Проверка заголовков `Origin` и `Sec-Fetch-Site`. Запросы с происхождением `null` (песочницы iframe, file URI) и `cross-site` блокируются.
- **Сессионная аутентификация**:
  - При старте генерируется криптографически стойкий 16-байтный случайный токен сессии (`sessionToken`), передаваемый WebView2 через query-параметр при инициализации.
  - Все последующие AJAX/Fetch вызовы к `/api/*` обязаны передавать заголовок `X-Zapretify-Token`. Вызовы без токена или с неверным токеном отклоняются с кодом `401 Unauthorized`.
- **Защита от отказа в обслуживании (DoS)**:
  - Ограничение размера тела запросов: не более 1 МБ для конфигурации (`/api/config`) и не более 5 МБ для списков (`/api/lists`).
  - Строгая валидация HTTP методов: мутационные маршруты требуют `POST` (возвращая `405 Method Not Allowed` при `GET`), а маршруты чтения требуют `GET`.

---

## 4. Спецификация внутреннего REST API (`api.go`)

| Метод | Эндпоинт | Описание |
|---|---|---|
| `GET` | `/api/status` | Статус Zapret, TG-прокси, версии, ссылки подключения и активности подбора (`benchmark`) |
| `GET` | `/api/config` | Текущая конфигурация приложения (`config.json`) |
| `POST` | `/api/config` | Сохранение настроек (поддержка частичного обновления, лимит 1 МБ) |
| `GET` | `/api/zapret/strategies` | Список доступных стратегий Flowseal с параметрами |
| `POST` | `/api/zapret/start?strategy=...` | Запуск нужного движка с выбранной стратегией |
| `POST` | `/api/zapret/stop` | Остановка процесса или службы Zapret |
| `POST` | `/api/zapret/install-service?strategy=...` | Установка системной службы Windows zapret |
| `POST` | `/api/zapret/remove-service` | Удаление системной службы Windows zapret |
| `POST` | `/api/zapret/force-kill` | Аварийный сброс: завершение всех процессов `winws.exe` в системе (единственное место глобального `taskkill`) |
| `POST` | `/api/zapret/reset-drivers` | Полный сброс драйвера ядра WinDivert и связанных служб |
| `POST` | `/api/zapret/benchmark?strategy=...&method=...&targets=...` | Асинхронный запуск теста одной стратегии (`{"status":"started"}`) |
| `GET` | `/api/zapret/benchmark/status` | Получение статуса и результатов теста одной стратегии |
| `POST` | `/api/zapret/benchmark-all?method=...&targets=...` | Асинхронный подбор стратегий выбранного ядра. На Windows JSON может содержать `video_sample`. |
| `GET` | `/api/zapret/benchmark-all/status` | Прогресс, базовый замер, рейтинг и дополнительные результаты YouTube |
| `POST` | `/api/zapret/benchmark-all/stop` | Остановка подбора; результаты по проверенным стратегиям сохраняются |
| `GET` | `/api/zapret/benchmark-all/last` | Итог последнего подбора из `last_benchmark.json` (`null`, если подбора не было) |
| `GET` | `/api/zapret/targets?group=...` | Получение списка контрольных адресов по группам |
| `POST` | `/api/zapret/open-test-log` | Открытие файла `test_results.txt` в системном редакторе |
| `GET` | `/api/zapret/test-log` | Чтение содержимого `test_results.txt` |
| `GET` | `/api/zapret/ipset-mode` | Получение текущего режима IPSet (`none`, `loaded`, `any`) |
| `POST` | `/api/zapret/ipset-mode?mode=...` | Переключение режима IPSet |
| `POST` | `/api/tg/start` | Запуск локального MTProto WebSocket прокси-сервера |
| `POST` | `/api/tg/stop` | Остановка локального MTProto WebSocket прокси-сервера |
| `GET` | `/api/tg/ping` | Замер задержки (RTT) до дата-центров Telegram (DC1–DC5) |
| `GET` | `/api/diagnostics` | Проверка TCP Timestamps, WinDivert и конфликтов GoodbyeDPI |
| `POST` | `/api/platform/restart-admin` | Перезапуск приложения с запросом прав администратора |
| `POST` | `/api/platform/fix-tcp` | Автоматическая оптимизация сетевого стека Windows (TCP Timestamps) |
| `GET` | `/api/updater/check` | Проверка версии приложения. На Windows учитываются только подходящие файлы стабильных релизов. |
| `POST` | `/api/updater/assets` | Запуск фоновой синхронизации хост-листов и стратегий из upstream Flowseal (возвращает `{"status":"started"}`) |
| `GET` | `/api/updater/assets/status` | Статус синхронизации: `running`, `done`, `summary`, `error` и результат проверки комплекта `engine` на Windows |
| `GET` | `/api/lists?file=...` | Чтение содержимого хост-листа |
| `POST` | `/api/lists?file=...` | Сохранение хост-листа (белый список разрешенных файлов) |
| `GET` | `/api/logs` | Чтение последних строк журнала `zapretify.log` |
| `POST` | `/api/logs/clear` | Очистка журнала событий |
| `GET` | `/api/debug-report` | Формирование сводного диагностического отчета для отладки |
| `POST` | `/api/open-url?url=...` | Безопасное открытие внешнего URL (проверка разрешенных хостов) |
| `POST` | `/api/app/force-exit` | Корректное завершение работы приложения со всеми дочерними службами |

