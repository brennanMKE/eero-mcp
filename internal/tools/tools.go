// Package tools holds the MCP tool handlers. They depend only on eeroapi.Client,
// so tests run against a fake.
//
// Read-only: list_networks, network_status, list_eeros, list_devices, list_profiles.
// Write (need confirm: true, else dry-run): pause_profile, unpause_profile, reboot_network.
//
// Every tool takes an optional "network" (name or URL). With it omitted and exactly one
// network on the account, use that one; with several, return an error listing them.
package tools

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
)

// NotLoggedInMessage is the tool error for a missing or expired token.
const NotLoggedInMessage = "Not logged in. Run `eero-mcp login` in a terminal."

// ClientFunc returns the eero client for a call. It returns eeroapi.ErrNotLoggedIn
// when there is no saved token.
type ClientFunc func(ctx context.Context) (eeroapi.Client, error)

// ResolveNetwork picks the network a tool acts on. See the package comment.
func ResolveNetwork(ctx context.Context, c eeroapi.Client, want string) (eeroapi.Network, error) {
	nets, err := c.ListNetworks(ctx)
	if err != nil {
		return eeroapi.Network{}, err
	}
	want = strings.TrimSpace(want)
	if want == "" {
		switch len(nets) {
		case 1:
			return nets[0], nil
		case 0:
			return eeroapi.Network{}, errors.New("this eero account has no networks")
		}
		return eeroapi.Network{}, fmt.Errorf("several networks; pass network as one of: %s", names(nets))
	}
	for _, n := range nets {
		if n.URL == want || strings.EqualFold(n.Name, want) {
			return n, nil
		}
	}
	return eeroapi.Network{}, fmt.Errorf("no network %q; have: %s", want, names(nets))
}

func names(nets []eeroapi.Network) string {
	s := make([]string, len(nets))
	for i, n := range nets {
		s[i] = n.Name
	}
	return strings.Join(s, ", ")
}

// --- inputs and outputs ---

type NetworkIn struct {
	Network string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
}

type DevicesIn struct {
	Network       string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	ConnectedOnly *bool  `json:"connected_only,omitempty" jsonschema:"only devices connected now (default true)"`
	Query         string `json:"query,omitempty" jsonschema:"case-insensitive substring to match against device name, MAC or manufacturer"`
}

type ProfileIn struct {
	Network string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Profile string `json:"profile" jsonschema:"profile name or URL"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
}

type RebootIn struct {
	Network string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true to reboot; otherwise only describes what would happen"`
}

type NetworksOut struct {
	Networks []eeroapi.Network `json:"networks"`
}

type EerosOut struct {
	Network string         `json:"network"`
	Eeros   []eeroapi.Eero `json:"eeros"`
}

type DevicesOut struct {
	Network string           `json:"network"`
	Count   int              `json:"count"`
	Devices []eeroapi.Device `json:"devices"`
}

type ProfilesOut struct {
	Network  string            `json:"network"`
	Profiles []eeroapi.Profile `json:"profiles"`
}

// ActionOut is the result of a write tool. DryRun is true when nothing changed.
type ActionOut struct {
	DryRun  bool   `json:"dry_run"`
	Done    bool   `json:"done"`
	Message string `json:"message"`
}

// --- handlers ---

// Handlers implements every tool against a ClientFunc.
type Handlers struct {
	Client ClientFunc
}

func (h Handlers) network(ctx context.Context, want string) (eeroapi.Client, eeroapi.Network, error) {
	c, err := h.Client(ctx)
	if err != nil {
		return nil, eeroapi.Network{}, err
	}
	n, err := ResolveNetwork(ctx, c, want)
	return c, n, err
}

