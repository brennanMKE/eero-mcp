package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
)

func dev(name, mac string, connected bool) eeroapi.Device {
	return eeroapi.Device{URL: "/2.2/networks/1/devices/" + strings.ReplaceAll(mac, ":", ""), Name: name, MAC: mac, Connected: connected}
}

func member(d eeroapi.Device) eeroapi.ProfileMember {
	return eeroapi.ProfileMember{URL: d.URL, Name: d.Name, MAC: d.MAC, Connected: d.Connected}
}

// profileNet is Winterfell in miniature: IoT with an offline member, Mac with a
// stale member missing from the device list, Apple TV, and the default profile.
func profileNet() *fake {
	pi := dev("pi", "d8:3a:dd:89:83:9d", false)
	tv := dev("Bedroom-TV", "c8:69:cd:49:4e:21", true)
	echo := dev("Kitchen Echo", "44:00:00:00:00:01", true)
	echo2 := dev("Kitchen Echo", "44:00:00:00:00:02", true)
	mini := dev("mac-mini", "14:98:77:5c:a0:77", true)
	stale := eeroapi.ProfileMember{URL: "/2.2/networks/1/devices/42877ae07674", Name: "42:87:7a:e0:76:74", MAC: "42:87:7a:e0:76:74"}
	return &fake{
		nets:    []eeroapi.Network{home},
		devices: []eeroapi.Device{pi, tv, echo, echo2, mini},
		profiles: []eeroapi.Profile{
			{Name: "IoT", URL: "/2.2/networks/1/profiles/1", Devices: []eeroapi.ProfileMember{member(pi)}},
			{Name: "Mac", URL: "/2.2/networks/1/profiles/2", Devices: []eeroapi.ProfileMember{stale}},
			{Name: "Apple TV", URL: "/2.2/networks/1/profiles/3", Devices: []eeroapi.ProfileMember{member(tv)}},
			{Name: "Unassigned", URL: "/2.2/networks/1/profiles/9", Default: true,
				Devices: []eeroapi.ProfileMember{member(echo), member(echo2), member(mini)}},
		},
	}
}

func members(f *fake, name string) []string {
	for _, p := range f.profiles {
		if p.Name == name {
			var out []string
			for _, m := range p.Devices {
				out = append(out, m.MAC)
			}
			return out
		}
	}
	return nil
}

func TestCreateProfile(t *testing.T) {
	ctx := context.Background()
	f := profileNet()
	h := handlers(f)
	out, err := h.CreateProfile(ctx, CreateProfileIn{Name: "TV"})
	if err != nil || !out.DryRun || len(f.writes) != 0 {
		t.Fatalf("dry run: %+v %v %v", out, err, f.writes)
	}
	out, err = h.CreateProfile(ctx, CreateProfileIn{Name: "TV", Confirm: true})
	if err != nil || !out.Done {
		t.Fatalf("create: %+v %v", out, err)
	}
	for _, bad := range []string{"iot", "Unassigned", ""} {
		if _, err := h.CreateProfile(ctx, CreateProfileIn{Name: bad, Confirm: true}); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	f.ignore = true
	if _, err := h.CreateProfile(ctx, CreateProfileIn{Name: "Ghost", Confirm: true}); err == nil || !strings.Contains(err.Error(), "no profile") {
		t.Fatalf("unverified create must fail, got %v", err)
	}
}

func TestRenameProfile(t *testing.T) {
	ctx := context.Background()
	f := profileNet()
	h := handlers(f)
	out, err := h.RenameProfile(ctx, RenameProfileIn{Profile: "iot", Name: "Raspberry Pi", Confirm: true})
	if err != nil || !out.Done || members(f, "Raspberry Pi") == nil {
		t.Fatalf("rename: %+v %v", out, err)
	}
	if _, err := h.RenameProfile(ctx, RenameProfileIn{Profile: "Unassigned", Name: "x", Confirm: true}); err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Fatalf("default profile must be refused, got %v", err)
	}
	if _, err := h.RenameProfile(ctx, RenameProfileIn{Profile: "Mac", Name: "apple tv", Confirm: true}); err == nil {
		t.Fatal("name clash must be refused")
	}
	f.ignore = true
	if _, err := h.RenameProfile(ctx, RenameProfileIn{Profile: "Mac", Name: "Macs", Confirm: true}); err == nil || !strings.Contains(err.Error(), "still named") {
		t.Fatalf("unverified rename must fail, got %v", err)
	}
}

