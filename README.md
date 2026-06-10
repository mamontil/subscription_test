# Subscription Aggregator Service

Микросервис для агрегации данных об онлайн-подписках пользователей. Написан на Go с использованием роутера `go-chi` и СУБД PostgreSQL.

## Стек технологий
* Go 1.23
* PostgreSQL
* Docker & Docker Compose
* Swagger / OpenAPI 3.0

## Как запустить

1. Клонируйте репозиторий.
2. Создайте файл `.env` в корне проекта на основе примера:
   ```bash
   cp .env.example .env
3. Запустите сервис одной командой (база данных поднимется и миграции накатятся автоматически):
   ```bash
   docker compose up --build
