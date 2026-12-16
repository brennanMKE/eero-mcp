package tools

// Profile management: create_profile, rename_profile, delete_profile and
// set_device_profile. Every write needs confirm: true, else it is a dry run, and
// every confirmed write is checked by reading the profiles again.
//
// eero's built-in default profile ("Unassigned", default: true) holds devices that
// are in no other profile. It is never renamed or deleted; moving a device to it
// means taking the device out of its current profile. Membership is changed by
// writing a profile's full member list, so every write keeps the members that are
// not being moved.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
)

const unassigned = "Unassigned"

type CreateProfileIn struct {
	Network string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Name    string `json:"name" jsonschema:"name of the new profile"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
}

type RenameProfileIn struct {
	Network string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Profile string `json:"profile" jsonschema:"current profile name or URL"`
	Name    string `json:"name" jsonschema:"new name"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
}

type DeleteProfileIn struct {
	Network string `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Profile string `json:"profile" jsonschema:"profile name or URL"`
	MoveTo  string `json:"move_to,omitempty" jsonschema:"profile to move its devices to first; required when it has connected devices (Unassigned is allowed)"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
}

type SetDeviceProfileIn struct {
	Network string   `json:"network,omitempty" jsonschema:"network name or URL; may be omitted when the account has one network"`
	Devices []string `json:"devices" jsonschema:"devices to move, each a MAC address or an exact device name"`
	Profile string   `json:"profile" jsonschema:"profile name or URL to move them to; Unassigned takes them out of every profile"`
	Confirm bool     `json:"confirm,omitempty" jsonschema:"must be true to make the change; otherwise only describes what would happen"`
}

// Move is one device's part of a set_device_profile or delete_profile call.
type Move struct {
	Device string `json:"device"`
	MAC    string `json:"mac"`
	From   string `json:"from"`
	To     string `json:"to"`
	// Result is "would move", "already there", "moved", or "failed: ...".
	Result string `json:"result"`
}

type ProfileActionOut struct {
	DryRun  bool   `json:"dry_run"`
	Done    bool   `json:"done"`
	Message string `json:"message"`
	Moves   []Move `json:"moves,omitempty"`
}

// --- lookups ---

type profileSet struct {
	all []eeroapi.Profile
}

func (s profileSet) regular() []eeroapi.Profile {
	var out []eeroapi.Profile
	for _, p := range s.all {
		if !p.Default {
			out = append(out, p)
		}
	}
	return out
}

func isUnassigned(want string) bool {
	return strings.EqualFold(strings.TrimSpace(want), unassigned)
}

// find returns a non-default profile by exact name (case-insensitive) or URL.
func (s profileSet) find(want string) (eeroapi.Profile, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return eeroapi.Profile{}, fmt.Errorf("profile is required; have: %s", profileNames(s.regular()))
	}
	for _, p := range s.all {
		if p.URL == want || strings.EqualFold(p.Name, want) {
			if p.Default {
				return eeroapi.Profile{}, fmt.Errorf("%q is eero's built-in profile for devices in no other profile; it can't be changed this way", p.Name)
			}
			return p, nil
		}
	}
	return eeroapi.Profile{}, fmt.Errorf("no profile %q; have: %s", want, profileNames(s.regular()))
}

// profileOf names the non-default profile a MAC belongs to, or Unassigned.
func (s profileSet) profileOf(mac string) (eeroapi.Profile, bool) {
	for _, p := range s.regular() {
		for _, m := range p.Devices {
			if sameMAC(m.MAC, mac) {
				return p, true
			}
		}
	}
	return eeroapi.Profile{}, false
}

func (s profileSet) nameOf(mac string) string {
	if p, ok := s.profileOf(mac); ok {
		return p.Name
	}
	return unassigned
}

type target struct {
	URL, MAC, Name string
}

