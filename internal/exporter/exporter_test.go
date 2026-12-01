package exporter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

type fakeReader struct {
	values map[string]json.RawMessage
	err    error
}

func (f *fakeReader) Read(context.Context, []string) (map[string]json.RawMessage, map[string]error, error) {
	return f.values, nil, f.err
}
func raw(s string) json.RawMessage { return json.RawMessage(s) }
func TestPollAndFailure(t *testing.T) {
	f := &fakeReader{values: map[string]json.RawMessage{
		cpu: raw("12"), total: raw("100"), free: raw("25"), uptime: raw("200"),
		downstream: raw(`[{"ChannelID":1,"LockStatus":true,"PowerLevel":-3.5,"SNR":40,"UncorrectableCodewords":3}]`),
	}}
	e := New(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Poll(context.Background())
	reg := prometheus.NewRegistry()
	reg.MustRegister(e)
	metrics, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, m := range metrics {
		if len(m.Metric) > 0 && m.Metric[0].Gauge != nil {
			got[m.GetName()] = m.Metric[0].Gauge.GetValue()
		}
	}
	if got["sagemcom_up"] != 1 || got["sagemcom_memory_used_bytes"] != 75*1024 || got["sagemcom_docsis_channel_power_raw"] != -3.5 {
		t.Fatalf("unexpected metrics: %v", got)
	}
	f.err = errors.New("offline")
	e.Poll(context.Background())
	metrics, err = reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metrics {
		if m.GetName() == "sagemcom_uptime_seconds" {
			t.Fatal("stale uptime exported")
		}
		if m.GetName() == "sagemcom_up" && m.Metric[0].Gauge.GetValue() != 0 {
			t.Fatal("up should be zero")
		}
	}
}

func TestInvalidMemory(t *testing.T) {
	f := &fakeReader{values: map[string]json.RawMessage{cpu: raw("0"), total: raw("10"), free: raw("11"), uptime: raw("1")}}
	e := New(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Poll(context.Background())
	if e.up != 0 || e.errors["required_fields"] != 1 {
		t.Fatal("invalid memory accepted")
	}
}

func TestDOCSISChannelDetails(t *testing.T) {
	f := &fakeReader{values: map[string]json.RawMessage{
		cpu: raw("0"), total: raw("10"), free: raw("5"), uptime: raw("1"),
		downstream: raw(`[{"ChannelID":1,"BandWidth":6000000,"SymbolRate":5360,"Modulation":"Qam256"},{"ChannelID":2,"BandWidth":0,"SymbolRate":0},{"ChannelID":1,"BandWidth":123}]`),
		upstream:   raw(`[{"ChannelID":1,"SymbolRate":2560,"Modulation":"atdma"},{"ChannelID":2,"SymbolRate":0,"Modulation":"ofdma"}]`),
	}}
	e := New(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Poll(context.Background())
	reg := prometheus.NewRegistry()
	reg.MustRegister(e)
	metrics, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, family := range metrics {
		for _, m := range family.Metric {
			labels := map[string]string{}
			for _, label := range m.Label {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["direction"] != "" && m.Gauge != nil {
				got[family.GetName()+"/"+labels["direction"]+"/"+labels["channel"]+"/"+labels["modulation"]] = m.Gauge.GetValue()
			}
		}
	}
	want := map[string]float64{
		"sagemcom_docsis_channel_bandwidth_raw/downstream/1/":         6000000,
		"sagemcom_docsis_channel_symbol_rate_raw/downstream/1/":       5360,
		"sagemcom_docsis_channel_symbol_rate_raw/upstream/1/":         2560,
		"sagemcom_docsis_channel_modulation_info/downstream/1/Qam256": 1,
		"sagemcom_docsis_channel_modulation_info/upstream/1/atdma":    1,
		"sagemcom_docsis_channel_modulation_info/upstream/2/ofdma":    1,
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected channel metrics: %v", got)
	}
	for k, v := range want {
		if actual, ok := got[k]; !ok || actual != v {
			t.Errorf("%s = %v, present=%v; want %v", k, actual, ok, v)
		}
	}
}

func TestInterfaceMetrics(t *testing.T) {
	f := &fakeReader{values: map[string]json.RawMessage{
		cpu: raw("0"), total: raw("10"), free: raw("5"), uptime: raw("1"),
		ethernetInterfaces: raw(`[{"Alias":"PHY1","Role":"LAN","Status":"DORMANT","Stats":{"BytesReceived":"123","BytesSent":456}},{"Alias":"PRIVBR0","Role":"LAN","Status":"UP"},{"Alias":"PHY1","Role":"LAN","Status":"UP"}]`),
		wifiRadios:         raw(`[{"Alias":"RADIO2G4","Status":"UP","Stats":{"BytesReceived":"invalid","BytesSent":"900"}},{"Alias":"RADIO5G","Status":"UNKNOWN"}]`),
		docsisInterfaces:   raw(`[{"Alias":"EROUTER","Role":"EROUTER","Status":"UP"},{"Alias":"CM","Role":"CM","Status":"UP"}]`),
	}}
	e := New(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Poll(context.Background())
	reg := prometheus.NewRegistry()
	reg.MustRegister(e)
	metrics, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, family := range metrics {
		for _, m := range family.Metric {
			labels := map[string]string{}
			for _, label := range m.Label {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["type"] == "" {
				continue
			}
			key := family.GetName() + "/" + labels["type"] + "/" + labels["interface"]
			if m.Gauge != nil {
				got[key] = m.Gauge.GetValue()
			} else if m.Counter != nil {
				got[key] = m.Counter.GetValue()
			}
		}
	}
	want := map[string]float64{
		"sagemcom_interface_up/lan/PHY1":                        0,
		"sagemcom_interface_receive_bytes_total/lan/PHY1":       123,
		"sagemcom_interface_transmit_bytes_total/lan/PHY1":      456,
		"sagemcom_interface_up/wifi/RADIO2G4":                   1,
		"sagemcom_interface_transmit_bytes_total/wifi/RADIO2G4": 900,
		"sagemcom_interface_up/wan/EROUTER":                     1,
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected interface metrics: %v", got)
	}
	for k, v := range want {
		if actual, ok := got[k]; !ok || actual != v {
			t.Errorf("%s = %v, present=%v; want %v", k, actual, ok, v)
		}
	}
}
