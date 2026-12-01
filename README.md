# Sagemcom Prometheus exporter

Read-only exporter for the Sagemcom JSON API, tested with Claro FAST3896-15.
It polls independently of scrapes and exposes cached metrics at `/metrics`.

## Run

Set `USERNAME` and `PASSWORD` in `.env` (see `.env.example`), or provide
environment variables. Environment variables override `.env`.

```sh
go run ./cmd/sagemcom-exporter
curl http://127.0.0.1:9780/metrics
```

Or use `docker compose up -d --build`. Both examples restrict the published
port to localhost. Adjust `LISTEN_ADDRESS` and firewall rules if Prometheus
runs on another host. For Prometheus in a separate container, use an
appropriate Docker network and exporter service address; its own `localhost`
is not the host. See `prometheus.example.yml`.

## Grafana dashboard

Import `grafana/sagemcom-dashboard.json` via **Dashboards → New → Import**,
select the Prometheus datasource scraping this exporter, and choose the job
and instance in the dashboard. Set the Prometheus datasource's scrape interval
to match your actual scrape interval so Grafana's rate queries use an
appropriate window. Missing optional metrics display as no data.

| Variable | Default |
| --- | --- |
| `USERNAME`, `PASSWORD` | Required |
| `ROUTER_URL` | `http://192.168.254.1` |
| `LISTEN_ADDRESS` | `127.0.0.1:9780` |
| `POLL_INTERVAL` | `60s` |
| `POLL_TIMEOUT` | `15s` |
| `LOG_LEVEL` | `info` (`debug`, `info`, `warn`, `error`) |

The router uses HTTP: its authentication exchange and monitoring data travel
over the LAN without transport encryption. Restrict router and exporter access
to a trusted network. Do not commit `.env`; container environment variables
may also be visible to users with container runtime access.

## Metrics and caveats

System metrics include CPU percent, total/free/used memory in bytes, uptime,
device information, and DOCSIS operational status. Memory is converted from
the router's raw values **assuming KiB**; validate this against the UI. Used
means total minus free, including memory used for caches. CPU returned zero
in initial checks, so its freshness remains unverified.

DOCSIS channel metrics include lock status, frequency, raw power, bandwidth,
symbol rate, modulation, downstream SNR and codeword counters. Bandwidth and
symbol rate are exposed as raw values because their units are unverified;
missing and zero values are omitted. The firmware's modulation field may not
describe all OFDMA profiles. The tested router did not expose upstream SNR:
it is measured at the provider's CMTS, so no upstream SNR is fabricated.
Power is deliberately named `power_raw`: firmware
encoding and units may differ across channel types, especially OFDMA. Counters
may reset on reboot. Examples for Grafana:

```promql
sagemcom_cpu_usage_percent
100 * sagemcom_memory_used_bytes / sagemcom_memory_total_bytes
sagemcom_uptime_seconds / 3600
sagemcom_docsis_downstream_snr_decibels
rate(sagemcom_docsis_downstream_uncorrectable_codewords_total[5m])
```

Temperature is intentionally omitted: the discovered sensors were disabled
and had invalid update timestamps. `sagemcom_up` indicates a successful poll
of required system fields, while `up` is Prometheus's scrape health. When a
poll fails, router metrics are removed, and `sagemcom_last_success_timestamp_seconds`
and `sagemcom_collection_errors_total` support troubleshooting. Optional fields
may be absent independently. No settings, reboots, or backups are performed.

### Network interfaces

`sagemcom_interface_up` reports status for physical LAN ports (`PHY1`, etc.),
Wi-Fi radios, and the DOCSIS eRouter WAN interface. Receive and transmit byte
counters are exposed as `sagemcom_interface_receive_bytes_total` and
`sagemcom_interface_transmit_bytes_total`, labeled by `type` and `interface`.
IN means received by the router and OUT means transmitted by it. Counters can
reset, and radio counter freshness and completeness have not been verified.
Do not sum LAN and Wi-Fi traffic: it can count the same traffic twice.

The tested firmware did not expose byte counters on its DOCSIS WAN interface.
Bridge/IP counters are not necessarily total WAN traffic, so WAN traffic is
omitted rather than reported inaccurately. An unknown or unavailable status
or counter is omitted, not treated as zero.

```promql
8 * rate(sagemcom_interface_receive_bytes_total{type="lan"}[5m])
8 * rate(sagemcom_interface_transmit_bytes_total{type="wifi"}[5m])
```
