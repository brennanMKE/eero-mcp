package eeroapi

// Login with Amazon, for eero accounts that sign in with Amazon. eero-go has no
// support for it. The flow follows the one in Dashboard_EERO-HA
// (github.com/Gamerz32/Dashboard_EERO-HA, MIT, Copyright (c) 2026 Enrico Flammini):
//
//  1. The user signs in to Amazon in a browser at AuthorizationURL (OpenID with
//     an OAuth2 PKCE extension). Amazon lands on www.amazon.com/ap/maplanding with
//     a one-time openid.oa2.authorization_code.
//  2. That code and the PKCE verifier are exchanged at api.amazon.com/auth/token
//     for an Amazon access token.
//  3. eero's POST /2.2/login/amazon turns the access token into an eero session.
//
// Neither the Amazon password nor any token passes through a log or an error message.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/arvarik/eero-go/eero"
)

// ErrAmazonLogin means eero does not know the email as a direct login: the account
// signs in with Amazon. Use NewAmazonLogin.
var ErrAmazonLogin = errors.New("this eero account signs in with Amazon")

// Endpoints, variables so tests can point them at a local server.
var (
	amazonSignInURL = "https://www.amazon.com/ap/signin"
	amazonTokenURL  = "https://api.amazon.com/auth/token"
	eeroBaseURL     = eero.DefaultBaseURL
)

const (
	amazonReturnTo   = "https://www.amazon.com/ap/maplanding"
	amazonDeviceType = "A2W01JEFAJFTXI"
	amazonScope      = "device_auth_access"
	eeroAppUserAgent = "eero-ios/3.47.0"
	maxBody          = 1 << 20
)

// AmazonLogin is one Login with Amazon attempt.
type AmazonLogin struct {
	// AuthorizationURL is the Amazon sign-in page to open in a browser.
	AuthorizationURL string

	state    string
	verifier string
	clientID string
	http     *http.Client
}

// NewAmazonLogin starts an attempt. It makes no network call.
func NewAmazonLogin() (*AmazonLogin, error) {
	verifier, err := randomToken()
	if err != nil {
		return nil, err
	}
	state, err := randomToken()
	if err != nil {
		return nil, err
	}
	serial := make([]byte, 16)
	if _, err := rand.Read(serial); err != nil {
		return nil, err
	}
	clientID := hex.EncodeToString([]byte(strings.ToUpper(hex.EncodeToString(serial)) + "#" + amazonDeviceType))
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{
		"openid.assoc_handle":              {"amzn_eero_mobile_android_us"},
		"pageId":                           {"eero_mobile_accounts"},
		"language":                         {"en_US"},
		"openid.ns":                        {"http://specs.openid.net/auth/2.0"},
		"openid.mode":                      {"checkid_setup"},
		"openid.claimed_id":                {"http://specs.openid.net/auth/2.0/identifier_select"},
		"openid.identity":                  {"http://specs.openid.net/auth/2.0/identifier_select"},
		"openid.ns.pape":                   {"http://specs.openid.net/extensions/pape/1.0"},
		"openid.pape.max_auth_age":         {"0"},
		"openid.ns.oa2":                    {"http://www.amazon.com/ap/ext/oauth/2"},
		"openid.oa2.response_type":         {"code"},
		"openid.oa2.scope":                 {amazonScope},
		"openid.oa2.client_id":             {"device:" + clientID},
		"openid.oa2.code_challenge":        {challenge},
		"openid.oa2.code_challenge_method": {"S256"},
		"openid.return_to":                 {amazonReturnTo + "?state=" + state},
		"accountStatusPolicy":              {"P1"},
	}
	return &AmazonLogin{
		AuthorizationURL: amazonSignInURL + "?" + q.Encode(),
		state:            state,
		verifier:         verifier,
		clientID:         clientID,
		http:             newHTTPClient(),
	}, nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// IsReturnURL reports whether s looks like the address Amazon lands on after
// sign-in, so a caller can tell it apart from other clipboard text.
func IsReturnURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && u.Scheme == "https" && u.Host == "www.amazon.com" && u.Path == "/ap/maplanding"
}

// ExtractReturnURL finds Amazon's landing address inside s, which may carry other
// text around it, such as terminal bracketed-paste markers or quotes. It returns
// "" when there is none.
func ExtractReturnURL(s string) string {
	const prefix = amazonReturnTo + "?"
	i := strings.Index(s, prefix)
	if i < 0 {
		return ""
	}
	rest := s[i:]
	end := strings.IndexFunc(rest, func(r rune) bool {
		return r <= ' ' || r == 0x7f || r == '"' || r == '\'' || r == '<' || r == '>'
	})
	if end >= 0 {
		rest = rest[:end]
	}
	if !IsReturnURL(rest) {
		return ""
	}
	return rest
}

