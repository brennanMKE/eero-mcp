package eeroapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/arvarik/eero-go/eero"
)

// New returns a Client backed by eero-go, restoring the session from userToken.
// An empty token gives ErrNotLoggedIn.
func New(userToken string) (Client, error) {
	if userToken == "" {
		return nil, ErrNotLoggedIn
	}
	c, err := eero.NewClient()
	if err != nil {
		return nil, err
	}
	if err := c.SetSessionCookie(userToken); err != nil {
		return nil, err
	}
	return &client{c: c}, nil
}

// PendingLogin is a login that is waiting for the code eero sent.
type PendingLogin struct {
	c     *eero.Client
	token string
}

// StartLogin asks eero to send a verification code to identifier (an email
// address or phone number). It returns ErrAmazonLogin when the account signs in
// with Amazon instead.
func StartLogin(ctx context.Context, identifier string) (*PendingLogin, error) {
	c, err := eero.NewClient()
	if err != nil {
		return nil, err
	}
	res, err := c.Auth.Login(ctx, identifier)
	if err != nil {
		var apiErr *eero.APIError
		if errors.As(err, &apiErr) && apiErr.Message == "error.login.unknown" {
			return nil, ErrAmazonLogin
		}
		return nil, fmt.Errorf("login: %w", err)
	}
	if res.UserToken == "" {
		return nil, errors.New("login: eero returned no session")
	}
	return &PendingLogin{c: c, token: res.UserToken}, nil
}

// Verify sends the code and, when eero accepts it, returns the user token to save.
func (p *PendingLogin) Verify(ctx context.Context, code string) (string, error) {
	if err := p.c.Auth.Verify(ctx, code); err != nil {
		return "", fmt.Errorf("verify: %w", err)
	}
	return p.token, nil
}

type client struct {
	c *eero.Client

	mu       sync.Mutex
	nets     []Network
	netsTime time.Time
}

// networksTTL is how long the account's network list is reused. Every tool call
// resolves its network first, so this saves an account request per call.
const networksTTL = 5 * time.Minute

// retryDelays are the waits between attempts of a read that failed with a
// temporary error. Writes are never retried.
var retryDelays = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second}

// retry runs a read, trying again after a temporary failure: HTTP 429 or 5xx
// from eero, or a network error.
func retry[T any](ctx context.Context, f func() (T, error)) (T, error) {
	v, err := f()
	for _, d := range retryDelays {
		if err == nil || !temporary(err) {
			break
		}
		select {
		case <-ctx.Done():
			return v, err
		case <-time.After(d):
		}
		v, err = f()
	}
	return v, err
}

func temporary(err error) bool {
	var apiErr *eero.APIError
	if errors.As(err, &apiErr) {
		return apiErr.HTTPStatusCode == 429 || apiErr.HTTPStatusCode >= 500
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF)
}

// mapErr turns an eero auth failure into ErrNotLoggedIn.
func mapErr(err error) error {
	var apiErr *eero.APIError
	if errors.As(err, &apiErr) && apiErr.IsAuthError() {
		return ErrNotLoggedIn
	}
	return err
}

func (c *client) ListNetworks(ctx context.Context) ([]Network, error) {
	c.mu.Lock()
	if c.nets != nil && time.Since(c.netsTime) < networksTTL {
		nets := append([]Network(nil), c.nets...)
		c.mu.Unlock()
		return nets, nil
	}
	c.mu.Unlock()

	acct, err := retry(ctx, func() (*eero.Account, error) { return c.c.Account.Get(ctx) })
	if err != nil {
		return nil, mapErr(err)
	}
	nets := make([]Network, 0, len(acct.Networks.Data))
	for _, n := range acct.Networks.Data {
		nets = append(nets, Network{Name: n.Name, URL: n.URL})
	}
	c.mu.Lock()
	c.nets, c.netsTime = nets, time.Now()
	c.mu.Unlock()
	return append([]Network(nil), nets...), nil
}

func (c *client) NetworkStatus(ctx context.Context, networkURL string) (*NetworkStatus, error) {
	d, err := retry(ctx, func() (*eero.NetworkDetails, error) { return c.c.Network.Get(ctx, networkURL) })
	if err != nil {
		return nil, mapErr(err)
	}
	return networkStatus(d), nil
}

func (c *client) ListEeros(ctx context.Context, networkURL string) ([]Eero, error) {
	d, err := retry(ctx, func() (*eero.NetworkDetails, error) { return c.c.Network.Get(ctx, networkURL) })
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]Eero, 0, len(d.Eeros.Data))
	for _, n := range d.Eeros.Data {
		out = append(out, eeroNode(n))
	}
	return out, nil
}

func (c *client) ListDevices(ctx context.Context, networkURL string) ([]Device, error) {
	ds, err := retry(ctx, func() ([]eero.Device, error) { return c.c.Device.List(ctx, networkURL) })
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]Device, 0, len(ds))
	for _, d := range ds {
		out = append(out, device(d))
	}
	return out, nil
}

func (c *client) ListProfiles(ctx context.Context, networkURL string) ([]Profile, error) {
	ps, err := retry(ctx, func() ([]eero.Profile, error) { return c.c.Profile.List(ctx, networkURL) })
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]Profile, 0, len(ps))
	for _, p := range ps {
		count := p.DeviceCount
		if count == 0 {
			count = len(p.Devices)
		}
		out = append(out, Profile{Name: p.Name, URL: p.URL, Paused: p.Paused, DeviceCount: count})
	}
	return out, nil
}

func (c *client) PauseProfile(ctx context.Context, profileURL string) error {
	return mapErr(c.c.Profile.Pause(ctx, profileURL))
}

