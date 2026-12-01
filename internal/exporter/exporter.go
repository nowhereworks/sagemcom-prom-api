package exporter

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sagecom/internal/sagemcom"
)

const (
	cpu                = "Device/DeviceInfo/ProcessStatus/CPUUsage"
	total              = "Device/DeviceInfo/MemoryStatus/Total"
	free               = "Device/DeviceInfo/MemoryStatus/Free"
	uptime             = "Device/DeviceInfo/UpTime"
	model              = "Device/DeviceInfo/ModelName"
	hardware           = "Device/DeviceInfo/HardwareVersion"
	firmware           = "Device/DeviceInfo/SoftwareVersion"
	status             = "Device/Docsis/CableModem/Status"
	downstream         = "Device/Docsis/CableModem/Downstreams"
	upstream           = "Device/Docsis/CableModem/Upstreams"
	ethernetInterfaces = "Device/Ethernet/Interfaces"
	wifiRadios         = "Device/WiFi/Radios"
	docsisInterfaces   = "Device/Docsis/Interfaces"
)

var paths = []string{cpu, total, free, uptime, model, hardware, firmware, status, downstream, upstream, ethernetInterfaces, wifiRadios, docsisInterfaces}

type Reader interface {
	Read(context.Context, []string) (map[string]json.RawMessage, map[string]error, error)
}
type sample struct {
	desc   *prometheus.Desc
	kind   prometheus.ValueType
	value  float64
	labels []string
}
type Exporter struct {
	client                    Reader
	log                       *slog.Logger
	mu                        sync.RWMutex
	samples                   []sample
	up, lastSuccess, duration float64
	errors                    map[string]float64
	desc                      map[string]*prometheus.Desc
}

func New(client Reader, log *slog.Logger) *Exporter {
	e := &Exporter{client: client, log: log, errors: map[string]float64{}, desc: map[string]*prometheus.Desc{}}
	add := func(name, help string, labels ...string) {
		e.desc[name] = prometheus.NewDesc("sagemcom_"+name, help, labels, nil)
	}
	add("cpu_usage_percent", "Reported CPU utilization in percent.")
	add("memory_total_bytes", "Total memory in bytes, assuming firmware reports KiB.")
	add("memory_free_bytes", "Free memory in bytes, assuming firmware reports KiB.")
	add("memory_used_bytes", "Total minus free memory in bytes, not necessarily application usage.")
	add("uptime_seconds", "Time since last router reboot in seconds.")
	add("device_info", "Device information.", "model", "hardware_version", "firmware_version")
	add("docsis_operational", "Whether DOCSIS modem status is OPERATIONAL.")
	add("interface_up", "Whether the router interface reports UP.", "type", "interface")
	add("interface_receive_bytes_total", "Bytes received by the router interface.", "type", "interface")
	add("interface_transmit_bytes_total", "Bytes transmitted by the router interface.", "type", "interface")
	add("docsis_channel_locked", "Whether the DOCSIS channel is locked.", "direction", "channel")
	add("docsis_channel_frequency_hertz", "DOCSIS channel frequency in hertz.", "direction", "channel")
	add("docsis_channel_power_raw", "Power as reported by firmware; units and scaling may vary by modulation.", "direction", "channel")
	add("docsis_channel_bandwidth_raw", "Channel bandwidth as reported by firmware; units are unverified.", "direction", "channel")
	add("docsis_channel_symbol_rate_raw", "Channel symbol rate as reported by firmware; units are unverified.", "direction", "channel")
	add("docsis_channel_modulation_info", "Channel modulation as reported by firmware.", "direction", "channel", "modulation")
	add("docsis_downstream_snr_decibels", "Downstream channel signal-to-noise ratio in decibels.", "channel")
	for _, n := range []string{"unerrored", "correctable", "uncorrectable"} {
		add("docsis_downstream_"+n+"_codewords_total", "Downstream "+n+" codewords reported by the router.", "channel")
	}
	add("up", "Whether the latest collection returned the required system fields.")
	add("last_success_timestamp_seconds", "Unix time of last successful collection.")
	add("collection_duration_seconds", "Duration of the last collection in seconds.")
	add("collection_errors_total", "Collection errors by bounded reason.", "reason")
	return e
}

