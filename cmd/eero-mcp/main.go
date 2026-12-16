// Command eero-mcp is a local stdio MCP server for an eero mesh network.
//
//	eero-mcp login    prompt for email/phone and the code, save the token to Keychain
//	eero-mcp serve    run the MCP server over stdio (default)
//	eero-mcp logout   delete the saved token
//	eero-mcp exporter [--listen addr] [--network name] [--interval 5m]
//	                  serve Prometheus metrics, polling eero on the interval
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brennanMKE/eero-mcp/internal/auth"
	"github.com/brennanMKE/eero-mcp/internal/eeroapi"
	"github.com/brennanMKE/eero-mcp/internal/exporter"
	"github.com/brennanMKE/eero-mcp/internal/tools"
)

const version = "0.1.0"

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch cmd {
	case "serve":
		err = serve(ctx)
	case "login":
		err = login(ctx)
	case "logout":
		err = logout()
	case "exporter":
		err = runExporter(ctx, os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		// stderr only: in serve, stdout is the MCP transport.
		fmt.Fprintln(os.Stderr, "eero-mcp:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: eero-mcp [serve|login|logout|exporter]

  serve      run the MCP server over stdio (default)
  login      sign in to eero and save the session in Keychain
  logout     remove the saved session
  exporter   serve Prometheus metrics; eero-mcp exporter -h for flags`)
}

// serve registers the tools on an MCP server using the stdio transport. The token
// is read from Keychain on each call, so a later `eero-mcp login` takes effect
// without restarting the server.
func serve(ctx context.Context) error {
	s := mcp.NewServer(&mcp.Implementation{Name: "eero-mcp", Version: version}, nil)
	tools.Register(s, keychainClient())
	return s.Run(ctx, &mcp.StdioTransport{})
}

// runExporter polls eero and serves Prometheus metrics until ctx ends.
func runExporter(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("exporter", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:9877", "address to serve /metrics on; use :9877 to accept scrapes from other hosts")
	network := fs.String("network", "", "network name or URL (needed when the account has several)")
	interval := fs.Duration("interval", 5*time.Minute, "how often to poll eero (at least 1m)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *interval < time.Minute {
		return errors.New("exporter: --interval must be at least 1m, to go easy on eero's API")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	e := &exporter.Exporter{Client: keychainClient(), Network: *network, Interval: *interval, Log: log}

	srv := &http.Server{Addr: *listen, Handler: e, ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("exporter: %w", err)
	}
	go e.Run(ctx)
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	log.Info("eero exporter listening", "addr", ln.Addr().String(), "network", *network, "interval", interval.String())
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("exporter: %w", err)
	}
	return nil
}

// keychainClient returns a ClientFunc that reuses one client while the saved
// token stays the same.
func keychainClient() tools.ClientFunc {
	var (
		mu     sync.Mutex
		token  string
		client eeroapi.Client
	)
	return func(context.Context) (eeroapi.Client, error) {
		t, err := auth.Load()
		if errors.Is(err, auth.ErrNoToken) {
			return nil, eeroapi.ErrNotLoggedIn
		}
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		if client == nil || t != token {
			c, err := eeroapi.New(t)
			if err != nil {
				return nil, err
			}
			client, token = c, t
		}
		return client, nil
	}
}

// login runs the two-step Auth.Login / Auth.Verify flow on the terminal and saves
// the user token with internal/auth.
func login(ctx context.Context) error {
	in := bufio.NewReader(os.Stdin)

	id, err := prompt(in, "eero account email or phone number: ")
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("login: no email or phone number given")
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Minute)
	pending, err := eeroapi.StartLogin(reqCtx, id)
	cancel()
	if errors.Is(err, eeroapi.ErrAmazonLogin) {
		return amazonLogin(ctx, in)
	}
	if err != nil {
		return err
	}

	code, err := prompt(in, "Verification code eero sent you: ")
	if err != nil {
		return err
	}
	if code == "" {
		return errors.New("login: no code given")
	}

	reqCtx, cancel = context.WithTimeout(ctx, time.Minute)
	token, err := pending.Verify(reqCtx, code)
	cancel()
	if err != nil {
		return err
	}
	if err := auth.Save(token); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Logged in. The session is saved in Keychain (service eero-mcp).")
	return nil
}

// amazonLogin signs in with Amazon in the browser. The user copies the address
// Amazon lands on; it is read from the clipboard, since macOS cuts a typed
// terminal line at 1024 bytes and that address can be longer.
func amazonLogin(ctx context.Context, in *bufio.Reader) error {
	a, err := eeroapi.NewAmazonLogin()
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stderr, `
This eero account signs in with Amazon, so you sign in on Amazon's website instead
of getting a code from eero. Your Amazon password or passkey goes only to Amazon in
your browser; eero-mcp never sees it.

What will happen:

  1. Your browser opens Amazon's sign-in page. Sign in with the Amazon account
     you use in the eero app (password, passkey, or a sign-in you already have).

  2. Amazon then shows a page that says "Sorry, we couldn't find that page"
     (usually with a photo of a dog). That page is EXPECTED: it means sign-in worked.
     The eero app reads that page's address itself. A terminal program can't,
     so you copy it over.

  3. On that page, copy the full address from the address bar
     (press ⌘L, then ⌘C). It starts with
       https://www.amazon.com/ap/maplanding?
     It holds a one-time code that works once and expires soon.

  4. Come back to this window and press Return. The address is read from the
     clipboard (you can also paste it here).

`)
	if _, err := prompt(in, "Press Return to open Amazon sign-in in your browser: "); err != nil {
		return err
	}
	if err := exec.Command("open", a.AuthorizationURL).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "\nCould not open a browser. Open this address yourself:\n\n"+a.AuthorizationURL)
	}
	fmt.Fprint(os.Stderr, `
Waiting for you to sign in. When you see "Sorry, we couldn't find that page",
copy its address (⌘L, ⌘C) and come back here.
`)

	// Paste mode lifts the terminal's 1024-byte line limit while the address is read.
	restore := pasteMode()
	var returnURL string
	for returnURL == "" {
		line, err := prompt(in, "Press Return once the address is copied, or paste it (q to quit): ")
		if err != nil {
			restore()
			return err
		}
		if strings.EqualFold(line, "q") {
			restore()
			return errors.New("login: cancelled")
		}
		returnURL = eeroapi.ExtractReturnURL(line)
		if returnURL == "" {
			if clip, err := exec.Command("pbpaste").Output(); err == nil {
				returnURL = eeroapi.ExtractReturnURL(string(clip))
			}
		}
		if returnURL == "" {
			fmt.Fprint(os.Stderr, `
The clipboard does not hold the address yet. Copy it from the browser's address
bar on the "Sorry, we couldn't find that page" page: it must start with
https://www.amazon.com/ap/maplanding? (an amazon.com sign-in page address won't do).
If you closed that page, type q and run eero-mcp login again.
`)
		}
	}
	restore()

	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	token, err := a.Complete(reqCtx, returnURL)
	cancel()
	if err != nil {
		return fmt.Errorf("login: %w\nThe sign-in code works only once and expires quickly; run eero-mcp login to try again", err)
	}
	if err := auth.Save(token); err != nil {
		return err
	}
	// The address holds a one-time code that is now used up; clear it anyway.
	if clip, err := exec.Command("pbpaste").Output(); err == nil && eeroapi.IsReturnURL(string(clip)) {
		_ = exec.Command("pbcopy").Run()
	}
	fmt.Fprintln(os.Stderr, "Logged in with Amazon. The eero session is saved in Keychain (service eero-mcp).")
	return nil
}

// pasteMode turns off canonical line editing on the terminal, which caps a line
// at 1024 bytes on macOS, and returns a func that restores it.
func pasteMode() func() {
	stty := func(arg string) error {
		c := exec.Command("stty", arg)
		c.Stdin = os.Stdin
		return c.Run()
	}
	if err := stty("-icanon"); err != nil {
		return func() {}
	}
	return func() { _ = stty("icanon") }
}

func prompt(in *bufio.Reader, label string) (string, error) {
	fmt.Fprint(os.Stderr, label)
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("reading input: %w", err)
	}
	return strings.TrimSpace(line), nil
}

// logout deletes the saved token.
func logout() error {
	if err := auth.Delete(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Logged out. The saved session was removed from Keychain.")
	return nil
}
