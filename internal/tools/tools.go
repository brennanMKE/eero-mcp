// Package tools holds the MCP tool handlers. They depend only on eeroapi.Client,
// so tests run against a fake.
//
// Read-only: list_networks, network_status, list_eeros, list_devices, list_profiles,
// list_reservations.
// Write (need confirm: true, else dry-run): pause_profile, unpause_profile, reboot_network,
// add_reservation, remove_reservation, create_profile, rename_profile, delete_profile,
// set_device_profile.
//
// Every tool takes an optional "network" (name or URL). With it omitted and exactly one
// network on the account, use that one; with several, return an error listing them.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

type ReservationsOut struct {
	Network      string                `json:"network"`
	Reservations []eeroapi.Reservation `json:"reservations"`
}

// ActionOut is the result of a write tool. DryRun is true when nothing changed.
type ActionOut struct {
	DryRun  bool   `json:"dry_run"`
	Done    bool   `json:"done"`
	Message string `json:"message"`
	// Reservation is the entry as eero lists it after add_reservation.
	Reservation *eeroapi.Reservation `json:"reservation,omitempty"`
}

type AddReservationIn struct {
	Network     string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	IP          string `json:"ip" jsonschema:"the LAN IPv4 address to reserve, such as 192.168.4.46"`
	MAC         string `json:"mac" jsonschema:"the device's MAC address, such as 2c:cf:67:42:51:f8"`
	Description string `json:"description" jsonschema:"a name for the reservation, usually the device's name"`
	Confirm     bool   `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
}

type RemoveReservationIn struct {
	Network     string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Reservation string `json:"reservation" jsonschema:"the reservation's IP, MAC or description; must match exactly one"`
	Confirm     bool   `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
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
	devs, err := c.ListDevices(ctx, n.URL)
	if err != nil {
		return ProfilesOut{}, err
	}
	known := make(map[string]bool, len(devs))
	for _, d := range devs {
		known[strings.ToLower(d.MAC)] = true
	}
	for i := range ps {
		for j := range ps[i].Devices {
			m := &ps[i].Devices[j]
			m.NotInDeviceList = !known[strings.ToLower(m.MAC)]
		}
	}
	return ProfilesOut{Network: n.Name, Profiles: ps}, nil
}

func (h Handlers) ListReservations(ctx context.Context, in NetworkIn) (ReservationsOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ReservationsOut{}, err
	}
	rs, err := c.ListReservations(ctx, n.URL)
	if err != nil {
		return ReservationsOut{}, err
	}
	devs, err := c.ListDevices(ctx, n.URL)
	if err != nil {
		return ReservationsOut{}, err
	}
	byMAC := make(map[string]eeroapi.Device, len(devs))
	for _, d := range devs {
		byMAC[strings.ToLower(d.MAC)] = d
	}
	for i := range rs {
		if d, ok := byMAC[strings.ToLower(rs[i].MAC)]; ok {
			connected := d.Connected
			rs[i].Device, rs[i].Connected = d.Name, &connected
		}
	}
	sort.SliceStable(rs, func(i, j int) bool { return ipLess(rs[i].IP, rs[j].IP) })
	return ReservationsOut{Network: n.Name, Reservations: rs}, nil
}