func (e *Exporter) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range e.desc {
		ch <- d
	}
}
func (e *Exporter) Collect(ch chan<- prometheus.Metric) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, s := range e.samples {
		ch <- prometheus.MustNewConstMetric(s.desc, s.kind, s.value, s.labels...)
	}
	for name, value := range map[string]float64{"up": e.up, "last_success_timestamp_seconds": e.lastSuccess, "collection_duration_seconds": e.duration} {
		ch <- prometheus.MustNewConstMetric(e.desc[name], prometheus.GaugeValue, value)
	}
	for reason, count := range e.errors {
		ch <- prometheus.MustNewConstMetric(e.desc["collection_errors_total"], prometheus.CounterValue, count, reason)
	}
}

func number(v json.RawMessage) (float64, bool) {
	var n float64
	if json.Unmarshal(v, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0, false
	}
	return n, true
}
func text(v json.RawMessage) string { var s string; _ = json.Unmarshal(v, &s); return s }

type channel struct {
	ChannelID     int      `json:"ChannelID"`
	LockStatus    *bool    `json:"LockStatus"`
	Frequency     *float64 `json:"Frequency"`
	Power         *float64 `json:"PowerLevel"`
	Bandwidth     *float64 `json:"BandWidth"`
	SymbolRate    *float64 `json:"SymbolRate"`
	Modulation    string   `json:"Modulation"`
	SNR           *float64 `json:"SNR"`
	Unerrored     *float64 `json:"UnerroredCodewords"`
	Correctable   *float64 `json:"CorrectableCodewords"`
	Uncorrectable *float64 `json:"UncorrectableCodewords"`
}

type networkInterface struct {
	Alias  string `json:"Alias"`
	Role   string `json:"Role"`
	Status string `json:"Status"`
	Stats  struct {
		Received json.RawMessage `json:"BytesReceived"`
		Sent     json.RawMessage `json:"BytesSent"`
	} `json:"Stats"`
}

