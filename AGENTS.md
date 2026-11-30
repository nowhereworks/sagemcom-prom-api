# Project context

This project is a Go Prometheus exporter for a Claro Sagemcom F@ST 3896
(`FAST3896-15`) router. It reads the router's authenticated JSON API and
exposes cached metrics for Prometheus and Grafana.

## Directives

# Directives

- Keep things as simple as possible
- Always commit and push after work
- When making modifications, change as little as possible in order to achieve goals
- Always persist any useful data for future sessions 

## Structure and operation

- `cmd/sagemcom-exporter/`: configuration, HTTP server, and shutdown wiring.
- `internal/config/`: environment and optional `.env` configuration.
- `internal/sagemcom/`: authenticated, batched, read-only API client.
- `internal/exporter/`: periodic polling and Prometheus metrics.
- `README.md`: configuration, deployment, and metric caveats.
- `grafana/sagemcom-dashboard.json`: importable Prometheus dashboard.
- `compose.yaml` and `prometheus.example.yml`: deployment examples.

Run `go run ./cmd/sagemcom-exporter` or `docker compose up -d --build`.
The default metrics endpoint is `http://127.0.0.1:9780/metrics`.
Validate changes with `go test -race ./...` and `go vet ./...`.

## Safety and known limitations

- Preserve the existing `.env`; it contains credentials. Never commit it or
  log passwords, authentication material, or raw router response bodies.
- Keep the exporter read-only: do not add configuration writes, resets, or
  reboots without an explicit request. Restrict access to the management
  interface and exporter; the router's HTTP API lacks transport encryption.
- API collection of uptime, memory, CPU, and DOCSIS channel metrics has been
  tested on the router. CPU returned zero in initial samples; freshness is
  unverified. Memory values are provisionally interpreted as KiB.
- Temperature sensors reported disabled with invalid timestamps. Do not
  present their values as valid temperatures without further validation.
- DOCSIS power values are exposed raw because units and scaling may differ,
  especially for OFDMA. Do not assume uniform thresholds.
- Poll failures remove cached router measurements rather than exposing stale
  values. `sagemcom_up` reports collection health independently of scrape
  health.
