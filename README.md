# X Кубок CTF России 2026 — Школьный финал (04.12.2026)

## Задачи

### City Grid (`services/city-grid/`)

Основная задача. Один Skipper-таск на всю игру, 21 поколение WASM-прошивки (C, Rust, C++, AssemblyScript, TinyGo, Zig, Go, Grain, D, Embedded Swift, Nim). Python-хост, SQLite, 3D-фронтенд города, 210 раундов.

Автор: [@balbesik](https://github.com/balbesik)

- [Сервис](services/city-grid/README.md)
- [Чекер](checkers/city-grid/)
- [Эксплойты](sploits/city-grid/)

### RadioUzel (`services/radio-uzel/`)

Областной радиоузел: Asterisk PBX, C-ядро вещания, kernel-модуль телеметрии, пропатченный PostgreSQL. SIP/RTP, IVR, web API.

Автор: [@devopn](https://github.com/devopn)

- [Описание и деплой](services/radio-uzel/README.md)
- [Дизайн сервиса](services/radio-uzel/radio-service-design.md)
- [Чекер](checkers/radio-uzel/)
- [Эксплойты](sploits/radio-uzel/)

### Aether (`services/aether/`)

Erlang-сервис сотовой сети. Базовые станции, handover, диагностика, upgrade через сеть.

Автор: [@cfrt_dev](https://github.com/cfrt_dev)

- [Чекер](checkers/aether/)
- [Эксплойты](sploits/aether/)

### AquaFlux (`services/aquaflux/`)

Go/K8s сервис контроля качества воды. CRD, RBAC, webhook-адмишены, несколько контроллеров.

Автор: [@cfrt_dev](https://github.com/cfrt_dev)

- [Чекер](checkers/aquaflux/)
- [Эксплойты](sploits/aquaflux/)

## Структура

```
├── services/          # исходники командных сервисов
│   ├── city-grid/     # City Grid
│   ├── radio-uzel/    # RadioUzel
│   ├── aether/        # Aether (Erlang)
│   └── aquaflux/      # AquaFlux (Go/K8s)
├── checkers/          # чекер каждого сервиса
└── sploits/           # эксплойты (solution-код)
```

## Деплой

Каждый сервис собирается независимо, см. README внутри `services/<задача>/`.
