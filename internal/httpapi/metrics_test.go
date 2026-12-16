package httpapi

import (
	"net/http"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// metricValue returns the value of the series of the metric name in reg
// whose labels include labels: the value of a counter or a gauge, the
// count of a histogram. ok is false if there is no such series.
func metricValue(t *testing.T, reg prometheus.Gatherer, name string, labels map[string]string) (v float64, ok bool) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range families {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			got := make(map[string]string)
			for _, l := range m.GetLabel() {
				got[l.GetName()] = l.GetValue()
			}
			if !includes(got, labels) {
				continue
			}
			switch {
			case m.Counter != nil:
				return m.GetCounter().GetValue(), true
			case m.Gauge != nil:
				return m.GetGauge().GetValue(), true
			case m.Histogram != nil:
				return float64(m.GetHistogram().GetSampleCount()), true
			}
		}
	}
	return 0, false
}

// includes reports whether every label of want is in got, with its value.
func includes(got, want map[string]string) bool {
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestMetrics(t *testing.T) {
	log, _ := testLogger()
	cfg := testConfig()
	reg := prometheus.NewRegistry()
	cfg.Metrics = reg
	cfg.Web = webFiles()
	s := New(nil, cfg, log)
	h := s.Handler()

	do(t, h, "GET", "/healthz", nil)
	do(t, h, "GET", "/healthz", nil)
	do(t, h, "GET", "/api/me", nil)         // 401
	do(t, h, "GET", "/runs/12", nil)        // the dashboard
	do(t, h, "GET", "/api/nope", nil)       // 404
	do(t, h, "DELETE", "/api/repos/1", nil) // 405
	do(t, h, "GET", "/assets/gone.js", nil) // a file of the dashboard that is missing
	for _, tt := range []struct {
		route, code string
		want        float64
	}{
		{"GET /healthz", "200", 2},
		{"GET /api/me", "401", 1},
		{"web", "200", 1},
		{"web", "404", 1},
		{"none", "404", 1},
		{"none", "405", 1},
	} {
		got, _ := metricValue(t, reg, "benchwatch_http_requests_total", map[string]string{"route": tt.route, "code": tt.code})
		if got != tt.want {
			t.Errorf("requests{route=%q, code=%q} = %v, want %v", tt.route, tt.code, got, tt.want)
		}
	}
	if n, _ := metricValue(t, reg, "benchwatch_http_request_duration_seconds", map[string]string{"route": "GET /healthz"}); n != 2 {
		t.Errorf("durations of GET /healthz: %v, want 2", n)
	}

	sub, err := s.hub.subscribe(7)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := metricValue(t, reg, "benchwatch_event_streams", nil); n != 1 {
		t.Errorf("benchwatch_event_streams = %v with one stream", n)
	}
	s.hub.unsubscribe(sub)
	if n, _ := metricValue(t, reg, "benchwatch_event_streams", nil); n != 0 {
		t.Errorf("benchwatch_event_streams = %v after the stream", n)
	}
}

func TestNoMetrics(t *testing.T) {
	log, _ := testLogger()
	h := New(nil, testConfig(), log).Handler()
	if w := do(t, h, "GET", "/healthz", nil); w.Code != http.StatusOK {
		t.Errorf("healthz without metrics: %d", w.Code)
	}
}
