package eeroapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAmazonAuthorizationURL(t *testing.T) {
	a, err := NewAmazonLogin()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(a.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "www.amazon.com" || u.Path != "/ap/signin" {
		t.Fatalf("sign-in URL: %s", a.AuthorizationURL)
	}
	q := u.Query()
	sum := sha256.Sum256([]byte(a.verifier))
	if q.Get("openid.oa2.code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) || q.Get("openid.oa2.code_challenge_method") != "S256" {
		t.Fatal("PKCE challenge must be base64url(SHA-256(verifier))")
	}
	if q.Get("openid.return_to") != "https://www.amazon.com/ap/maplanding?state="+a.state {
		t.Fatalf("return_to: %s", q.Get("openid.return_to"))
	}
	if q.Get("openid.oa2.client_id") != "device:"+a.clientID || q.Get("openid.oa2.scope") != "device_auth_access" {
		t.Fatalf("client id or scope: %v", q)
	}
	raw, err := hex.DecodeString(a.clientID)
	if err != nil || !strings.HasSuffix(string(raw), "#A2W01JEFAJFTXI") || len(raw) != 32+15 {
		t.Fatalf("client id must be hex of SERIAL#A2W01JEFAJFTXI, got %q", raw)
	}

	b, _ := NewAmazonLogin()
	if b.state == a.state || b.verifier == a.verifier || b.clientID == a.clientID {
		t.Fatal("each attempt must have fresh state, verifier and client id")
	}
}

func landing(state string, extra url.Values) string {
	q := url.Values{"state": {state}, "openid.oa2.authorization_code": {"CODE123"}, "openid.oa2.scope": {"device_auth_access"}}
	for k, v := range extra {
		q[k] = v
	}
	return "https://www.amazon.com/ap/maplanding?" + q.Encode()
}

func TestAuthorizationCode(t *testing.T) {
	a, _ := NewAmazonLogin()

	if code, err := a.authorizationCode("  " + landing(a.state, nil) + "\n"); err != nil || code != "CODE123" {
		t.Fatalf("good address: %q, %v", code, err)
	}
	bad := map[string]string{
		"other host":     strings.Replace(landing(a.state, nil), "www.amazon.com", "evil.example", 1),
		"http":           strings.Replace(landing(a.state, nil), "https://", "http://", 1),
		"other path":     strings.Replace(landing(a.state, nil), "/ap/maplanding", "/ap/signin", 1),
		"wrong state":    landing("someone-else", nil),
		"no code":        "https://www.amazon.com/ap/maplanding?state=" + a.state,
		"amazon error":   landing(a.state, url.Values{"openid.oa2.error": {"access_denied"}}),
		"cancelled":      landing(a.state, url.Values{"openid.mode": {"cancel"}}),
		"wrong scope":    landing(a.state, url.Values{"openid.oa2.scope": {"profile"}}),
		"two codes":      landing(a.state, url.Values{"openid.oa2.authorization_code": {"A", "B"}}),
		"not a URL":      "hello",
		"too long":       landing(a.state, url.Values{"pad": {strings.Repeat("x", 9000)}}),
		"with user info": strings.Replace(landing(a.state, nil), "https://", "https://me@", 1),
	}
	for name, addr := range bad {
		if _, err := a.authorizationCode(addr); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if !IsReturnURL(landing(a.state, nil)) || IsReturnURL("https://www.amazon.com/") {
		t.Fatal("IsReturnURL")
	}
}

// fakeServers stands in for api.amazon.com and the eero API.
func fakeServers(t *testing.T, eeroStatus int, eeroBody string, setCookie bool) {
	t.Helper()
	amazon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.Header.Get("x-amzn-identity-auth-domain") != "api.amazon.com" || in["source_token"] != "CODE123" ||
			in["source_token_type"] != "authorization_code" || in["code_verifier"] == "" || in["client_domain"] != "DeviceLegacy" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"Atna|amazon-token","token_type":"bearer","expires_in":3600}`))
	}))
	eeroSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2.2/login/amazon" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		if r.PostForm.Get("auth_token") != "Atna|amazon-token" || r.PostForm.Get("create_account") != "false" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"meta":{"code":400,"error":"error.bad_request"}}`))
			return
		}
		if setCookie {
			http.SetCookie(w, &http.Cookie{Name: "s", Value: "cookie-session"})
		}
		w.WriteHeader(eeroStatus)
		_, _ = w.Write([]byte(eeroBody))
	}))
	t.Cleanup(amazon.Close)
	t.Cleanup(eeroSrv.Close)

	oldTok, oldBase, oldCheck := amazonTokenURL, eeroBaseURL, checkSession
	amazonTokenURL, eeroBaseURL = amazon.URL+"/auth/token", eeroSrv.URL+"/2.2"
	checkSession = func(_ context.Context, token string) error {
		if token == "rejected" {
			return ErrNotLoggedIn
		}
		return nil
	}
	t.Cleanup(func() { amazonTokenURL, eeroBaseURL, checkSession = oldTok, oldBase, oldCheck })
}

