// Package eeroapi is a thin interface over the unofficial eero API. It is the only
// package that imports eero-go, so an API change breaks only this package.
//
// The types here are this project's own, holding only the fields the tools return.
package eeroapi

import (
	"context"
	"errors"
)

// ErrNotLoggedIn means there is no saved token, or the API rejected it.
// Tool handlers turn it into: "Not logged in. Run `eero-mcp login` in a terminal."
var ErrNotLoggedIn = errors.New("not logged in")

// Client is everything the tools need from eero. Fake it in tests.
type Client interface {
	ListNetworks(ctx context.Context) ([]Network, error)
	NetworkStatus(ctx context.Context, networkURL string) (*NetworkStatus, error)
	ListEeros(ctx context.Context, networkURL string) ([]Eero, error)
	ListDevices(ctx context.Context, networkURL string) ([]Device, error)
	ListProfiles(ctx context.Context, networkURL string) ([]Profile, error)

	PauseProfile(ctx context.Context, profileURL string) error
	UnpauseProfile(ctx context.Context, profileURL string) error
	// RebootNetwork reboots every eero on the network.
	RebootNetwork(ctx context.Context, networkURL string) error
}

type Network struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Status string `json:"status,omitempty"`
}

type NetworkStatus struct {
	Name           string `json:"name"`
	Status         string `json:"status,omitempty"`
	InternetHealth string `json:"internet_health,omitempty"`
	SpeedTest      *Speed `json:"speed_test,omitempty"`
	UpdateStatus   string `json:"update_status,omitempty"`
	// DNSMode is the DNS setting, such as "automatic" or "custom".
	DNSMode   string   `json:"dns_mode,omitempty"`
	DNS       []string `json:"dns,omitempty"`
	AdBlock   *bool    `json:"ad_block,omitempty"`
	EeroCount int      `json:"eero_count"`
}

type Speed struct {
	DownMbps float64 `json:"down_mbps"`
	UpMbps   float64 `json:"up_mbps"`
	At       string  `json:"at,omitempty"`
}

type Eero struct {
	Model    string `json:"model"`
	Location string `json:"location,omitempty"`
	Gateway  bool   `json:"gateway"`
	Primary  bool   `json:"primary"`
	Status   string `json:"status,omitempty"`
	IP       string `json:"ip,omitempty"`
}

type Device struct {
	Name           string `json:"name"`
	Manufacturer   string `json:"manufacturer,omitempty"`
	MAC            string `json:"mac"`
	IP             string `json:"ip,omitempty"`
	Connected      bool   `json:"connected"`
	Eero           string `json:"eero,omitempty"`
	ConnectionType string `json:"connection_type,omitempty"` // wired or wireless
	Profile        string `json:"profile,omitempty"`

	// Addition to the spec: wireless link quality, when the API provides it.
	SignalDBm  *int   `json:"signal_dbm,omitempty"`
	Band       string `json:"band,omitempty"` // 2.4GHz, 5GHz, 6GHz
	RxBitrate  string `json:"rx_bitrate,omitempty"`
	TxBitrate  string `json:"tx_bitrate,omitempty"`
	SignalBars *int   `json:"signal_bars,omitempty"`
}

type Profile struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Paused      bool   `json:"paused"`
	DeviceCount int    `json:"device_count"`
}
