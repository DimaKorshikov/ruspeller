# Changelog

Все заметные изменения в `ruspell` фиксируются в этом файле.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), а проект следует [Semantic Versioning 2.0.0](https://semver.org/lang/ru/).

## [Unreleased]

### Добавлено

- Первичная инициализация публичного репозитория `ruspell` (MIT, Go `1.23`, 0 внешних зависимостей).
- Контракт версионирования в `version.go` (`Version = "0.1.0-dev"`, `ABIVersion = 1`, `ModelSchemaVersion = 1`) и smoke-тест `version_test.go`.
- Архитектурное исследование рынка, точных бенчмарков `AI Forever SAGE`, архитектуры `JamSpell` и Яндекс.Спеллера, а также обоснование выбора Go: `docs/research/2026-11-29-landscape-and-architecture.md`.
- Дорожная карта `ROADMAP.md` с Gate-критериями (Zero-Harm / Broken Rate < 0.5%) и единой политикой версионирования.