func (h Handlers) AddReservation(ctx context.Context, in AddReservationIn) (ActionOut, error) {
	ip := net.ParseIP(strings.TrimSpace(in.IP)).To4()
	if ip == nil {
		return ActionOut{}, fmt.Errorf("ip %q is not an IPv4 address", in.IP)
	}
	hw, err := net.ParseMAC(strings.TrimSpace(in.MAC))
	if err != nil || len(hw) != 6 {
		return ActionOut{}, fmt.Errorf("mac %q is not a MAC address like 2c:cf:67:42:51:f8", in.MAC)
	}
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		return ActionOut{}, errors.New("description is required")
	}
	want := eeroapi.Reservation{IP: ip.String(), MAC: hw.String(), Description: desc}

	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ActionOut{}, err
	}
	rs, err := c.ListReservations(ctx, n.URL)
	if err != nil {
		return ActionOut{}, err
	}
	for _, r := range rs {
		if r.IP == want.IP {
			return ActionOut{}, fmt.Errorf("IP %s is already reserved for %s", want.IP, describe(r))
		}
		if sameMAC(r.MAC, want.MAC) {
			return ActionOut{}, fmt.Errorf("MAC %s already has a reservation: %s", want.MAC, describe(r))
		}
	}

	what := fmt.Sprintf("reservation %s on network %q", describe(want), n.Name)
	if !in.Confirm {
		return ActionOut{DryRun: true, Message: fmt.Sprintf("Dry run: would add %s. The device gets that IP the next time it renews its DHCP lease. Call again with confirm: true to do it.", what)}, nil
	}
	if err := c.CreateReservation(ctx, n.URL, want); err != nil {
		return ActionOut{}, err
	}
	after, err := c.ListReservations(ctx, n.URL)
	if err != nil {
		return ActionOut{}, fmt.Errorf("eero accepted the reservation, but re-reading the list failed: %w", err)
	}
	for _, r := range after {
		if sameMAC(r.MAC, want.MAC) {
			got := r
			if r.IP != want.IP {
				return ActionOut{}, fmt.Errorf("eero lists the reservation as %s, not %s", describe(r), want.IP)
			}
			return ActionOut{Done: true, Message: fmt.Sprintf("Added and verified %s.", what), Reservation: &got}, nil
		}
	}
	return ActionOut{}, fmt.Errorf("eero accepted the request, but the reservation is not in the list afterwards")
}

func (h Handlers) RemoveReservation(ctx context.Context, in RemoveReservationIn) (ActionOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ActionOut{}, err
	}
	rs, err := c.ListReservations(ctx, n.URL)
	if err != nil {
		return ActionOut{}, err
	}
	r, err := findReservation(rs, in.Reservation)
	if err != nil {
		return ActionOut{}, err
	}

	what := fmt.Sprintf("reservation %s on network %q", describe(r), n.Name)
	if !in.Confirm {
		return ActionOut{DryRun: true, Message: fmt.Sprintf("Dry run: would remove %s. The device keeps its current IP until its DHCP lease ends. Call again with confirm: true to do it.", what)}, nil
	}
	if err := c.DeleteReservation(ctx, r.URL); err != nil {
		return ActionOut{}, err
	}
	after, err := c.ListReservations(ctx, n.URL)
	if err != nil {
		return ActionOut{}, fmt.Errorf("eero accepted the removal, but re-reading the list failed: %w", err)
	}
	for _, a := range after {
		if sameMAC(a.MAC, r.MAC) && a.IP == r.IP {
			return ActionOut{}, fmt.Errorf("eero accepted the request, but %s is still listed", describe(a))
		}
	}
	return ActionOut{Done: true, Message: fmt.Sprintf("Removed %s; verified it is no longer listed.", what)}, nil
}

func findReservation(rs []eeroapi.Reservation, want string) (eeroapi.Reservation, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return eeroapi.Reservation{}, errors.New("reservation is required: its IP, MAC or description")
	}
	var hits []eeroapi.Reservation
	for _, r := range rs {
		if r.IP == want || sameMAC(r.MAC, want) || strings.EqualFold(r.Description, want) {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		all := make([]string, len(rs))
		for i, r := range rs {
			all[i] = describe(r)
		}
		return eeroapi.Reservation{}, fmt.Errorf("no reservation matches %q; have: %s", want, strings.Join(all, "; "))
	default:
		all := make([]string, len(hits))
		for i, r := range hits {
			all[i] = describe(r)
		}
		return eeroapi.Reservation{}, fmt.Errorf("%q matches %d reservations (%s); use the IP or MAC", want, len(hits), strings.Join(all, "; "))
	}
}

func describe(r eeroapi.Reservation) string {
	if r.Description != "" {
		return fmt.Sprintf("%q (%s, %s)", r.Description, r.IP, r.MAC)
	}
	return fmt.Sprintf("%s, %s", r.IP, r.MAC)
}

