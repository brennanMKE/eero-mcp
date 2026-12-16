package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
)

// fake is an in-memory eeroapi.Client. It records writes instead of making them.
type fake struct {
	nets     []eeroapi.Network
	status   map[string]*eeroapi.NetworkStatus
	eeros    []eeroapi.Eero
	devices  []eeroapi.Device
	profiles []eeroapi.Profile
	resv     []eeroapi.Reservation
	ignore   bool  // writes return success but change nothing
	err      error // returned by every call when set

	writes   []string // profile writes, in order
	created  []eeroapi.Reservation
	deleted  []string
	paused   []string
	unpaused []string
	rebooted []string
}

func (f *fake) ListNetworks(context.Context) ([]eeroapi.Network, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append([]eeroapi.Network(nil), f.nets...), nil
}

func (f *fake) NetworkStatus(_ context.Context, u string) (*eeroapi.NetworkStatus, error) {
	if f.err != nil {
		return nil, f.err
	}
	if s, ok := f.status[u]; ok {
		return s, nil
	}
	return &eeroapi.NetworkStatus{Status: "connected"}, nil
}

func (f *fake) ListEeros(context.Context, string) ([]eeroapi.Eero, error) { return f.eeros, f.err }
func (f *fake) ListDevices(context.Context, string) ([]eeroapi.Device, error) {
	return f.devices, f.err
}
func (f *fake) ListProfiles(context.Context, string) ([]eeroapi.Profile, error) {
	return f.profiles, f.err
}

func (f *fake) ListReservations(context.Context, string) ([]eeroapi.Reservation, error) {
	return append([]eeroapi.Reservation(nil), f.resv...), f.err
}

func (f *fake) CreateReservation(_ context.Context, _ string, r eeroapi.Reservation) error {
	f.created = append(f.created, r)
	if f.err != nil {
		return f.err
	}
	if !f.ignore {
		r.URL = "/2.2/networks/1/reservations/" + strings.ReplaceAll(r.MAC, ":", "")
		f.resv = append(f.resv, r)
	}
	return nil
}

func (f *fake) DeleteReservation(_ context.Context, u string) error {
	f.deleted = append(f.deleted, u)
	if f.err != nil {
		return f.err
	}
	if !f.ignore {
		kept := f.resv[:0]
		for _, r := range f.resv {
			if r.URL != u {
				kept = append(kept, r)
			}
		}
		f.resv = kept
	}
	return nil
}

func (f *fake) CreateProfile(_ context.Context, _ string, name string) error {
	f.writes = append(f.writes, "create "+name)
	if f.err != nil || f.ignore {
		return f.err
	}
	f.profiles = append(f.profiles, eeroapi.Profile{Name: name, URL: fmt.Sprintf("/2.2/networks/1/profiles/%d", 100+len(f.profiles))})
	return nil
}

func (f *fake) RenameProfile(_ context.Context, u, name string) error {
	f.writes = append(f.writes, "rename "+u+" "+name)
	if f.err != nil || f.ignore {
		return f.err
	}
	for i := range f.profiles {
		if f.profiles[i].URL == u {
			f.profiles[i].Name = name
		}
	}
	return nil
}

func (f *fake) DeleteProfile(_ context.Context, u string) error {
	f.writes = append(f.writes, "delete "+u)
	if f.err != nil || f.ignore {
		return f.err
	}
	kept := f.profiles[:0]
	for _, p := range f.profiles {
		if p.URL != u {
			kept = append(kept, p)
		}
	}
	f.profiles = kept
	return nil
}

// SetProfileDevices replaces the member list, like eero does.
func (f *fake) SetProfileDevices(_ context.Context, u string, urls []string) error {
	f.writes = append(f.writes, fmt.Sprintf("set %s %d", u, len(urls)))
	if f.err != nil || f.ignore {
		return f.err
	}
	byURL := map[string]eeroapi.ProfileMember{}
	for _, d := range f.devices {
		byURL[d.URL] = eeroapi.ProfileMember{URL: d.URL, Name: d.Name, MAC: d.MAC, Connected: d.Connected}
	}
	for _, p := range f.profiles {
		for _, m := range p.Devices {
			byURL[m.URL] = m
		}
	}
	for i := range f.profiles {
		if f.profiles[i].URL == u {
			var ms []eeroapi.ProfileMember
			for _, x := range urls {
				ms = append(ms, byURL[x])
			}
			f.profiles[i].Devices = ms
			f.profiles[i].DeviceCount = len(ms)
		}
	}
	return nil
}

