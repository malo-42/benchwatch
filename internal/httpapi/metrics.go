package httpapi

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Values of the route label for the requests that no route matched.
const (
	routeWeb  = "web"  // a file of the dashboard
	routeNone = "none" // a 404 or a 405
)

// metrics are the Prometheus metrics of the API. The route label is the
// pattern of the route, like "GET /api/runs/{id}", never the path: its
// values stay few whatever the clients ask for.
type metrics struct {
	requests *prometheus.CounterVec   // benchwatch_http_requests_total{route, code}
	duration *prometheus.HistogramVec // benchwatch_http_request_duration_seconds{route}
}

// newMetrics creates the metrics of the API, with the number of open event
// streams of h, and registers them in reg.
func newMetrics(reg prometheus.Registerer, h *hub) *metrics {
	m := &metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "benchwatch_http_requests_total",
			Help: "HTTP requests answered by the API, by route and status code.",
		}, []string{"route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "benchwatch_http_request_duration_seconds",
			Help:    "Time taken to answer an HTTP request, by route. Event streams are left out: they last minutes by design.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route"}),
	}
	streams := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "benchwatch_event_streams",
		Help: "Event streams open on this process.",
	}, func() float64 { return float64(h.streams()) })
	reg.MustRegister(m.requests, m.duration, streams)
	return m
}

// observe records an answered request. A nil m records nothing.
func (m *metrics) observe(route string, status int, elapsed time.Duration, stream bool) {
	if m == nil {
		return
	}
	m.requests.WithLabelValues(route, strconv.Itoa(status)).Inc()
	if !stream {
		m.duration.WithLabelValues(route).Observe(elapsed.Seconds())
	}
}
