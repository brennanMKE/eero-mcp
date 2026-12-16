package eeroapi

// Reservations are not in eero-go.
//
// All three calls are confirmed against the live API. GET {network}/reservations
// returns a list of {url, description, ip, mac, device}. Create is
// POST {network}/reservations with JSON {ip, mac, description}, and delete is
// DELETE {reservation url}; both were learned from the open-source clients
// eero-api and Dashboard_EERO-HA. The tools re-read the list after either,
// rather than trusting the HTTP status. Writes are never retried.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/arvarik/eero-go/eero"
)

func (c *client) ListReservations(ctx context.Context, networkURL string) ([]Reservation, error) {
	rs, err := retry(ctx, func() ([]Reservation, error) { return c.getReservations(ctx, networkURL) })
	return rs, mapErr(err)
}

func (c *client) CreateReservation(ctx context.Context, networkURL string, r Reservation) error {
	body := map[string]string{"ip": r.IP, "mac": r.MAC, "description": r.Description}
	_, err := c.call(ctx, http.MethodPost, networkURL+"/reservations", body)
	if err != nil {
		return mapErr(fmt.Errorf("create reservation: %w", err))
	}
	return nil
}

func (c *client) DeleteReservation(ctx context.Context, reservationURL string) error {
	if reservationURL == "" {
		return fmt.Errorf("delete reservation: no reservation URL")
	}
	_, err := c.call(ctx, http.MethodDelete, reservationURL, nil)
	if err != nil {
		return mapErr(fmt.Errorf("delete reservation: %w", err))
	}
	return nil
}

func (c *client) getReservations(ctx context.Context, networkURL string) ([]Reservation, error) {
	data, err := c.call(ctx, http.MethodGet, networkURL+"/reservations", nil)
	if err != nil {
		return nil, fmt.Errorf("reservations: %w", err)
	}
	var items []struct {
		URL         string `json:"url"`
		Description string `json:"description"`
		IP          string `json:"ip"`
		MAC         string `json:"mac"`
	}
	if len(data) > 0 && string(data) != "null" {
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, fmt.Errorf("reservations: decoding response: %w", err)
		}
	}
	rs := make([]Reservation, 0, len(items))
	for _, r := range items {
		rs = append(rs, Reservation{URL: r.URL, Description: r.Description, IP: r.IP, MAC: r.MAC})
	}
	return rs, nil
}

// call sends one request to an API path such as /2.2/networks/1/reservations,
// with the session from the client's cookie jar, and returns the "data" field.
func (c *client) call(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	base, err := url.Parse(c.c.BaseURL)
	if err != nil {
		return nil, err
	}
	rel, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	u := base.ResolveReference(rel)
	if u.Host != base.Host {
		return nil, fmt.Errorf("refusing request to %s", u.Host)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.c.UserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	var out struct {
		Meta eero.APIError   `json:"meta"`
		Data json.RawMessage `json:"data"`
	}
	decErr := json.Unmarshal(raw, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || out.Meta.Code >= 400 {
		apiErr := out.Meta
		apiErr.HTTPStatusCode = resp.StatusCode
		if apiErr.Code == 0 {
			apiErr.Code = resp.StatusCode
		}
		return nil, &apiErr
	}
	if decErr != nil && len(raw) > 0 {
		return nil, fmt.Errorf("decoding response: %w", decErr)
	}
	return out.Data, nil
}
