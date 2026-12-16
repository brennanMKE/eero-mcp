package tools

import (
	"context"
	"encoding/json"
	"errors"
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
	err      error // returned by every call when set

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
		for _, tool := range []string{"list_networks", "network_status", "list_eeros", "list_devices", "list_profiles", "reboot_network"} {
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
	if len(tl.Tools) != 8 {
		t.Fatalf("want 8 tools, got %d", len(tl.Tools))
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
