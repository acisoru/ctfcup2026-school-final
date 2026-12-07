# Чекер radio-uzel

Чекер для A/D-сервиса RadioUzel.

```bash
go build -o checker .
./checker info
./checker check <host>
./checker put <host> <flag_id> <flag> <vuln>
./checker get <host> <flag_id> <flag> <vuln>
```

Чекер ходит по HTTPS на порт 8443 с закреплением сертификата и регистрирует нового корреспондента под каждое действие.