func (h Handlers) ListNetworks(ctx context.Context, _ NetworkIn) (NetworksOut, error) {
	c, err := h.Client(ctx)
	if err != nil {
		return NetworksOut{}, err
	}
	nets, err := c.ListNetworks(ctx)
	if err != nil {
		return NetworksOut{}, err
	}
	for i := range nets {
		if nets[i].Status != "" {
			continue
		}
		st, err := c.NetworkStatus(ctx, nets[i].URL)
		if err != nil {
			return NetworksOut{}, err
		}
		nets[i].Status = st.Status
	}
	return NetworksOut{Networks: nets}, nil
}

func (h Handlers) NetworkStatus(ctx context.Context, in NetworkIn) (eeroapi.NetworkStatus, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return eeroapi.NetworkStatus{}, err
	}
	st, err := c.NetworkStatus(ctx, n.URL)
	if err != nil {
		return eeroapi.NetworkStatus{}, err
	}
	return *st, nil
}

func (h Handlers) ListEeros(ctx context.Context, in NetworkIn) (EerosOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return EerosOut{}, err
	}
	es, err := c.ListEeros(ctx, n.URL)
	if err != nil {
		return EerosOut{}, err
	}
	return EerosOut{Network: n.Name, Eeros: es}, nil
}

func (h Handlers) ListDevices(ctx context.Context, in DevicesIn) (DevicesOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return DevicesOut{}, err
	}
	all, err := c.ListDevices(ctx, n.URL)
	if err != nil {
		return DevicesOut{}, err
	}
	connectedOnly := in.ConnectedOnly == nil || *in.ConnectedOnly
	q := strings.ToLower(strings.TrimSpace(in.Query))
	out := make([]eeroapi.Device, 0, len(all))
	for _, d := range all {
		if connectedOnly && !d.Connected {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(d.Name), q) &&
			!strings.Contains(strings.ToLower(d.MAC), q) &&
			!strings.Contains(strings.ToLower(d.Manufacturer), q) {
			continue
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return DevicesOut{Network: n.Name, Count: len(out), Devices: out}, nil
}

func (h Handlers) ListProfiles(ctx context.Context, in NetworkIn) (ProfilesOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ProfilesOut{}, err
	}
	ps, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfilesOut{}, err
	}
	return ProfilesOut{Network: n.Name, Profiles: ps}, nil
}

func (h Handlers) PauseProfile(ctx context.Context, in ProfileIn) (ActionOut, error) {
	return h.setPaused(ctx, in, true)
}

func (h Handlers) UnpauseProfile(ctx context.Context, in ProfileIn) (ActionOut, error) {
	return h.setPaused(ctx, in, false)
}

func (h Handlers) setPaused(ctx context.Context, in ProfileIn, pause bool) (ActionOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ActionOut{}, err
	}
	ps, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ActionOut{}, err
	}
	p, err := findProfile(ps, in.Profile)
	if err != nil {
		return ActionOut{}, err
	}

	verb, state := "pause", "paused"
	if !pause {
		verb, state = "unpause", "unpaused"
	}
	if p.Paused == pause {
		return ActionOut{DryRun: !in.Confirm, Message: fmt.Sprintf("Profile %q on %q is already %s; nothing to do.", p.Name, n.Name, state)}, nil
	}
	what := fmt.Sprintf("profile %q (%d devices) on network %q", p.Name, p.DeviceCount, n.Name)
	if !in.Confirm {
		return ActionOut{DryRun: true, Message: fmt.Sprintf("Dry run: would %s internet access for %s. Call again with confirm: true to do it.", verb, what)}, nil
	}
	if pause {
		err = c.PauseProfile(ctx, p.URL)
	} else {
		err = c.UnpauseProfile(ctx, p.URL)
	}
	if err != nil {
		return ActionOut{}, err
	}
	return ActionOut{Done: true, Message: fmt.Sprintf("%s %s.", capitalize(state), what)}, nil
}

