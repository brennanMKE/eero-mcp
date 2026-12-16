package eeroapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestListProfilesDefault(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"meta":{"code":200},"data":[
			{"url":"/2.2/networks/1/profiles/2","name":"Mac","paused":false,"default":false,
			 "devices":[{"url":"/2.2/networks/1/devices/aabbccddeeff","mac":"aa:bb:cc:dd:ee:ff","hostname":"mini","connected":true}]},
			{"url":"/2.2/networks/1/profiles/9","name":"Unassigned","paused":false,"default":true,"devices":[]}]}`))
	})
	ps, err := c.ListProfiles(context.Background(), "/2.2/networks/1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Default || !ps[1].Default || ps[0].DeviceCount != 1 {
		t.Fatalf("profiles: %+v", ps)
	}
	m := ps[0].Devices[0]
	if m.URL != "/2.2/networks/1/devices/aabbccddeeff" || m.Name != "mini" || !m.Connected {
		t.Fatalf("member: %+v", m)
	}
}

func TestProfileWrites(t *testing.T) {
	var got []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		_, _ = w.Write([]byte(`{"meta":{"code":200},"data":null}`))
	})
	ctx := context.Background()
	steps := []error{
		c.CreateProfile(ctx, "/2.2/networks/1", "TV"),
		c.RenameProfile(ctx, "/2.2/networks/1/profiles/5", "Raspberry Pi"),
		c.SetProfileDevices(ctx, "/2.2/networks/1/profiles/5", []string{"/2.2/networks/1/devices/aa", "/2.2/networks/1/devices/bb"}),
		c.SetProfileDevices(ctx, "/2.2/networks/1/profiles/5", nil),
		c.DeleteProfile(ctx, "/2.2/networks/1/profiles/5"),
	}
	for i, err := range steps {
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{
		`POST /2.2/networks/1/profiles {"name":"TV"}`,
		`PUT /2.2/networks/1/profiles/5 {"name":"Raspberry Pi"}`,
		`PUT /2.2/networks/1/profiles/5 {"devices":[{"url":"/2.2/networks/1/devices/aa"},{"url":"/2.2/networks/1/devices/bb"}]}`,
		`PUT /2.2/networks/1/profiles/5 {"devices":[]}`,
		`DELETE /2.2/networks/1/profiles/5 `,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := c.SetProfileDevices(ctx, "/2.2/networks/1/profiles/5", []string{"/2.2/networks/1/profiles/6"}); err == nil {
		t.Fatal("a non-device URL must be refused")
	}
	if err := c.DeleteProfile(ctx, "/2.2/networks/1"); err == nil {
		t.Fatal("deleting a non-profile URL must be refused")
	}
}
