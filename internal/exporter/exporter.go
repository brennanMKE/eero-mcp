// Package exporter serves eero network metrics in the Prometheus text format.
//
// It polls eero on an interval and serves /metrics from the last poll, so a
// Prometheus scrape never reaches the eero API. A failed poll keeps the last good
// series and sets eero_scrape_success to 0; eero_last_success_timestamp_seconds
// tells how old they are.
package exporter

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
	"github.com/brennanMKE/eero-mcp/internal/tools"
)

// Exporter polls one eero network.
type Exporter struct {
	Client   tools.ClientFunc
	Network  string // name or URL; may be empty when the account has one network
	Interval time.Duration
	Log      *slog.Logger

	now func() time.Time

	mu          sync.RWMutex
	series      string // metric lines from the last good poll
	success     bool
	duration    time.Duration
	lastSuccess time.Time
	polls       int
}

// Run polls now and then every Interval until ctx ends.
func (e *Exporter) Run(ctx context.Context) {
	e.Poll(ctx)
	t := time.NewTicker(e.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.Poll(ctx)
		}
	}
}

// Poll reads the network once and updates the served metrics.
func (e *Exporter) Poll(ctx context.Context) {
	now := e.clock()
	start := now()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	series, err := e.collect(ctx)
	dur := now().Sub(start)

	e.mu.Lock()
	defer e.mu.Unlock()
	e.polls++
	e.duration = dur
	e.success = err == nil
	if err != nil {
		if e.Log != nil {
			msg := err.Error()
			if strings.Contains(msg, eeroapi.ErrNotLoggedIn.Error()) {
				msg = tools.NotLoggedInMessage
			}
			e.Log.Error("eero poll failed", "err", msg)
		}
		return
	}
	e.series = series
	e.lastSuccess = now()
}

func (e *Exporter) clock() func() time.Time {
	if e.now != nil {
		return e.now
	}
	return time.Now
}

func (e *Exporter) collect(ctx context.Context) (string, error) {
	c, err := e.Client(ctx)
	if err != nil {
		return "", err
	}
	n, err := tools.ResolveNetwork(ctx, c, e.Network)
	if err != nil {
		return "", err
	}
	st, err := c.NetworkStatus(ctx, n.URL)
	if err != nil {
		return "", err
	}
	eeros, err := c.ListEeros(ctx, n.URL)
	if err != nil {
		return "", err
	}
	devs, err := c.ListDevices(ctx, n.URL)
	if err != nil {
		return "", err
	}
	return render(n.Name, st, eeros, devs), nil
}

// ServeHTTP serves /metrics.
func (e *Exporter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/metrics" {
		if r.URL.Path == "/" {
			fmt.Fprintln(w, "eero-mcp exporter: metrics at /metrics")
			return
		}
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	e.WriteMetrics(w)
}

// WriteMetrics writes the current metrics.
func (e *Exporter) WriteMetrics(w io.Writer) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	io.WriteString(w, e.series)
	success := 0.0
	if e.success {
		success = 1
	}
	b := &builder{}
	b.gauge("eero_scrape_success", "1 if the last poll of the eero API succeeded.", nil, success)
	b.gauge("eero_scrape_duration_seconds", "How long the last poll of the eero API took.", nil, e.duration.Seconds())
	if !e.lastSuccess.IsZero() {
		b.gauge("eero_last_success_timestamp_seconds", "Unix time of the last successful poll; the other eero series are from then.", nil, float64(e.lastSuccess.Unix()))
	}
	io.WriteString(w, b.String())
}

// --- rendering ---

type label struct{ k, v string }

type builder struct {
	strings.Builder
	declared map[string]bool
}

func (b *builder) gauge(name, help string, labels []label, v float64) {
	if b.declared == nil {
		b.declared = map[string]bool{}
	}
	if !b.declared[name] {
		b.declared[name] = true
		fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	}
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(b, `%s="%s"`, l.k, escape(l.v))
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(formatValue(v))
	b.WriteByte('\n')
}

func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

func formatValue(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%g", v)
}

func boolf(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func render(network string, st *eeroapi.NetworkStatus, eeros []eeroapi.Eero, devs []eeroapi.Device) string {
	b := &builder{}
	net := label{"network", network}

	b.gauge("eero_internet_up", "1 if eero reports the internet connection as connected.", []label{net}, boolf(st.InternetHealth == "connected"))
	b.gauge("eero_network_up", "1 if eero reports the network as connected.", []label{net}, boolf(st.Status == "connected"))
	if st.SpeedTest != nil {
		b.gauge("eero_speedtest_down_mbps", "Download speed from eero's last speed test, in Mbit/s.", []label{net}, st.SpeedTest.DownMbps)
		b.gauge("eero_speedtest_up_mbps", "Upload speed from eero's last speed test, in Mbit/s.", []label{net}, st.SpeedTest.UpMbps)
		if t, err := time.Parse(time.RFC3339, st.SpeedTest.At); err == nil {
			b.gauge("eero_speedtest_timestamp_seconds", "Unix time of eero's last speed test.", []label{net}, float64(t.Unix()))
		}
	}
	b.gauge("eero_nodes", "Number of eero units in the network.", []label{net}, float64(st.EeroCount))

	for _, n := range eeros {
		b.gauge("eero_node_up", "1 if the eero unit's status is green.", []label{net,
			{"location", n.Location}, {"model", n.Model}, {"gateway", fmt.Sprint(n.Gateway)}}, boolf(n.Status == "green"))
	}

	// Connected clients by eero, band and connection type.
	type key struct{ eero, band, conn string }
	counts := map[key]int{}
	for _, d := range devs {
		if d.Connected {
			counts[key{d.Eero, d.Band, d.ConnectionType}]++
		}
	}
	keys := make([]key, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, c := keys[i], keys[j]
		if a.eero != c.eero {
			return a.eero < c.eero
		}
		if a.band != c.band {
			return a.band < c.band
		}
		return a.conn < c.conn
	})
	for _, k := range keys {
		b.gauge("eero_clients", "Connected client devices by eero, wifi band and connection type.", []label{net,
			{"eero", k.eero}, {"band", k.band}, {"connection_type", k.conn}}, float64(counts[k]))
	}

	sorted := append([]eeroapi.Device(nil), devs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].MAC < sorted[j].MAC })
	for _, d := range sorted {
		if d.Connected && d.SignalDBm != nil {
			b.gauge("eero_device_signal_dbm", "Wifi signal strength of a connected client device, in dBm.", []label{net,
				{"name", d.Name}, {"mac", d.MAC}, {"eero", d.Eero}, {"band", d.Band}}, float64(*d.SignalDBm))
		}
	}
	return b.String()
}