func TestSetDeviceProfile(t *testing.T) {
	ctx := context.Background()
	f := profileNet()
	h := handlers(f)

	in := SetDeviceProfileIn{Devices: []string{"Bedroom-TV", "14:98:77:5C:A0:77", "pi"}, Profile: "Mac"}
	out, err := h.SetDeviceProfile(ctx, in)
	if err != nil || !out.DryRun || len(f.writes) != 0 || len(out.Moves) != 3 || out.Moves[0].From != "Apple TV" || out.Moves[1].From != "Unassigned" {
		t.Fatalf("dry run: %+v %v %v", out, err, f.writes)
	}

	in.Confirm = true
	out, err = h.SetDeviceProfile(ctx, in)
	if err != nil || !out.Done {
		t.Fatalf("move: %+v %v", out, err)
	}
	for _, m := range out.Moves {
		if m.Result != "moved" {
			t.Errorf("%s: %s", m.Device, m.Result)
		}
	}
	got := strings.Join(members(f, "Mac"), ",")
	if got != "42:87:7a:e0:76:74,c8:69:cd:49:4e:21,14:98:77:5c:a0:77,d8:3a:dd:89:83:9d" {
		t.Fatalf("existing members are kept, new ones added: %s", got)
	}
	if len(members(f, "Apple TV")) != 0 || len(members(f, "IoT")) != 0 {
		t.Fatal("moved devices leave their old profiles")
	}

	// Again: nothing to do, no writes.
	n := len(f.writes)
	out, _ = h.SetDeviceProfile(ctx, in)
	if len(f.writes) != n || out.Moves[0].Result != "already there" {
		t.Fatalf("idempotent: %+v writes %v", out, f.writes[n:])
	}

	// Back to Unassigned: taken out of Mac, the stale member stays.
	out, err = h.SetDeviceProfile(ctx, SetDeviceProfileIn{Devices: []string{"pi"}, Profile: "unassigned", Confirm: true})
	if err != nil || out.Moves[0].Result != "moved" || strings.Contains(strings.Join(members(f, "Mac"), ","), "d8:3a") ||
		!strings.Contains(strings.Join(members(f, "Mac"), ","), "42:87") {
		t.Fatalf("unassign: %+v %v %v", out, err, members(f, "Mac"))
	}
}

func TestSetDeviceProfileRefusesAmbiguity(t *testing.T) {
	ctx := context.Background()
	f := profileNet()
	h := handlers(f)
	cases := map[string]SetDeviceProfileIn{
		"two devices one name": {Devices: []string{"Kitchen Echo"}, Profile: "Mac", Confirm: true},
		"no such device":       {Devices: []string{"Bedroom"}, Profile: "Mac", Confirm: true},
		"no such profile":      {Devices: []string{"pi"}, Profile: "TV", Confirm: true},
		"one bad in batch":     {Devices: []string{"pi", "nope"}, Profile: "Mac", Confirm: true},
	}
	for name, in := range cases {
		if _, err := h.SetDeviceProfile(ctx, in); err == nil {
			t.Errorf("%s: want error", name)
		} else if name == "two devices one name" && !strings.Contains(err.Error(), "44:00:00:00:00:02") {
			t.Errorf("ambiguity lists candidates: %v", err)
		} else if name == "no such device" && !strings.Contains(err.Error(), "Bedroom-TV") {
			t.Errorf("no match suggests near names: %v", err)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("refusals must not write: %v", f.writes)
	}
}

func TestSetDeviceProfileVerifies(t *testing.T) {
	f := profileNet()
	f.ignore = true
	out, err := handlers(f).SetDeviceProfile(context.Background(), SetDeviceProfileIn{Devices: []string{"pi"}, Profile: "Mac", Confirm: true})
	if err == nil || out.Moves[0].Result != "failed: eero lists it in IoT" {
		t.Fatalf("a move that didn't take is reported per device: %+v %v", out, err)
	}
}

func TestDeleteProfile(t *testing.T) {
	ctx := context.Background()
	f := profileNet()
	h := handlers(f)

	if _, err := h.DeleteProfile(ctx, DeleteProfileIn{Profile: "Apple TV", Confirm: true}); err == nil || !strings.Contains(err.Error(), "connected") {
		t.Fatalf("connected devices without move_to must be refused, got %v", err)
	}
	if _, err := h.DeleteProfile(ctx, DeleteProfileIn{Profile: "Unassigned", Confirm: true}); err == nil {
		t.Fatal("default profile must be refused")
	}
	if len(f.writes) != 0 {
		t.Fatalf("refusals must not write: %v", f.writes)
	}

	out, err := h.DeleteProfile(ctx, DeleteProfileIn{Profile: "Apple TV", MoveTo: "Mac"})
	if err != nil || !out.DryRun || len(out.Moves) != 1 {
		t.Fatalf("dry run: %+v %v", out, err)
	}
	out, err = h.DeleteProfile(ctx, DeleteProfileIn{Profile: "Apple TV", MoveTo: "Mac", Confirm: true})
	if err != nil || !out.Done || out.Moves[0].Result != "moved" {
		t.Fatalf("delete with move: %+v %v", out, err)
	}
	if members(f, "Apple TV") != nil || !strings.Contains(strings.Join(members(f, "Mac"), ","), "c8:69") {
		t.Fatal("TV moved to Mac and Apple TV gone")
	}
	// The profile was emptied before the DELETE.
	want := "set /2.2/networks/1/profiles/3 0,set /2.2/networks/1/profiles/2 2,delete /2.2/networks/1/profiles/3"
	if strings.Join(f.writes, ",") != want {
		t.Fatalf("empty it, add to move_to, then delete:\n%v\nwant %s", f.writes, want)
	}

	// Only offline members: allowed without move_to; they go to Unassigned.
	out, err = h.DeleteProfile(ctx, DeleteProfileIn{Profile: "IoT", Confirm: true})
	if err != nil || !out.Done || out.Moves[0].To != "Unassigned" {
		t.Fatalf("delete with offline members: %+v %v", out, err)
	}
}