func sameMAC(a, b string) bool {
	ha, errA := net.ParseMAC(strings.TrimSpace(a))
	hb, errB := net.ParseMAC(strings.TrimSpace(b))
	if errA != nil || errB != nil {
		return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	return bytes.Equal(ha, hb)
}

// ipLess orders dotted IPv4 addresses numerically, others as strings.
func ipLess(a, b string) bool {
	pa, pb := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if pa == nil || pb == nil {
		return a < b
	}
	return bytes.Compare(pa, pb) < 0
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

// adaptP is adapt for profile writes: a failed write still returns its moves,
// so the caller sees which devices changed before the error.
func adaptP[In any](f func(context.Context, In) (ProfileActionOut, error)) mcp.ToolHandlerFor[In, ProfileActionOut] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, ProfileActionOut, error) {
		out, err := f(ctx, in)
		if err == nil {
			return nil, out, nil
		}
		err = toolErr(err)
		if len(out.Moves) == 0 {
			return nil, ProfileActionOut{}, err
		}
		b, _ := json.Marshal(out)
		res := &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error() + "\n" + string(b)}}}
		return res, out, nil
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
		Name: "list_profiles",
		Description: "List the profiles (people or groups of devices) on the network: name, URL, paused state, device count, " +
			"and each profile's member devices (name, MAC, connected) as the profile lists them. A member the network's " +
			"device list doesn't have is flagged not_in_device_list.",
		Annotations: readOnly,
	}, adapt(h.ListProfiles))

	mcp.AddTool(s, &mcp.Tool{
		Name: "list_reservations",
		Description: "List the network's DHCP reservations (fixed LAN IPs): description, IP and MAC, plus the matching " +
			"device's name and whether it is connected now, when the device list has that MAC. Sorted by IP.",
		Annotations: readOnly,
	}, adapt(h.ListReservations))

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
		Name: "add_reservation",
		Description: "Reserve a fixed LAN IP for a device's MAC (DHCP reservation). Refuses if the IP or the MAC is already " +
			"reserved, naming that reservation. Without confirm: true it changes nothing and returns what it would do; ask the " +
			"user before confirming. After a confirmed add it re-reads the list and returns the entry as eero lists it.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false)},
	}, adapt(h.AddReservation))

	mcp.AddTool(s, &mcp.Tool{
		Name: "remove_reservation",
		Description: "Remove one DHCP reservation, chosen by its IP, MAC or description, which must match exactly one. " +
			"Without confirm: true it changes nothing and returns what it would do; ask the user before confirming. After a " +
			"confirmed removal it re-reads the list to check the reservation is gone.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true},
	}, adapt(h.RemoveReservation))

	mcp.AddTool(s, &mcp.Tool{
		Name: "create_profile",
		Description: "Create an empty profile (a named group of devices). Refuses a name already in use. Without confirm: true " +
			"it changes nothing and returns what it would do; ask the user before confirming. Verified by re-reading profiles.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false)},
	}, adaptP(h.CreateProfile))

	mcp.AddTool(s, &mcp.Tool{
		Name: "rename_profile",
		Description: "Rename a profile; its devices stay in it. The built-in Unassigned profile can't be renamed. Without confirm: true " +
			"it changes nothing and returns what it would do; ask the user before confirming. Verified by re-reading profiles.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true},
	}, adaptP(h.RenameProfile))

	mcp.AddTool(s, &mcp.Tool{
		Name: "delete_profile",
		Description: "Delete a profile. Its devices are first moved to move_to (another profile, or Unassigned); move_to is " +
			"required when any of them is connected, and offline ones go to Unassigned when it is omitted. Devices stay on the " +
			"network. The built-in Unassigned profile can't be deleted. Without confirm: true it changes nothing and returns " +
			"what it would do; ask the user before confirming. Verified by re-reading profiles.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
	}, adaptP(h.DeleteProfile))

	mcp.AddTool(s, &mcp.Tool{
		Name: "set_device_profile",
		Description: "Move one or more devices (each a MAC address or exact device name) into a profile, or to Unassigned to " +
			"take them out of every profile. A device is in at most one profile. Each name must match exactly one device; " +
			"otherwise nothing changes and the candidates are listed. Returns each device's from/to and result. Without " +
			"confirm: true it changes nothing and returns the plan; ask the user before confirming. Verified by re-reading profiles.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true},
	}, adaptP(h.SetDeviceProfile))

	mcp.AddTool(s, &mcp.Tool{
		Name: "reboot_network",
		Description: "Reboot EVERY eero on the network (eero has no single-unit reboot here). The whole network, wifi and wired, " +
			"drops for a few minutes. Without confirm: true it changes nothing and returns what it would do; ask the user before confirming.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
	}, adapt(h.RebootNetwork))
}