func (f *fake) PauseProfile(_ context.Context, u string) error {
	f.paused = append(f.paused, u)
	return f.err
}
func (f *fake) UnpauseProfile(_ context.Context, u string) error {
	f.unpaused = append(f.unpaused, u)
	return f.err
}
func (f *fake) RebootNetwork(_ context.Context, u string) error {
	f.rebooted = append(f.rebooted, u)
	return f.err
}

var (
	home  = eeroapi.Network{Name: "Home", URL: "/2.2/networks/1"}
	cabin = eeroapi.Network{Name: "Cabin", URL: "/2.2/networks/2"}
)

func oneNetwork() *fake {
	return &fake{
		nets: []eeroapi.Network{home},
		profiles: []eeroapi.Profile{
			{Name: "Kids", URL: "/2.2/networks/1/profiles/10", DeviceCount: 3},
			{Name: "Guests", URL: "/2.2/networks/1/profiles/11", Paused: true},
		},
		devices: []eeroapi.Device{
			{Name: "zed-phone", MAC: "aa:bb:cc:00:00:01", Manufacturer: "Apple", Connected: true},
			{Name: "Kitchen TV", MAC: "aa:bb:cc:00:00:02", Manufacturer: "Samsung", Connected: false},
			{Name: "laptop", MAC: "de:ad:be:ef:00:03", Manufacturer: "Apple", Connected: true},
		},
	}
}

func handlers(f eeroapi.Client) Handlers {
	return Handlers{Client: func(context.Context) (eeroapi.Client, error) { return f, nil }}
}

func TestResolveNetwork(t *testing.T) {
	ctx := context.Background()
	one := &fake{nets: []eeroapi.Network{home}}
	two := &fake{nets: []eeroapi.Network{home, cabin}}

	if n, err := ResolveNetwork(ctx, one, ""); err != nil || n != home {
		t.Fatalf("single network auto-select: got %v, %v", n, err)
	}
	if _, err := ResolveNetwork(ctx, two, ""); err == nil || !strings.Contains(err.Error(), "Home, Cabin") {
		t.Fatalf("several networks: want error listing them, got %v", err)
	}
	if n, err := ResolveNetwork(ctx, two, "cabin"); err != nil || n != cabin {
		t.Fatalf("name match is case-insensitive: got %v, %v", n, err)
	}
	if n, err := ResolveNetwork(ctx, two, cabin.URL); err != nil || n != cabin {
		t.Fatalf("URL match: got %v, %v", n, err)
	}
	if _, err := ResolveNetwork(ctx, two, "Office"); err == nil || !strings.Contains(err.Error(), "Home, Cabin") {
		t.Fatalf("unknown network: want error listing them, got %v", err)
	}
	if _, err := ResolveNetwork(ctx, &fake{}, ""); err == nil {
		t.Fatal("no networks: want error")
	}
}