func counter(v json.RawMessage) (float64, bool) {
	if n, ok := number(v); ok {
		return n, math.Trunc(n) == n
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return float64(n), err == nil
}

func (e *Exporter) Poll(ctx context.Context) {
	start := time.Now()
	values, failures, err := e.client.Read(ctx, paths)
	var samples []sample
	reason := ""
	add := func(name string, kind prometheus.ValueType, value float64, labels ...string) {
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			samples = append(samples, sample{e.desc[name], kind, value, labels})
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			reason = "timeout"
		case errors.Is(err, sagemcom.ErrAuthentication):
			reason = "authentication"
		default:
			reason = "request"
		}
	} else {
		c, cok := number(values[cpu])
		t, tok := number(values[total])
		f, fok := number(values[free])
		u, uok := number(values[uptime])
		if !cok || c > 100 || !tok || t == 0 || !fok || f > t || !uok {
			reason = "required_fields"
		} else {
			add("cpu_usage_percent", prometheus.GaugeValue, c)
			add("memory_total_bytes", prometheus.GaugeValue, t*1024)
			add("memory_free_bytes", prometheus.GaugeValue, f*1024)
			add("memory_used_bytes", prometheus.GaugeValue, (t-f)*1024)
			add("uptime_seconds", prometheus.GaugeValue, u)
			if m, h, fw := text(values[model]), text(values[hardware]), text(values[firmware]); m != "" && h != "" && fw != "" {
				add("device_info", prometheus.GaugeValue, 1, m, h, fw)
			}
			if s := text(values[status]); s != "" {
				v := float64(0)
				if s == "OPERATIONAL" {
					v = 1
				}
				add("docsis_operational", prometheus.GaugeValue, v)
			}
			for _, group := range []struct{ path, kind string }{
				{ethernetInterfaces, "lan"}, {wifiRadios, "wifi"}, {docsisInterfaces, "wan"},
			} {
				var interfaces []networkInterface
				if json.Unmarshal(values[group.path], &interfaces) != nil {
					continue
				}
				seen := map[string]bool{}
				for _, iface := range interfaces {
					if iface.Alias == "" || seen[iface.Alias] {
						continue
					}
					if group.kind == "lan" {
						port, err := strconv.Atoi(strings.TrimPrefix(iface.Alias, "PHY"))
						if !strings.HasPrefix(iface.Alias, "PHY") || err != nil || port <= 0 || iface.Role != "LAN" {
							continue
						}
					}
					if group.kind == "wan" && iface.Role != "EROUTER" {
						continue
					}
					seen[iface.Alias] = true
					switch iface.Status {
					case "UP":
						add("interface_up", prometheus.GaugeValue, 1, group.kind, iface.Alias)
					case "DOWN", "DORMANT", "LOWERLAYERDOWN", "DISABLED", "ERROR", "NOTPRESENT":
						add("interface_up", prometheus.GaugeValue, 0, group.kind, iface.Alias)
					}
					for name, value := range map[string]json.RawMessage{
						"interface_receive_bytes_total":  iface.Stats.Received,
						"interface_transmit_bytes_total": iface.Stats.Sent,
					} {
						if n, ok := counter(value); ok {
							add(name, prometheus.CounterValue, n, group.kind, iface.Alias)
						}
					}
				}
			}
			for _, direction := range []string{"downstream", "upstream"} {
				path := downstream
				if direction == "upstream" {
					path = upstream
				}
				var channels []channel
				if json.Unmarshal(values[path], &channels) != nil {
					continue
				}
				seen := map[string]bool{}
				for _, ch := range channels {
					if ch.ChannelID <= 0 {
						continue
					}
					id := strconv.Itoa(ch.ChannelID)
					if seen[id] {
						continue
					}
					seen[id] = true
					if ch.LockStatus != nil {
						v := float64(0)
						if *ch.LockStatus {
							v = 1
						}
						add("docsis_channel_locked", prometheus.GaugeValue, v, direction, id)
					}
					if ch.Frequency != nil && *ch.Frequency >= 0 {
						add("docsis_channel_frequency_hertz", prometheus.GaugeValue, *ch.Frequency, direction, id)
					}
					if ch.Power != nil {
						add("docsis_channel_power_raw", prometheus.GaugeValue, *ch.Power, direction, id)
					}
					if ch.Bandwidth != nil && *ch.Bandwidth > 0 {
						add("docsis_channel_bandwidth_raw", prometheus.GaugeValue, *ch.Bandwidth, direction, id)
					}
					if ch.SymbolRate != nil && *ch.SymbolRate > 0 {
						add("docsis_channel_symbol_rate_raw", prometheus.GaugeValue, *ch.SymbolRate, direction, id)
					}
					if ch.Modulation != "" {
						add("docsis_channel_modulation_info", prometheus.GaugeValue, 1, direction, id, ch.Modulation)
					}
					if direction == "downstream" {
						if ch.SNR != nil {
							add("docsis_downstream_snr_decibels", prometheus.GaugeValue, *ch.SNR, id)
						}
						for name, v := range map[string]*float64{"unerrored": ch.Unerrored, "correctable": ch.Correctable, "uncorrectable": ch.Uncorrectable} {
							if v != nil && *v >= 0 {
								add("docsis_downstream_"+name+"_codewords_total", prometheus.CounterValue, *v, id)
							}
						}
					}
				}
			}
		}
	}
	e.mu.Lock()
	e.duration = time.Since(start).Seconds()
	if reason != "" {
		e.up = 0
		e.samples = nil
		e.errors[reason]++
	} else {
		e.up = 1
		e.samples = samples
		e.lastSuccess = float64(time.Now().Unix())
		if len(failures) > 0 {
			e.errors["partial"]++
		}
	}
	e.mu.Unlock()
	if reason != "" {
		e.log.Warn("router collection failed", "reason", reason)
	} else if len(failures) > 0 {
		e.log.Warn("router collection partially successful", "failed_fields", len(failures))
	}
}

func (e *Exporter) Run(ctx context.Context, interval, timeout time.Duration) {
	poll := func() { c, cancel := context.WithTimeout(ctx, timeout); defer cancel(); e.Poll(c) }
	poll()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}
