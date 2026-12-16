package eeroapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arvarik/eero-go/eero"
)

func TestMapErr(t *testing.T) {
	auth := fmt.Errorf("account: %w", &eero.APIError{HTTPStatusCode: 401, Code: 401, Message: "error.session.invalid"})
	if !errors.Is(mapErr(auth), ErrNotLoggedIn) {
		t.Fatal("401 must map to ErrNotLoggedIn")
	}
	other := &eero.APIError{HTTPStatusCode: 503, Code: 503}
	if got := mapErr(other); got != other {
		t.Fatalf("other errors pass through, got %v", got)
	}
	if mapErr(nil) != nil {
		t.Fatal("nil stays nil")
	}
}

func decodeDevice(t *testing.T, js string) Device {
	t.Helper()
	var d eero.Device
	if err := json.Unmarshal([]byte(js), &d); err != nil {
		t.Fatal(err)
	}
	return device(d)
}

func TestDeviceWireless(t *testing.T) {
	d := decodeDevice(t, `{
		"mac": "aa:bb:cc:dd:ee:ff", "manufacturer": "Apple", "ip": "192.168.4.20",
		"nickname": "Brennan's iPhone", "hostname": "iphone",
		"connected": true, "wireless": true, "connection_type": "wireless",
		"source": {"location": "Office"},
		"profile": {"url": "/2.2/networks/1/profiles/2", "name": "Adults"},
		"connectivity": {"rx_bitrate": "866.7 MBit/s", "signal": "-62 dBm", "score_bars": 4, "frequency": 5180,
			"tx_rate_info": {"rate_bps": 650000000}},
		"interface": {"frequency": "5", "frequency_unit": "GHz"}
	}`)
	if d.Name != "Brennan's iPhone" || d.Eero != "Office" || d.Profile != "Adults" || d.IP != "192.168.4.20" {
		t.Fatalf("basic fields: %+v", d)
	}
	if d.SignalDBm == nil || *d.SignalDBm != -62 || d.Band != "5GHz" || d.SignalBars == nil || *d.SignalBars != 4 {
		t.Fatalf("link quality: %+v", d)
	}
	if d.RxBitrate != "866.7 MBit/s" || d.TxBitrate != "650 Mbit/s" {
		t.Fatalf("bitrates: rx %q tx %q", d.RxBitrate, d.TxBitrate)
	}
}

func TestDeviceOmitsMissing(t *testing.T) {
	// Wired, no nickname or hostname: name falls back to MAC, no wifi fields.
	d := decodeDevice(t, `{"mac": "11:22:33:44:55:66", "connected": true, "wireless": false,
		"connectivity": {"signal": "", "score_bars": 0}}`)
	if d.Name != "11:22:33:44:55:66" || d.ConnectionType != "wired" {
		t.Fatalf("fallbacks: %+v", d)
	}
	if d.SignalDBm != nil || d.Band != "" || d.RxBitrate != "" || d.TxBitrate != "" || d.SignalBars != nil {
		t.Fatalf("no invented link quality: %+v", d)
	}
	b, _ := json.Marshal(d)
	for _, k := range []string{"signal_dbm", "band", "rx_bitrate", "tx_bitrate", "signal_bars", "manufacturer"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("%s should be omitted: %s", k, b)
		}
	}

	// Offline wireless device: no live link quality even if stale values exist.
	d = decodeDevice(t, `{"mac": "x", "connected": false, "wireless": true,
		"connectivity": {"signal": "-80 dBm", "frequency": 2412}}`)
	if d.SignalDBm != nil || d.Band != "" {
		t.Fatalf("offline device has no link quality: %+v", d)
	}
}