func TestListDevicesFilters(t *testing.T) {
	ctx := context.Background()
	h := handlers(oneNetwork())

	out, err := h.ListDevices(ctx, DevicesIn{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Count != 2 || out.Devices[0].Name != "laptop" || out.Devices[1].Name != "zed-phone" {
		t.Fatalf("default is connected only, sorted by name: %+v", out)
	}

	all := false
	out, _ = h.ListDevices(ctx, DevicesIn{ConnectedOnly: &all})
	if out.Count != 3 {
		t.Fatalf("connected_only false: want 3, got %d", out.Count)
	}

	out, _ = h.ListDevices(ctx, DevicesIn{ConnectedOnly: &all, Query: "SAMSUNG"})
	if out.Count != 1 || out.Devices[0].Name != "Kitchen TV" {
		t.Fatalf("query on manufacturer: %+v", out)
	}
	out, _ = h.ListDevices(ctx, DevicesIn{Query: "de:ad"})
	if out.Count != 1 || out.Devices[0].Name != "laptop" {
		t.Fatalf("query on MAC: %+v", out)
	}
}

func TestPauseProfileNeedsConfirm(t *testing.T) {
	ctx := context.Background()
	f := oneNetwork()
	h := handlers(f)

	out, err := h.PauseProfile(ctx, ProfileIn{Profile: "kids"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.DryRun || out.Done || len(f.paused) != 0 {
		t.Fatalf("without confirm must be a dry run that changes nothing: %+v, paused %v", out, f.paused)
	}
	if !strings.Contains(out.Message, "Kids") || !strings.Contains(out.Message, "confirm: true") {
		t.Fatalf("dry run should say what and how: %q", out.Message)
	}

	out, err = h.PauseProfile(ctx, ProfileIn{Profile: "Kids", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Done || out.DryRun || len(f.paused) != 1 || f.paused[0] != "/2.2/networks/1/profiles/10" {
		t.Fatalf("with confirm must pause: %+v, paused %v", out, f.paused)
	}
}

func TestUnpauseProfile(t *testing.T) {
	ctx := context.Background()
	f := oneNetwork()
	h := handlers(f)

	out, _ := h.UnpauseProfile(ctx, ProfileIn{Profile: "Kids", Confirm: true})
	if out.Done || len(f.unpaused) != 0 {
		t.Fatalf("unpausing a profile that is not paused should do nothing: %+v", out)
	}
	out, _ = h.UnpauseProfile(ctx, ProfileIn{Profile: "/2.2/networks/1/profiles/11", Confirm: true})
	if !out.Done || len(f.unpaused) != 1 {
		t.Fatalf("unpause by URL: %+v, %v", out, f.unpaused)
	}
	if _, err := h.UnpauseProfile(ctx, ProfileIn{Profile: "Nobody"}); err == nil || !strings.Contains(err.Error(), "Kids, Guests") {
		t.Fatalf("unknown profile: want error listing profiles, got %v", err)
	}
}

func TestRebootNeedsConfirm(t *testing.T) {
	ctx := context.Background()
	f := oneNetwork()
	h := handlers(f)

	out, err := h.RebootNetwork(ctx, RebootIn{})
	if err != nil || !out.DryRun || len(f.rebooted) != 0 {
		t.Fatalf("without confirm must be a dry run: %+v, %v, rebooted %v", out, err, f.rebooted)
	}
	out, err = h.RebootNetwork(ctx, RebootIn{Confirm: true})
	if err != nil || !out.Done || len(f.rebooted) != 1 || f.rebooted[0] != home.URL {
		t.Fatalf("with confirm must reboot: %+v, %v, rebooted %v", out, err, f.rebooted)
	}
}

// session connects an MCP client to a server running Register with client.
func session(t *testing.T, client ClientFunc) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	s := mcp.NewServer(&mcp.Implementation{Name: "eero-mcp", Version: "test"}, nil)
	Register(s, client)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestNotLoggedInMessage(t *testing.T) {
	noToken := func(context.Context) (eeroapi.Client, error) { return nil, eeroapi.ErrNotLoggedIn }
	expired := &fake{err: eeroapi.ErrNotLoggedIn}

	for name, client := range map[string]ClientFunc{
		"no token": noToken,
		"expired":  func(context.Context) (eeroapi.Client, error) { return expired, nil },
	} {
		cs := session(t, client)
		for _, tool := range []string{"list_networks", "network_status", "list_eeros", "list_devices", "list_profiles", "list_reservations", "reboot_network"} {
			res := call(t, cs, tool, nil)
			if !res.IsError || text(res) != NotLoggedInMessage {
				t.Errorf("%s/%s: want tool error %q, got isError=%v %q", name, tool, NotLoggedInMessage, res.IsError, text(res))
			}
		}
	}
}

func TestOtherErrorsPassThrough(t *testing.T) {
	f := &fake{err: errors.New("eero: HTTP 503")}
	cs := session(t, func(context.Context) (eeroapi.Client, error) { return f, nil })
	res := call(t, cs, "list_networks", nil)
	if !res.IsError || !strings.Contains(text(res), "503") {
		t.Fatalf("want the API error, got isError=%v %q", res.IsError, text(res))
	}
}

func TestToolsOverMCP(t *testing.T) {
	f := oneNetwork()
	sig := -71
	f.devices[0].SignalDBm = &sig
	f.devices[0].Band = "5GHz"
	cs := session(t, func(context.Context) (eeroapi.Client, error) { return f, nil })

	tl, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Tools) != 15 {
		t.Fatalf("want 15 tools, got %d", len(tl.Tools))
	}
	for _, tool := range tl.Tools {
		if tool.Name == "reboot_network" && !strings.Contains(tool.Description, "EVERY eero") {
			t.Errorf("reboot_network description must say it reboots every eero: %q", tool.Description)
		}
	}

	res := call(t, cs, "list_devices", map[string]any{"query": "zed"})
	if res.IsError {
		t.Fatalf("list_devices: %s", text(res))
	}
	var out DevicesOut
	if err := json.Unmarshal([]byte(text(res)), &out); err != nil {
		t.Fatal(err)
	}
	if out.Count != 1 || out.Devices[0].SignalDBm == nil || *out.Devices[0].SignalDBm != -71 || out.Devices[0].Band != "5GHz" {
		t.Fatalf("list_devices over MCP: %s", text(res))
	}
	if strings.Contains(text(res), "rx_bitrate") {
		t.Errorf("empty fields must be omitted: %s", text(res))
	}

	res = call(t, cs, "pause_profile", map[string]any{"profile": "Kids"})
	if res.IsError || len(f.paused) != 0 || !strings.Contains(text(res), `"dry_run":true`) {
		t.Fatalf("pause_profile without confirm over MCP: %s, paused %v", text(res), f.paused)
	}
}

func TestListProfilesMembers(t *testing.T) {
	f := oneNetwork()
	f.profiles[0].Devices = []eeroapi.ProfileMember{
		{Name: "laptop", MAC: "DE:AD:BE:EF:00:03", Connected: true},
		{Name: "old tablet", MAC: "99:99:99:99:99:99"},
	}
	out, err := handlers(f).ListProfiles(context.Background(), NetworkIn{})
	if err != nil {
		t.Fatal(err)
	}
	m := out.Profiles[0].Devices
	if len(m) != 2 || m[0].NotInDeviceList || !m[1].NotInDeviceList {
		t.Fatalf("members flagged by MAC, case-insensitive: %+v", m)
	}
}

func TestListReservations(t *testing.T) {
	f := oneNetwork()
	f.resv = []eeroapi.Reservation{
		{Description: "nas", IP: "192.168.4.103", MAC: "11:11:11:11:11:11"},
		{Description: "laptop", IP: "192.168.4.27", MAC: "DE:AD:BE:EF:00:03"},
		{Description: "tv", IP: "192.168.4.5", MAC: "aa:bb:cc:00:00:02"},
	}
	out, err := handlers(f).ListReservations(context.Background(), NetworkIn{})
	if err != nil {
		t.Fatal(err)
	}
	r := out.Reservations
	if r[0].IP != "192.168.4.5" || r[1].IP != "192.168.4.27" || r[2].IP != "192.168.4.103" {
		t.Fatalf("sorted numerically by IP: %+v", r)
	}
	if r[1].Device != "laptop" || r[1].Connected == nil || !*r[1].Connected {
		t.Fatalf("matched to a connected device by MAC: %+v", r[1])
	}
	if r[0].Device != "Kitchen TV" || r[0].Connected == nil || *r[0].Connected {
		t.Fatalf("matched to an offline device: %+v", r[0])
	}
	if r[2].Device != "" || r[2].Connected != nil {
		t.Fatalf("no device for that MAC: %+v", r[2])
	}
}

func reservationNet() *fake {
	f := oneNetwork()
	f.resv = []eeroapi.Reservation{
		{URL: "/2.2/networks/1/reservations/d83addd3c902", Description: "buzz", IP: "192.168.4.20", MAC: "d8:3a:dd:d3:c9:02"},
		{URL: "/2.2/networks/1/reservations/2ccf6786feaa", Description: "homeassistant", IP: "192.168.4.36", MAC: "2c:cf:67:86:fe:aa"},
		{URL: "/2.2/networks/1/reservations/aaaaaaaaaaaa", Description: "Mac mini", IP: "192.168.4.27", MAC: "aa:aa:aa:aa:aa:aa"},
		{URL: "/2.2/networks/1/reservations/bbbbbbbbbbbb", Description: "mac mini", IP: "192.168.4.29", MAC: "bb:bb:bb:bb:bb:bb"},
	}
	return f
}

func TestAddReservation(t *testing.T) {
	ctx := context.Background()
	f := reservationNet()
	h := handlers(f)
	in := AddReservationIn{IP: "192.168.4.46", MAC: "2C-CF-67-42-51-F8", Description: "diane"}

	out, err := h.AddReservation(ctx, in)
	if err != nil || !out.DryRun || len(f.created) != 0 || !strings.Contains(out.Message, "diane") {
		t.Fatalf("dry run: %+v %v created=%v", out, err, f.created)
	}

	in.Confirm = true
	out, err = h.AddReservation(ctx, in)
	if err != nil || !out.Done || out.Reservation == nil || out.Reservation.IP != "192.168.4.46" {
		t.Fatalf("confirmed add: %+v %v", out, err)
	}
	if f.created[0].MAC != "2c:cf:67:42:51:f8" {
		t.Fatalf("MAC is normalised before sending: %q", f.created[0].MAC)
	}

	for name, bad := range map[string]AddReservationIn{
		"IP taken":  {IP: "192.168.4.36", MAC: "11:22:33:44:55:66", Description: "x", Confirm: true},
		"MAC taken": {IP: "192.168.4.99", MAC: "D8:3A:DD:D3:C9:02", Description: "x", Confirm: true},
	} {
		_, err := h.AddReservation(ctx, bad)
		if err == nil || !strings.Contains(err.Error(), "already") {
			t.Errorf("%s: want refusal naming the reservation, got %v", name, err)
		}
	}
	if _, err := h.AddReservation(ctx, AddReservationIn{IP: "300.1.1.1", MAC: "11:22:33:44:55:66", Description: "x"}); err == nil {
		t.Error("bad IP must be refused")
	}
	if _, err := h.AddReservation(ctx, AddReservationIn{IP: "192.168.4.50", MAC: "nope", Description: "x"}); err == nil {
		t.Error("bad MAC must be refused")
	}
	if len(f.created) != 1 {
		t.Fatalf("refusals must not write: %v", f.created)
	}
}

func TestAddReservationVerifies(t *testing.T) {
	f := reservationNet()
	f.ignore = true
	_, err := handlers(f).AddReservation(context.Background(), AddReservationIn{IP: "192.168.4.46", MAC: "2c:cf:67:42:51:f8", Description: "diane", Confirm: true})
	if err == nil || !strings.Contains(err.Error(), "not in the list") {
		t.Fatalf("a write that didn't take must be reported, got %v", err)
	}
}

func TestRemoveReservation(t *testing.T) {
	ctx := context.Background()
	f := reservationNet()
	h := handlers(f)

	out, err := h.RemoveReservation(ctx, RemoveReservationIn{Reservation: "buzz"})
	if err != nil || !out.DryRun || len(f.deleted) != 0 {
		t.Fatalf("dry run: %+v %v", out, err)
	}
	out, err = h.RemoveReservation(ctx, RemoveReservationIn{Reservation: "D8:3A:DD:D3:C9:02", Confirm: true})
	if err != nil || !out.Done || len(f.deleted) != 1 || f.deleted[0] != "/2.2/networks/1/reservations/d83addd3c902" {
		t.Fatalf("remove by MAC: %+v %v %v", out, err, f.deleted)
	}
	if _, err := h.RemoveReservation(ctx, RemoveReservationIn{Reservation: "192.168.4.36"}); err != nil {
		t.Fatalf("match by IP: %v", err)
	}
	if _, err := h.RemoveReservation(ctx, RemoveReservationIn{Reservation: "mac mini", Confirm: true}); err == nil || !strings.Contains(err.Error(), "matches 2") {
		t.Fatalf("ambiguous description must be refused, got %v", err)
	}
	if _, err := h.RemoveReservation(ctx, RemoveReservationIn{Reservation: "nothing", Confirm: true}); err == nil || !strings.Contains(err.Error(), "homeassistant") {
		t.Fatalf("no match lists the reservations, got %v", err)
	}
	if len(f.deleted) != 1 {
		t.Fatalf("refusals must not write: %v", f.deleted)
	}
}

func TestRemoveReservationVerifies(t *testing.T) {
	f := reservationNet()
	f.ignore = true
	_, err := handlers(f).RemoveReservation(context.Background(), RemoveReservationIn{Reservation: "buzz", Confirm: true})
	if err == nil || !strings.Contains(err.Error(), "still listed") {
		t.Fatalf("a removal that didn't take must be reported, got %v", err)
	}
}
