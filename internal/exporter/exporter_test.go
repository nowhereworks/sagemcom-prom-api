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