func TestBand(t *testing.T) {
	cases := []struct {
		mhz        int
		freq, unit string
		want       string
	}{
		{2437, "", "", "2.4GHz"},
		{5745, "", "", "5GHz"},
		{5955, "", "", "6GHz"},
		{0, "2.4", "GHz", "2.4GHz"},
		{0, "5", "GHz", "5GHz"},
		{0, "6", "GHz", "6GHz"},
		{0, "5180", "MHz", "5GHz"},
		{0, "", "", ""},
		{0, "junk", "GHz", ""},
	}
	for _, c := range cases {
		if got := band(c.mhz, c.freq, c.unit); got != c.want {
			t.Errorf("band(%d, %q, %q) = %q, want %q", c.mhz, c.freq, c.unit, got, c.want)
		}
	}
}

func TestNetworkStatus(t *testing.T) {
	var d eero.NetworkDetails
	err := json.Unmarshal([]byte(`{
		"name": "Home", "status": "connected",
		"health": {"internet": {"status": "connected", "isp_up": true}},
		"speed": {"date": "2026-12-01T10:00:00Z", "down": {"value": 940.04, "units": "Mbps"}, "up": {"value": 0.5, "units": "Gbps"}},
		"updates": {"has_update": true, "update_to_firmware": "v7.1"},
		"dns": {"mode": "automatic", "parent": {"ips": ["1.1.1.1"]}},
		"premium_dns": {"dns_policies": {"ad_block": true}},
		"eeros": {"count": 3}
	}`), &d)
	if err != nil {
		t.Fatal(err)
	}
	s := networkStatus(&d)
	if s.Name != "Home" || s.InternetHealth != "connected" || s.EeroCount != 3 || s.DNSMode != "automatic" {
		t.Fatalf("fields: %+v", s)
	}
	if s.SpeedTest == nil || s.SpeedTest.DownMbps != 940 || s.SpeedTest.UpMbps != 500 || s.SpeedTest.At != "2026-12-01T10:00:00Z" {
		t.Fatalf("speed: %+v", s.SpeedTest)
	}
	if s.UpdateStatus != "update available (v7.1)" {
		t.Fatalf("update status: %q", s.UpdateStatus)
	}
	if s.AdBlock == nil || !*s.AdBlock {
		t.Fatal("ad block")
	}
}

func TestNewWithoutToken(t *testing.T) {
	if _, err := New(""); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("want ErrNotLoggedIn, got %v", err)
	}
}

func TestRetry(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{0, 0, 0}
	defer func() { retryDelays = old }()
	ctx := context.Background()

	calls := 0
	v, err := retry(ctx, func() (int, error) {
		calls++
		if calls < 3 {
			return 0, fmt.Errorf("account: %w", &eero.APIError{HTTPStatusCode: 504, Code: 504})
		}
		return 7, nil
	})
	if err != nil || v != 7 || calls != 3 {
		t.Fatalf("504s are retried: v=%d err=%v calls=%d", v, err, calls)
	}

	calls = 0
	_, err = retry(ctx, func() (int, error) {
		calls++
		return 0, &eero.APIError{HTTPStatusCode: 401, Code: 401}
	})
	if err == nil || calls != 1 {
		t.Fatalf("auth errors are not retried: calls=%d", calls)
	}

	calls = 0
	_, err = retry(ctx, func() (int, error) {
		calls++
		return 0, &eero.APIError{HTTPStatusCode: 503}
	})
	if err == nil || calls != 4 {
		t.Fatalf("gives up after the last delay: calls=%d", calls)
	}
}

func TestProfileMembers(t *testing.T) {
	var ps []eero.Profile
	if err := json.Unmarshal([]byte(`[{"url":"/2.2/networks/1/profiles/2","name":"IoT","device_count":1,
		"devices":[{"mac":"aa:aa:aa:aa:aa:aa","nickname":"Plug","connected":true}]}]`), &ps); err != nil {
		t.Fatal(err)
	}
	p := ps[0]
	prof := Profile{Name: p.Name}
	for _, d := range p.Devices {
		prof.Devices = append(prof.Devices, ProfileMember{Name: deviceName(d), MAC: d.MAC, Connected: d.Connected})
	}
	if len(prof.Devices) != 1 || prof.Devices[0].Name != "Plug" || !prof.Devices[0].Connected {
		t.Fatalf("members: %+v", prof.Devices)
	}
}