func (c *client) UnpauseProfile(ctx context.Context, profileURL string) error {
	return mapErr(c.c.Profile.Unpause(ctx, profileURL))
}

func (c *client) RebootNetwork(ctx context.Context, networkURL string) error {
	return mapErr(c.c.Network.Reboot(ctx, networkURL))
}

// --- conversions from eero-go types ---

func networkStatus(d *eero.NetworkDetails) *NetworkStatus {
	name := d.DisplayName
	if name == "" {
		name = d.Name
	}
	s := &NetworkStatus{
		Name:           name,
		Status:         d.Status,
		InternetHealth: d.Health.Internet.Status,
		DNSMode:        d.DNS.Mode,
		DNS:            d.DNS.Parent.IPs,
		EeroCount:      d.Eeros.Count,
	}
	if s.EeroCount == 0 {
		s.EeroCount = len(d.Eeros.Data)
	}
	if d.Speed.Up.Value > 0 || d.Speed.Down.Value > 0 {
		s.SpeedTest = &Speed{
			DownMbps: toMbps(d.Speed.Down),
			UpMbps:   toMbps(d.Speed.Up),
		}
		if !d.Speed.Date.IsZero() {
			s.SpeedTest.At = d.Speed.Date.Format(time.RFC3339)
		}
	}
	u := d.Updates
	switch {
	case u.UpdateRequired:
		s.UpdateStatus = "update required"
	case u.HasUpdate:
		s.UpdateStatus = "update available"
	case u.TargetFirmware != "" || u.ManifestResource != "":
		s.UpdateStatus = "up to date"
	}
	if (u.UpdateRequired || u.HasUpdate) && u.UpdateToFirmware != "" {
		s.UpdateStatus += " (" + u.UpdateToFirmware + ")"
	}
	adBlock := d.PremiumDNS.DNSPolicies.AdBlock || d.PremiumDNS.AdBlockSettings.Enabled
	s.AdBlock = &adBlock
	return s
}

func toMbps(m eero.SpeedMeasurement) float64 {
	v := m.Value
	switch strings.ToLower(strings.TrimSpace(m.Units)) {
	case "gbps", "gbit/s":
		v *= 1000
	case "kbps", "kbit/s":
		v /= 1000
	case "bps", "bit/s":
		v /= 1e6
	}
	return math.Round(v*10) / 10
}

func eeroNode(n eero.EeroNode) Eero {
	return Eero{
		Model:    n.Model,
		Location: n.Location,
		Gateway:  n.Gateway,
		Primary:  n.IsPrimaryNode,
		Status:   n.Status,
		IP:       n.IPAddress,
	}
}

func device(d eero.Device) Device {
	out := Device{
		Name:           deviceName(d),
		Manufacturer:   str(d.Manufacturer),
		MAC:            d.MAC,
		IP:             str(d.IP),
		Connected:      d.Connected,
		Eero:           d.Source.Location,
		ConnectionType: d.ConnectionType,
		Profile:        d.Profile.Name,
	}
	if out.IP == "" {
		out.IP = d.IPv4
	}
	if out.IP == "" && len(d.IPs) > 0 {
		out.IP = d.IPs[0]
	}
	if out.Eero == "" {
		out.Eero = d.Source.DisplayName
	}
	if out.ConnectionType == "" {
		if d.Wireless {
			out.ConnectionType = "wireless"
		} else if d.Connected {
			out.ConnectionType = "wired"
		}
	}

	// Link quality applies only to a device that is on wifi now.
	if d.Connected && d.Wireless {
		cn := d.Connectivity
		if dbm, ok := parseDBm(cn.Signal); ok {
			out.SignalDBm = &dbm
		} else if cn.SignalAvg != nil {
			if dbm, ok := parseDBm(*cn.SignalAvg); ok {
				out.SignalDBm = &dbm
			}
		}
		out.Band = band(cn.Frequency, d.Interface.Frequency, d.Interface.FrequencyUnit)
		out.RxBitrate = strings.TrimSpace(cn.RxBitrate)
		if out.RxBitrate == "" {
			out.RxBitrate = bitrate(cn.RxRateInfo.RateBps)
		}
		out.TxBitrate = bitrate(cn.TxRateInfo.RateBps)
		if cn.ScoreBars > 0 {
			bars := cn.ScoreBars
			out.SignalBars = &bars
		}
	}
	return out
}

func deviceName(d eero.Device) string {
	for _, p := range []*string{d.Nickname, d.DisplayName, d.Hostname, d.ModelName} {
		if s := str(p); s != "" {
			return s
		}
	}
	return d.MAC
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// parseDBm reads a signal such as "-55 dBm" or "-55".
func parseDBm(s string) (int, bool) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.Atoi(f[0])
	if err != nil || v >= 0 {
		return 0, false
	}
	return v, true
}

// band names the wifi band from the channel frequency in MHz, or failing that
// from the interface frequency and its unit.
func band(mhz int, freq, unit string) string {
	ghz := float64(mhz) / 1000
	if mhz <= 0 {
		f, err := strconv.ParseFloat(strings.TrimSpace(freq), 64)
		if err != nil || f <= 0 {
			return ""
		}
		ghz = f
		if strings.EqualFold(strings.TrimSpace(unit), "MHz") {
			ghz = f / 1000
		}
	}
	switch {
	case ghz < 2 || ghz > 7.2:
		return ""
	case ghz < 3:
		return "2.4GHz"
	case ghz < 5.925:
		return "5GHz"
	default:
		return "6GHz"
	}
}

func bitrate(bps *int64) string {
	if bps == nil || *bps <= 0 {
		return ""
	}
	return strconv.FormatFloat(float64(*bps)/1e6, 'f', -1, 64) + " Mbit/s"
}
