package exporter

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
)

type fake struct {
	fail  error
	calls int
}

func (f *fake) ListNetworks(context.Context) ([]eeroapi.Network, error) {
	f.calls++
	if f.fail != nil {
		return nil, f.fail
	}
	return []eeroapi.Network{{Name: "Home", URL: "/2.2/networks/1"}}, nil
}

func (f *fake) NetworkStatus(context.Context, string) (*eeroapi.NetworkStatus, error) {
	return &eeroapi.NetworkStatus{Name: "Home", Status: "connected", InternetHealth: "connected", EeroCount: 2,
		SpeedTest: &eeroapi.Speed{DownMbps: 808.2, UpMbps: 967.3, At: "2026-12-15T11:07:08Z"}}, nil
}

func (f *fake) ListEeros(context.Context, string) ([]eeroapi.Eero, error) {
	return []eeroapi.Eero{
		{Model: "eero 6", Location: "Living Room", Gateway: true, Status: "green"},
		{Model: "eero 6 Extender", Location: "Bedroom", Status: "red"},
	}, nil
}

func (f *fake) ListDevices(context.Context, string) ([]eeroapi.Device, error) {
	sig := -69
	return []eeroapi.Device{
		{Name: `Echo "Show"`, MAC: "aa:00", Connected: true, Eero: "Bedroom", Band: "5GHz", ConnectionType: "wireless", SignalDBm: &sig},
		{Name: "Phone", MAC: "aa:01", Connected: true, Eero: "Bedroom", Band: "5GHz", ConnectionType: "wireless"},
		{Name: "NAS", MAC: "aa:02", Connected: true, Eero: "Living Room", ConnectionType: "wired"},
		{Name: "Gone", MAC: "aa:03", Connected: false, Eero: "Bedroom", Band: "5GHz", ConnectionType: "wireless", SignalDBm: &sig},
	}, nil
}

func (f *fake) ListProfiles(context.Context, string) ([]eeroapi.Profile, error) { return nil, nil }
func (f *fake) ListReservations(context.Context, string) ([]eeroapi.Reservation, error) {
	return nil, nil
}
func (f *fake) PauseProfile(context.Context, string) error   { panic("exporter must not write") }
func (f *fake) UnpauseProfile(context.Context, string) error { panic("exporter must not write") }
func (f *fake) RebootNetwork(context.Context, string) error  { panic("exporter must not write") }
func (f *fake) CreateReservation(context.Context, string, eeroapi.Reservation) error {
	panic("exporter must not write")
}
func (f *fake) DeleteReservation(context.Context, string) error     { panic("exporter must not write") }
func (f *fake) CreateProfile(context.Context, string, string) error { panic("exporter must not write") }
func (f *fake) RenameProfile(context.Context, string, string) error { panic("exporter must not write") }
func (f *fake) DeleteProfile(context.Context, string) error         { panic("exporter must not write") }
func (f *fake) SetProfileDevices(context.Context, string, []string) error {
	panic("exporter must not write")
}

func scrape(t *testing.T, e *Exporter) string {
	t.Helper()
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("scrape: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	return rec.Body.String()
}

func TestMetrics(t *testing.T) {
	f := &fake{}
	e := &Exporter{Client: func(context.Context) (eeroapi.Client, error) { return f, nil }, Interval: time.Minute}
	e.Poll(context.Background())
	out := scrape(t, e)

	for _, want := range []string{
		`eero_internet_up{network="Home"} 1`,
		`eero_speedtest_down_mbps{network="Home"} 808.2`,
		`eero_speedtest_up_mbps{network="Home"} 967.3`,
		`eero_speedtest_timestamp_seconds{network="Home"} 1797332828`,
		`eero_node_up{network="Home",location="Living Room",model="eero 6",gateway="true"} 1`,
		`eero_node_up{network="Home",location="Bedroom",model="eero 6 Extender",gateway="false"} 0`,
		`eero_clients{network="Home",eero="Bedroom",band="5GHz",connection_type="wireless"} 2`,
		`eero_clients{network="Home",eero="Living Room",band="",connection_type="wired"} 1`,
		`eero_device_signal_dbm{network="Home",name="Echo \"Show\"",mac="aa:00",eero="Bedroom",band="5GHz"} -69`,
		`eero_scrape_success 1`,
		"# TYPE eero_clients gauge",
	} {
		if !strings.Contains(out, want+"\n") && !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	if strings.Count(out, "eero_device_signal_dbm{") != 1 {
		t.Errorf("only connected devices with a signal get a signal series:\n%s", out)
	}
	if strings.Count(out, "# TYPE eero_node_up gauge") != 1 {
		t.Error("HELP/TYPE once per metric")
	}

	// Scrapes are served from the cache, never from eero.
	before := f.calls
	scrape(t, e)
	scrape(t, e)
	if f.calls != before {
		t.Fatal("a scrape must not call eero")
	}
}

func TestFailedPollKeepsLastGood(t *testing.T) {
	f := &fake{}
	e := &Exporter{Client: func(context.Context) (eeroapi.Client, error) { return f, nil }, Interval: time.Minute}
	e.Poll(context.Background())
	f.fail = errors.New("eero: HTTP 504")
	e.Poll(context.Background())
	out := scrape(t, e)
	if !strings.Contains(out, "eero_scrape_success 0") || !strings.Contains(out, `eero_internet_up{network="Home"} 1`) ||
		!strings.Contains(out, "eero_last_success_timestamp_seconds ") {
		t.Fatalf("failed poll: %s", out)
	}
}

func TestNotLoggedIn(t *testing.T) {
	e := &Exporter{Client: func(context.Context) (eeroapi.Client, error) { return nil, eeroapi.ErrNotLoggedIn }, Interval: time.Minute}
	e.Poll(context.Background())
	out := scrape(t, e)
	if !strings.Contains(out, "eero_scrape_success 0") || strings.Contains(out, "eero_internet_up") || strings.Contains(out, "eero_last_success") {
		t.Fatalf("not logged in: %s", out)
	}
}
