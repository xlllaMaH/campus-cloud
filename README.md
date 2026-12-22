# University PaaS

Платформа для студенческих веб-проектов: подключаешь публичный репозиторий GitHub с Dockerfile и получаешь ссылку. Приложение запускается при первом обращении и останавливается после простоя.

## Сервисы

| Папка | Язык | Отвечает за |
|---|---|---|
| `services/core-api` | Python, FastAPI | вход, проекты, webhook, деплои, панель |
| `services/build-service` | Go | сборка и публикация образов |
| `services/runtime-gateway` | Go | прокси, запуск и остановка контейнеров |

## Запуск

1. Создайте GitHub OAuth App с callback `http://localhost:8000/auth/callback`.
2. Скопируйте `.env.example` в `.env` и заполните.
3. `docker compose up -d --build`
4. Откройте `http://localhost:8000`.

Для webhook нужен публичный адрес (например, туннель): `<адрес>/webhooks/github`, тип `application/json`, событие push.

## Безопасность

Сборщик и gateway имеют доступ к Docker socket. Запускайте только репозитории, которым доверяете.