// authorizationCode checks the address Amazon landed on and returns its code.
func (a *AmazonLogin) authorizationCode(returnURL string) (string, error) {
	returnURL = strings.TrimSpace(returnURL)
	if len(returnURL) > 8192 {
		return "", errors.New("that address is too long to be Amazon's sign-in address")
	}
	u, err := url.Parse(returnURL)
	if err != nil || u.Scheme != "https" || u.Host != "www.amazon.com" || u.Path != "/ap/maplanding" || u.User != nil {
		return "", errors.New("that is not the address Amazon shows after sign-in (https://www.amazon.com/ap/maplanding?...)")
	}
	q := u.Query()
	for _, k := range []string{"error", "openid.error", "openid.oa2.error"} {
		if v := q.Get(k); v != "" {
			return "", fmt.Errorf("Amazon sign-in failed: %s", v)
		}
	}
	if q.Get("openid.mode") == "cancel" {
		return "", errors.New("Amazon sign-in was cancelled")
	}
	if states := q["state"]; len(states) != 1 || states[0] != a.state {
		return "", errors.New("that address is from a different sign-in attempt; start again")
	}
	if s := q.Get("openid.oa2.scope"); s != "" && s != amazonScope {
		return "", errors.New("Amazon granted an unexpected scope")
	}
	codes := q["openid.oa2.authorization_code"]
	if len(codes) != 1 || codes[0] == "" {
		return "", errors.New("the address has no authorization code; copy it right after Amazon sign-in finishes")
	}
	return codes[0], nil
}

// Complete takes the address Amazon landed on after sign-in and returns the eero
// user token to save.
func (a *AmazonLogin) Complete(ctx context.Context, returnURL string) (string, error) {
	code, err := a.authorizationCode(returnURL)
	if err != nil {
		return "", err
	}
	access, err := a.amazonAccessToken(ctx, code)
	if err != nil {
		return "", err
	}
	token, err := a.eeroSession(ctx, access)
	if err != nil {
		return "", err
	}
	// Check that the session works before it is saved.
	if err := checkSession(ctx, token); err != nil {
		if errors.Is(err, ErrNotLoggedIn) {
			return "", errors.New("eero did not accept the Amazon sign-in")
		}
		return "", fmt.Errorf("checking the new eero session: %w", err)
	}
	return token, nil
}

// checkSession reads the account with token. A variable so tests stay offline.
var checkSession = func(ctx context.Context, token string) error {
	c, err := New(token)
	if err != nil {
		return err
	}
	_, err = c.ListNetworks(ctx)
	return err
}

func (a *AmazonLogin) amazonAccessToken(ctx context.Context, code string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"app_name":             "EeroDesktop",
		"app_version":          "1.0.0",
		"source_token_type":    "authorization_code",
		"source_token":         code,
		"requested_token_type": "access_token",
		"code_verifier":        a.verifier,
		"code_algorithm":       "SHA-256",
		"client_id":            a.clientID,
		"client_domain":        "DeviceLegacy",
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, amazonTokenURL, strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-amzn-identity-auth-domain", "api.amazon.com")

	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("Amazon token exchange: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Error       string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" || !strings.EqualFold(out.TokenType, "bearer") {
		if out.Error != "" {
			return "", fmt.Errorf("Amazon token exchange failed: HTTP %d, %s", resp.StatusCode, out.Error)
		}
		return "", fmt.Errorf("Amazon token exchange failed: HTTP %d", resp.StatusCode)
	}
	return out.AccessToken, nil
}

func (a *AmazonLogin) eeroSession(ctx context.Context, accessToken string) (string, error) {
	form := url.Values{"auth_token": {accessToken}, "create_account": {"false"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, eeroBaseURL+"/login/amazon", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", eeroAppUserAgent)

	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("eero Amazon login: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Meta struct {
			Code  int    `json:"code"`
			Error string `json:"error"`
		} `json:"meta"`
		Data struct {
			UserToken string `json:"user_token"`
		} `json:"data"`
		UserToken string `json:"user_token"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || out.Meta.Code >= 400 {
		if out.Meta.Error == "error.login.unknown" {
			return "", errors.New("this Amazon account is not linked to an eero account; sign in with the Amazon account the eero app uses")
		}
		if out.Meta.Error != "" {
			return "", fmt.Errorf("eero Amazon login failed: HTTP %d, %s", resp.StatusCode, out.Meta.Error)
		}
		return "", fmt.Errorf("eero Amazon login failed: HTTP %d", resp.StatusCode)
	}

	token := ""
	for _, c := range resp.Cookies() {
		if c.Name == "s" && c.Value != "" {
			token = c.Value
		}
	}
	if token == "" {
		token = out.Data.UserToken
	}
	if token == "" {
		token = out.UserToken
	}
	if token == "" || len(token) > 8192 || strings.ContainsAny(token, " ;,\r\n\t") {
		return "", errors.New("eero Amazon login returned no usable session")
	}
	return token, nil
}
