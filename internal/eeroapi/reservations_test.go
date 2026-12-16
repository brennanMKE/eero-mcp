package eeroapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/arvarik/eero-go/eero"
)

func testClient(t *testing.T, h http.HandlerFunc) *client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := eero.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	c.BaseURL = srv.URL + "/2.2"
	if err := c.SetSessionCookie("tok"); err != nil {
		t.Fatal(err)
	}
	return &client{c: c}
}

func TestListReservations(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/2.2/networks/1/reservations" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"meta":{"code":200},"data":[{"url":"/2.2/networks/1/reservations/aa","description":"nas",
			"ip":"192.168.4.20","mac":"aa:bb:cc:dd:ee:ff","device":"/2.2/networks/1/devices/aabbccddeeff"}]}`))
	})
	rs, err := c.ListReservations(context.Background(), "/2.2/networks/1")
	if err != nil || len(rs) != 1 || rs[0] != (Reservation{URL: "/2.2/networks/1/reservations/aa", Description: "nas", IP: "192.168.4.20", MAC: "aa:bb:cc:dd:ee:ff"}) {
		t.Fatalf("got %+v, %v", rs, err)
	}
}

func TestListReservationsAuthError(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"meta":{"code":401,"error":"error.session.invalid"}}`))
	})
	if _, err := c.ListReservations(context.Background(), "/2.2/networks/1"); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("want ErrNotLoggedIn, got %v", err)
	}
}

func TestReservationWrites(t *testing.T) {
	var got []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"meta":{"code":201},"data":{"url":"/2.2/networks/1/reservations/x"}}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ctx := context.Background()
	if err := c.CreateReservation(ctx, "/2.2/networks/1", Reservation{IP: "192.168.4.46", MAC: "2c:cf:67:42:51:f8", Description: "diane"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteReservation(ctx, "/2.2/networks/1/reservations/x"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`POST /2.2/networks/1/reservations {"description":"diane","ip":"192.168.4.46","mac":"2c:cf:67:42:51:f8"}`,
		`DELETE /2.2/networks/1/reservations/x `,
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("requests:\n%q\nwant\n%q", got, want)
	}
}

func TestReservationWriteNotRetried(t *testing.T) {
	calls := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	})
	err := c.CreateReservation(context.Background(), "/2.2/networks/1", Reservation{IP: "1.2.3.4", MAC: "aa"})
	if err == nil || calls != 1 {
		t.Fatalf("a failed write is reported, not retried: calls=%d err=%v", calls, err)
	}
}