// resolveDevice finds one device by MAC or exact name, in the device list or in
// any profile's members (a member can be missing from the device list).
func resolveDevice(devs []eeroapi.Device, profiles profileSet, want string) (target, error) {
	want = strings.TrimSpace(want)
	var cands []target
	seen := map[string]bool{}
	add := func(t target) {
		key := strings.ToLower(t.MAC)
		if !seen[key] {
			seen[key] = true
			cands = append(cands, t)
		}
	}
	for _, d := range devs {
		add(target{URL: d.URL, MAC: d.MAC, Name: d.Name})
	}
	for _, p := range profiles.all {
		for _, m := range p.Devices {
			add(target{URL: m.URL, MAC: m.MAC, Name: m.Name})
		}
	}

	var hits []target
	for _, c := range cands {
		if sameMAC(c.MAC, want) {
			return c, nil
		}
		if strings.EqualFold(c.Name, want) {
			hits = append(hits, c)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) > 1 {
		return target{}, fmt.Errorf("%q matches %d devices (%s); use the MAC", want, len(hits), listTargets(hits))
	}
	var near []target
	lw := strings.ToLower(want)
	for _, c := range cands {
		if lw != "" && strings.Contains(strings.ToLower(c.Name), lw) {
			near = append(near, c)
		}
	}
	if len(near) > 0 {
		return target{}, fmt.Errorf("no device named exactly %q; did you mean: %s", want, listTargets(near))
	}
	return target{}, fmt.Errorf("no device %q (give a MAC address or an exact device name)", want)
}

func listTargets(ts []target) string {
	s := make([]string, len(ts))
	for i, t := range ts {
		s[i] = fmt.Sprintf("%s (%s)", t.Name, t.MAC)
	}
	return strings.Join(s, ", ")
}

func memberURLs(p eeroapi.Profile, without map[string]bool, plus []target) []string {
	var out []string
	have := map[string]bool{}
	for _, m := range p.Devices {
		key := strings.ToLower(normMAC(m.MAC))
		if without[key] || m.URL == "" {
			continue
		}
		have[key] = true
		out = append(out, m.URL)
	}
	for _, t := range plus {
		key := strings.ToLower(normMAC(t.MAC))
		if !have[key] {
			have[key] = true
			out = append(out, t.URL)
		}
	}
	return out
}

func normMAC(s string) string {
	s = strings.TrimSpace(s)
	if hw, err := parseMAC(s); err == nil {
		return hw
	}
	return s
}

// --- create / rename ---

func (h Handlers) CreateProfile(ctx context.Context, in CreateProfileIn) (ProfileActionOut, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		return ProfileActionOut{}, errors.New("name must be 1 to 100 characters")
	}
	if isUnassigned(name) {
		return ProfileActionOut{}, fmt.Errorf("%q is the name of eero's built-in profile", unassigned)
	}
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ProfileActionOut{}, err
	}
	ps, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, err
	}
	for _, p := range ps {
		if strings.EqualFold(p.Name, name) {
			return ProfileActionOut{}, fmt.Errorf("network %q already has a profile named %q", n.Name, p.Name)
		}
	}
	if !in.Confirm {
		return ProfileActionOut{DryRun: true, Message: fmt.Sprintf("Dry run: would create an empty profile %q on network %q. Call again with confirm: true to do it.", name, n.Name)}, nil
	}
	if err := c.CreateProfile(ctx, n.URL, name); err != nil {
		return ProfileActionOut{}, err
	}
	after, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, fmt.Errorf("eero accepted the new profile, but re-reading profiles failed: %w", err)
	}
	for _, p := range after {
		if strings.EqualFold(p.Name, name) {
			return ProfileActionOut{Done: true, Message: fmt.Sprintf("Created and verified profile %q on network %q.", p.Name, n.Name)}, nil
		}
	}
	return ProfileActionOut{}, fmt.Errorf("eero accepted the request, but no profile %q is listed afterwards", name)
}

func (h Handlers) RenameProfile(ctx context.Context, in RenameProfileIn) (ProfileActionOut, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		return ProfileActionOut{}, errors.New("name must be 1 to 100 characters")
	}
	if isUnassigned(name) {
		return ProfileActionOut{}, fmt.Errorf("%q is the name of eero's built-in profile", unassigned)
	}
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ProfileActionOut{}, err
	}
	ps, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, err
	}
	set := profileSet{ps}
	p, err := set.find(in.Profile)
	if err != nil {
		return ProfileActionOut{}, err
	}
	if p.Name == name {
		return ProfileActionOut{DryRun: !in.Confirm, Message: fmt.Sprintf("Profile %q already has that name; nothing to do.", p.Name)}, nil
	}
	for _, o := range ps {
		if o.URL != p.URL && strings.EqualFold(o.Name, name) {
			return ProfileActionOut{}, fmt.Errorf("network %q already has a profile named %q", n.Name, o.Name)
		}
	}
	if !in.Confirm {
		return ProfileActionOut{DryRun: true, Message: fmt.Sprintf("Dry run: would rename profile %q to %q on network %q (its %d devices stay in it). Call again with confirm: true to do it.", p.Name, name, n.Name, len(p.Devices))}, nil
	}
	if err := c.RenameProfile(ctx, p.URL, name); err != nil {
		return ProfileActionOut{}, err
	}
	after, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, fmt.Errorf("eero accepted the rename, but re-reading profiles failed: %w", err)
	}
	for _, a := range after {
		if a.URL == p.URL {
			if a.Name != name {
				return ProfileActionOut{}, fmt.Errorf("eero accepted the request, but the profile is still named %q", a.Name)
			}
			return ProfileActionOut{Done: true, Message: fmt.Sprintf("Renamed and verified: profile %q is now %q.", p.Name, name)}, nil
		}
	}
	return ProfileActionOut{}, errors.New("eero accepted the request, but the profile is no longer listed")
}

