# Сторонние компоненты

| Компонент | Лицензия | Где используется |
|---|---|---|
| zapret (bol-van) — `winws`, `nfqws`, `tpws` | MIT | Windows: бинарники в `bin/`; macOS: основа движка `utunws` |
| zapret-discord-youtube (Flowseal) — стратегии и списки | MIT | `strategies.json`, `lists/` |
| zapret-mac-discord-youtube (Flowseal) — macOS-движок `utunws` | MIT | macOS: собирается в отдельном репозитории `zapret-macos-engine`, подключается как бинарь по `macos/engine.lock` |
| tg-ws-proxy (Flowseal) | MIT | `core/tgproxy` |
| WinDivert | LGPL-3.0 / GPL-2.0 | Windows: `bin/WinDivert*.sys`, `bin/WinDivert.dll` и комплект `bin/zapret2/2.0.0/bin/` |
| gorilla/websocket | BSD-2-Clause | `core/tgproxy` |
| quic-go / qpack | MIT | Проверка HTTP/3 в подборе стратегий Windows. Тексты лицензий в `assets/licenses/`. |
| Go x/crypto, x/net, x/text | BSD-3-Clause | Зависимости HTTP/3. Тексты лицензий в `assets/licenses/`. |
| Комплект Windows zapret2 ([Flowseal 2.0.0](https://github.com/Flowseal/zapret-discord-youtube/releases/tag/2.0.0)) | MIT для движка и материалов Flowseal | Оригинальный движок, Lua и бинарные шаблоны в `bin/zapret2/2.0.0/`. Уведомления о лицензиях в [LICENSE.txt](bin/zapret2/2.0.0/LICENSE.txt). SHA-256 исходного архива Flowseal — `d684dd566ff286a4c4fc5615e06455058859f01e98142e2853468a9509ac3d70`. |
| Cygwin (`cygwin1.dll`) | [LGPL-3.0 или новее](https://cygwin.com/licensing.html) | Библиотека Windows в `bin/zapret2/2.0.0/bin/`. |

Полные тексты лицензий и копирайты — в `LICENSE` и в репозитории соответствующего компонента.
