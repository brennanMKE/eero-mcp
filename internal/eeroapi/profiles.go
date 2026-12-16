package eeroapi

// Profiles are read and written here, not through eero-go, which drops the
// "default" flag and member URLs and has no profile writes.
//
// Live behaviour (read with GETs on a real network): a profile has
// {url, name, paused, default, devices, ...}. The default profile ("Unassigned",
// default: true) holds devices that are in no other profile; it may be missing
// from the profile list while still readable at its URL.
//
// Writes were learned from the open-source clients eero-api,
// unofficial_eero_desktop_native and mesh-ui, and all four are confirmed against
// the live API:
//   - create: POST {network}/profiles {"name"}
//   - rename: PUT {profile} {"name"}
//   - delete: DELETE {profile}, always of an empty profile here
//   - members: PUT {profile} {"devices": [{"url"}...]}, which REPLACES the whole
//     member list, so callers must send every member they want to keep.
// Writes are never retried; the tools re-read after each one.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/arvarik/eero-go/eero"
)

func (c *client) ListProfiles(ctx context.Context, networkURL string) ([]Profile, error) {
	ps, err := retry(ctx, func() ([]Profile, error) { return c.getProfiles(ctx, networkURL) })
	return ps, mapErr(err)
}

func (c *client) getProfiles(ctx context.Context, networkURL string) ([]Profile, error) {
	data, err := c.call(ctx, http.MethodGet, networkURL+"/profiles", nil)
	if err != nil {
		return nil, fmt.Errorf("profiles: %w", err)
	}
	var items []struct {
		URL     string        `json:"url"`
		Name    string        `json:"name"`
		Paused  bool          `json:"paused"`
		Default bool          `json:"default"`
		Devices []eero.Device `json:"devices"`
	}
	if len(data) > 0 && string(data) != "null" {
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, fmt.Errorf("profiles: decoding response: %w", err)
		}
	}
	out := make([]Profile, 0, len(items))
	for _, p := range items {
		prof := Profile{Name: p.Name, URL: p.URL, Paused: p.Paused, Default: p.Default, DeviceCount: len(p.Devices)}
		for _, d := range p.Devices {
			prof.Devices = append(prof.Devices, ProfileMember{URL: d.URL, Name: deviceName(d), MAC: d.MAC, Connected: d.Connected})
		}
		out = append(out, prof)
	}
	return out, nil
}

func (c *client) CreateProfile(ctx context.Context, networkURL, name string) error {
	_, err := c.call(ctx, http.MethodPost, networkURL+"/profiles", map[string]string{"name": name})
	if err != nil {
		return mapErr(fmt.Errorf("create profile: %w", err))
	}
	return nil
}

func (c *client) RenameProfile(ctx context.Context, profileURL, name string) error {
	if err := checkProfileURL(profileURL); err != nil {
		return err
	}
	_, err := c.call(ctx, http.MethodPut, profileURL, map[string]string{"name": name})
	if err != nil {
		return mapErr(fmt.Errorf("rename profile: %w", err))
	}
	return nil
}

func (c *client) DeleteProfile(ctx context.Context, profileURL string) error {
	if err := checkProfileURL(profileURL); err != nil {
		return err
	}
	_, err := c.call(ctx, http.MethodDelete, profileURL, nil)
	if err != nil {
		return mapErr(fmt.Errorf("delete profile: %w", err))
	}
	return nil
}

func (c *client) SetProfileDevices(ctx context.Context, profileURL string, deviceURLs []string) error {
	if err := checkProfileURL(profileURL); err != nil {
		return err
	}
	type ref struct {
		URL string `json:"url"`
	}
	refs := make([]ref, 0, len(deviceURLs))
	for _, u := range deviceURLs {
		if !strings.Contains(u, "/devices/") {
			return fmt.Errorf("set profile devices: %q is not a device URL", u)
		}
		refs = append(refs, ref{URL: u})
	}
	_, err := c.call(ctx, http.MethodPut, profileURL, map[string]any{"devices": refs})
	if err != nil {
		return mapErr(fmt.Errorf("set profile devices: %w", err))
	}
	return nil
}

func checkProfileURL(u string) error {
	if !strings.Contains(u, "/profiles/") {
		return fmt.Errorf("%q is not a profile URL", u)
	}
	return nil
}