// --- moves ---

// planMoves works out which devices change profile.
func planMoves(devs []eeroapi.Device, set profileSet, wants []string, toName string) ([]target, []Move, error) {
	var (
		ts    []target
		moves []Move
		errs  []string
		seen  = map[string]bool{}
	)
	for _, w := range wants {
		t, err := resolveDevice(devs, set, w)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		key := strings.ToLower(normMAC(t.MAC))
		if seen[key] {
			continue
		}
		seen[key] = true
		if t.URL == "" {
			errs = append(errs, fmt.Sprintf("device %s (%s) has no API URL", t.Name, t.MAC))
			continue
		}
		ts = append(ts, t)
		moves = append(moves, Move{Device: t.Name, MAC: t.MAC, From: set.nameOf(t.MAC), To: toName})
	}
	if len(errs) > 0 {
		return nil, nil, errors.New(strings.Join(errs, "; "))
	}
	return ts, moves, nil
}

// applyMoves takes the devices out of their current profiles, then adds them to
// dest (unless dest is nil, meaning Unassigned), writing full member lists.
func applyMoves(ctx context.Context, c eeroapi.Client, set profileSet, ts []target, dest *eeroapi.Profile) error {
	moving := map[string]bool{}
	sources := map[string]eeroapi.Profile{}
	var toAdd []target
	for _, t := range ts {
		key := strings.ToLower(normMAC(t.MAC))
		from, ok := set.profileOf(t.MAC)
		if ok && dest != nil && from.URL == dest.URL {
			continue
		}
		moving[key] = true
		toAdd = append(toAdd, t)
		if ok {
			sources[from.URL] = from
		}
	}
	for _, src := range sources {
		if err := c.SetProfileDevices(ctx, src.URL, memberURLs(src, moving, nil)); err != nil {
			return fmt.Errorf("taking devices out of %q: %w", src.Name, err)
		}
	}
	if dest != nil && len(toAdd) > 0 {
		if err := c.SetProfileDevices(ctx, dest.URL, memberURLs(*dest, nil, toAdd)); err != nil {
			return fmt.Errorf("adding devices to %q (they may now be Unassigned): %w", dest.Name, err)
		}
	}
	return nil
}

// verifyMoves re-reads profiles and fills in each move's result.
func verifyMoves(ctx context.Context, c eeroapi.Client, networkURL string, moves []Move) ([]Move, bool, error) {
	after, err := c.ListProfiles(ctx, networkURL)
	if err != nil {
		return moves, false, fmt.Errorf("re-reading profiles failed: %w", err)
	}
	set := profileSet{after}
	ok := true
	for i := range moves {
		now := set.nameOf(moves[i].MAC)
		switch {
		case moves[i].Result == "already there":
		case strings.EqualFold(now, moves[i].To):
			moves[i].Result = "moved"
		default:
			moves[i].Result = fmt.Sprintf("failed: eero lists it in %s", now)
			ok = false
		}
	}
	return moves, ok, nil
}

func (h Handlers) SetDeviceProfile(ctx context.Context, in SetDeviceProfileIn) (ProfileActionOut, error) {
	if len(in.Devices) == 0 {
		return ProfileActionOut{}, errors.New("devices is required: MAC addresses or exact device names")
	}
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ProfileActionOut{}, err
	}
	ps, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, err
	}
	devs, err := c.ListDevices(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, err
	}
	set := profileSet{ps}

	var dest *eeroapi.Profile
	toName := unassigned
	if !isUnassigned(in.Profile) {
		p, err := set.find(in.Profile)
		if err != nil {
			return ProfileActionOut{}, err
		}
		dest, toName = &p, p.Name
	}

	ts, moves, err := planMoves(devs, set, in.Devices, toName)
	if err != nil {
		return ProfileActionOut{}, err
	}
	changing := 0
	for i := range moves {
		if strings.EqualFold(moves[i].From, toName) {
			moves[i].Result = "already there"
		} else {
			moves[i].Result = "would move"
			changing++
		}
	}
	if changing == 0 {
		return ProfileActionOut{DryRun: !in.Confirm, Message: fmt.Sprintf("All %d devices are already in %q; nothing to do.", len(moves), toName), Moves: moves}, nil
	}
	if !in.Confirm {
		return ProfileActionOut{DryRun: true, Moves: moves, Message: fmt.Sprintf("Dry run: would move %d device(s) to %q on network %q. Call again with confirm: true to do it.", changing, toName, n.Name)}, nil
	}

	applyErr := applyMoves(ctx, c, set, ts, dest)
	moves, ok, verr := verifyMoves(ctx, c, n.URL, moves)
	if applyErr != nil {
		return ProfileActionOut{Moves: moves, Message: "Stopped: " + applyErr.Error()}, applyErr
	}
	if verr != nil {
		return ProfileActionOut{Moves: moves}, verr
	}
	if !ok {
		return ProfileActionOut{Moves: moves, Message: "eero accepted the changes, but some devices are not where they should be; see moves."}, errors.New("some moves did not take effect: " + failedMoves(moves))
	}
	return ProfileActionOut{Done: true, Moves: moves, Message: fmt.Sprintf("Moved and verified %d device(s) to %q.", changing, toName)}, nil
}