func TestAmazonCompleteCookie(t *testing.T) {
	fakeServers(t, 200, `{"meta":{"code":200},"data":{"user_token":"body-session"}}`, true)
	a, _ := NewAmazonLogin()
	tok, err := a.Complete(context.Background(), landing(a.state, nil))
	if err != nil || tok != "cookie-session" {
		t.Fatalf("session cookie wins: %q, %v", tok, err)
	}
}

func TestAmazonCompleteBody(t *testing.T) {
	fakeServers(t, 200, `{"meta":{"code":200},"data":{"user_token":"body-session"}}`, false)
	a, _ := NewAmazonLogin()
	tok, err := a.Complete(context.Background(), landing(a.state, nil))
	if err != nil || tok != "body-session" {
		t.Fatalf("data.user_token: %q, %v", tok, err)
	}
}

func TestAmazonCompleteNotLinked(t *testing.T) {
	fakeServers(t, 401, `{"meta":{"code":401,"error":"error.login.unknown"}}`, false)
	a, _ := NewAmazonLogin()
	_, err := a.Complete(context.Background(), landing(a.state, nil))
	if err == nil || !strings.Contains(err.Error(), "not linked") {
		t.Fatalf("want not-linked error, got %v", err)
	}
}

func TestAmazonCompleteRejectedSession(t *testing.T) {
	fakeServers(t, 200, `{"meta":{"code":200},"data":{"user_token":"rejected"}}`, false)
	a, _ := NewAmazonLogin()
	if _, err := a.Complete(context.Background(), landing(a.state, nil)); err == nil {
		t.Fatal("a session eero rejects must not be returned")
	}
}

func TestAmazonCompleteNoSecretsInErrors(t *testing.T) {
	fakeServers(t, 500, `{"meta":{"code":500,"error":"error.internal"},"data":{"user_token":"leak-me"}}`, false)
	a, _ := NewAmazonLogin()
	_, err := a.Complete(context.Background(), landing(a.state, nil))
	if err == nil {
		t.Fatal("want error")
	}
	for _, secret := range []string{"leak-me", "amazon-token", "CODE123", a.verifier} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks a secret: %v", err)
		}
	}
}

func TestExtractReturnURL(t *testing.T) {
	a, _ := NewAmazonLogin()
	good := landing(a.state, nil)
	for name, in := range map[string]string{
		"plain":           good,
		"bracketed paste": "\x1b[200~" + good + "\x1b[201~",
		"quoted":          `"` + good + `"`,
		"with spaces":     "  " + good + "  \n",
	} {
		if got := ExtractReturnURL(in); got != good {
			t.Errorf("%s: got %q", name, got)
		}
	}
	for _, in := range []string{"", "hello", "https://www.amazon.com/ap/signin?x=1", "https://www.amazon.com/ap/maplanding"} {
		if got := ExtractReturnURL(in); got != "" {
			t.Errorf("%q: want none, got %q", in, got)
		}
	}
}