func findProfile(ps []eeroapi.Profile, want string) (eeroapi.Profile, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return eeroapi.Profile{}, fmt.Errorf("profile is required; have: %s", profileNames(ps))
	}
	for _, p := range ps {
		if p.URL == want || strings.EqualFold(p.Name, want) {
			return p, nil
		}
	}
	return eeroapi.Profile{}, fmt.Errorf("no profile %q; have: %s", want, profileNames(ps))
}

func profileNames(ps []eeroapi.Profile) string {
	if len(ps) == 0 {
		return "(no profiles)"
	}
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = p.Name
	}
	return strings.Join(s, ", ")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (h Handlers) RebootNetwork(ctx context.Context, in RebootIn) (ActionOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ActionOut{}, err
	}
	if !in.Confirm {
		return ActionOut{DryRun: true, Message: fmt.Sprintf("Dry run: would reboot every eero on network %q. The whole network drops for a few minutes. Call again with confirm: true to do it.", n.Name)}, nil
	}
	if err := c.RebootNetwork(ctx, n.URL); err != nil {
		return ActionOut{}, err
	}
	return ActionOut{Done: true, Message: fmt.Sprintf("Rebooting every eero on network %q. It will be offline for a few minutes.", n.Name)}, nil
}

// --- registration ---

// toolErr gives the user-facing error for err: the login hint for an auth failure.
func toolErr(err error) error {
	if errors.Is(err, eeroapi.ErrNotLoggedIn) {
		return errors.New(NotLoggedInMessage)
	}
	return err
}

func adapt[In, Out any](f func(context.Context, In) (Out, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := f(ctx, in)
		if err != nil {
			var zero Out
			return nil, zero, toolErr(err)
		}
		return nil, out, nil
	}
}

func ptr[T any](v T) *T { return &v }

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true}

// Register adds every tool to the MCP server.
func Register(s *mcp.Server, client ClientFunc) {
	h := Handlers{Client: client}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_networks",
		Description: "List the eero networks on the account: name, URL and status.",
		Annotations: readOnly,
	}, adapt(h.ListNetworks))

	mcp.AddTool(s, &mcp.Tool{
		Name:        "network_status",
		Description: "Status of an eero network: internet health, last speed test, firmware update status, DNS and ad-block settings, and how many eeros it has.",
		Annotations: readOnly,
	}, adapt(h.NetworkStatus))

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_eeros",
		Description: "List the eero units in the mesh: model, location, gateway and primary flags, status and IP.",
		Annotations: readOnly,
	}, adapt(h.ListEeros))

	mcp.AddTool(s, &mcp.Tool{
		Name: "list_devices",
		Description: "List client devices on the network: name, manufacturer, MAC, IP, connected state, which eero it is on, " +
			"connection type and profile; for wifi devices also signal (dBm and bars), band and rx/tx bitrate when eero reports them. " +
			"Only connected devices unless connected_only is false; query filters by name, MAC or manufacturer.",
		Annotations: readOnly,
	}, adapt(h.ListDevices))

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_profiles",
		Description: "List the profiles (people or groups of devices) on the network: name, URL, paused state and device count.",
		Annotations: readOnly,
	}, adapt(h.ListProfiles))

	mcp.AddTool(s, &mcp.Tool{
		Name: "pause_profile",
		Description: "Pause internet access for every device in a profile. Without confirm: true it changes nothing " +
			"and returns what it would do; ask the user before confirming.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true},
	}, adapt(h.PauseProfile))

	mcp.AddTool(s, &mcp.Tool{
		Name: "unpause_profile",
		Description: "Resume internet access for a paused profile. Without confirm: true it changes nothing " +
			"and returns what it would do; ask the user before confirming.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true},
	}, adapt(h.UnpauseProfile))

	mcp.AddTool(s, &mcp.Tool{
		Name: "reboot_network",
		Description: "Reboot EVERY eero on the network (eero has no single-unit reboot here). The whole network, wifi and wired, " +
			"drops for a few minutes. Without confirm: true it changes nothing and returns what it would do; ask the user before confirming.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
	}, adapt(h.RebootNetwork))
}