func failedMoves(ms []Move) string {
	var s []string
	for _, m := range ms {
		if strings.HasPrefix(m.Result, "failed") {
			s = append(s, fmt.Sprintf("%s (%s) %s", m.Device, m.MAC, m.Result))
		}
	}
	return strings.Join(s, "; ")
}

// --- delete ---

func (h Handlers) DeleteProfile(ctx context.Context, in DeleteProfileIn) (ProfileActionOut, error) {
	c, n, err := h.network(ctx, in.Network)
	if err != nil {
		return ProfileActionOut{}, err
	}
	ps, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{}, err
	}
	set := profileSet{ps}
	p, err := set.find(in.Profile)
	if err != nil {
		return ProfileActionOut{}, err
	}

	connected := 0
	for _, m := range p.Devices {
		if m.Connected {
			connected++
		}
	}
	var dest *eeroapi.Profile
	toName := unassigned
	if strings.TrimSpace(in.MoveTo) != "" && !isUnassigned(in.MoveTo) {
		d, err := set.find(in.MoveTo)
		if err != nil {
			return ProfileActionOut{}, fmt.Errorf("move_to: %w", err)
		}
		if d.URL == p.URL {
			return ProfileActionOut{}, errors.New("move_to must be a different profile")
		}
		dest, toName = &d, d.Name
	} else if strings.TrimSpace(in.MoveTo) == "" && connected > 0 {
		return ProfileActionOut{}, fmt.Errorf("profile %q has %d connected device(s); pass move_to (another profile, or Unassigned) to move its devices first", p.Name, connected)
	}

	var ts []target
	var moves []Move
	for _, m := range p.Devices {
		if m.URL == "" {
			return ProfileActionOut{}, fmt.Errorf("member %s (%s) has no API URL; can't move it safely", m.Name, m.MAC)
		}
		ts = append(ts, target{URL: m.URL, MAC: m.MAC, Name: m.Name})
		moves = append(moves, Move{Device: m.Name, MAC: m.MAC, From: p.Name, To: toName, Result: "would move"})
	}
	what := fmt.Sprintf("profile %q on network %q", p.Name, n.Name)
	if !in.Confirm {
		msg := fmt.Sprintf("Dry run: would delete %s.", what)
		if len(moves) > 0 {
			msg = fmt.Sprintf("Dry run: would move its %d device(s) to %q, then delete %s.", len(moves), toName, what)
		}
		return ProfileActionOut{DryRun: true, Moves: moves, Message: msg + " Call again with confirm: true to do it."}, nil
	}

	// Empty the profile first, so the delete is always of an empty profile.
	if len(ts) > 0 {
		if err := applyMoves(ctx, c, set, ts, dest); err != nil {
			moves, _, _ = verifyMoves(ctx, c, n.URL, moves)
			return ProfileActionOut{Moves: moves, Message: "Stopped before deleting: " + err.Error()}, err
		}
		var ok bool
		moves, ok, err = verifyMoves(ctx, c, n.URL, moves)
		if err != nil {
			return ProfileActionOut{Moves: moves}, err
		}
		if !ok {
			return ProfileActionOut{Moves: moves, Message: "Not deleted: some devices did not move."}, errors.New("not deleted; some devices did not move: " + failedMoves(moves))
		}
	}
	if err := c.DeleteProfile(ctx, p.URL); err != nil {
		return ProfileActionOut{Moves: moves}, err
	}
	after, err := c.ListProfiles(ctx, n.URL)
	if err != nil {
		return ProfileActionOut{Moves: moves}, fmt.Errorf("eero accepted the delete, but re-reading profiles failed: %w", err)
	}
	for _, a := range after {
		if a.URL == p.URL {
			return ProfileActionOut{Moves: moves}, fmt.Errorf("eero accepted the request, but %s is still listed", what)
		}
	}
	return ProfileActionOut{Done: true, Moves: moves, Message: fmt.Sprintf("Deleted and verified %s.", what)}, nil
}

func parseMAC(s string) (string, error) {
	hw, err := net.ParseMAC(s)
	if err != nil {
		return "", err
	}
	return hw.String(), nil
}
