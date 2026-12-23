package main

import (
	"net/url"
	"strings"
	"testing"
)

type capturedTunnelResponse struct {
	id          string
	status      int
	contentType string
	body        string
	setSession  bool
}

func captureTunnelResponses(t *testing.T) *[]capturedTunnelResponse {
	t.Helper()
	var got []capturedTunnelResponse
	orig := tunnelRespond
	tunnelRespond = func(requestID string, status int, contentType string, bodyBytes []byte, setSession bool) {
		got = append(got, capturedTunnelResponse{
			id:          requestID,
			status:      status,
			contentType: contentType,
			body:        string(bodyBytes),
			setSession:  setSession,
		})
	}
	t.Cleanup(func() { tunnelRespond = orig })
	return &got
}

func runTunnel(t *testing.T, path, cookie string) capturedTunnelResponse {
	t.Helper()
	got := captureTunnelResponses(t)
	handleTunnelRequest(TunnelRequest{ID: "req-test", Path: path, Cookie: cookie})
	if len(*got) != 1 {
		t.Fatalf("path %q: expected exactly 1 tunnel response, got %d", path, len(*got))
	}
	return (*got)[0]
}

func isLoginPage(body string) bool {
	return strings.Contains(body, "C2 OPERATOR AUTH")
}

func TestTunnelAuthMatrix(t *testing.T) {
	passToken := getPasscodeToken()
	relayToken := getRelayAgentToken()
	probePath := "/terminal/exec?cmd=echo+labrats-probe"

	cases := []struct {
		name       string
		path       string
		cookie     string
		wantAuthed bool
	}{
		{"no cookie at all", probePath, "", false},
		{"relay routing cookie c2_target_device is not a session", probePath, "c2_target_device=win-box-1", false},
		{"relay routing cookie labrats_route is not a session", probePath, "labrats_route=win-box-1", false},
		{"empty c2_auth_token value is not a session", probePath, "c2_auth_token=", false},
		{"legacy universal AUTH_OK_1337 token is rejected", probePath, "c2_auth_token=AUTH_OK_1337", false},
		{"wrong c2_session value", probePath, "c2_session=deadbeefdeadbeef", false},
		{"c2_session must match exactly, not as a prefix", probePath, "c2_session=" + passToken + "extra", false},
		{"valid c2_session cookie", probePath, "c2_session=" + passToken, true},
		{"valid relay-derived c2_auth_token", probePath, "c2_auth_token=" + relayToken, true},
		{"valid passcode key in query", probePath + "&key=" + url.QueryEscape(c2Passcode), "", true},
		{"valid passcode key among other cookies", probePath + "&key=" + url.QueryEscape(c2Passcode), "labrats_route=x; c2_auth_token=AUTH_OK_1337", true},
		{"wrong passcode key falls back to login page", probePath + "&key=not-the-passcode", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := runTunnel(t, tc.path, tc.cookie)
			if tc.wantAuthed {
				if isLoginPage(resp.body) {
					t.Fatalf("expected authenticated response, got login page")
				}
				if !resp.setSession {
					t.Fatalf("expected Set-Cookie on authenticated response")
				}
				if !strings.Contains(resp.body, "labrats-probe") {
					t.Fatalf("expected command output in body, got %q", resp.body)
				}
			} else {
				if !isLoginPage(resp.body) {
					t.Fatalf("expected login page, got %q", resp.body)
				}
				if resp.setSession {
					t.Fatalf("login page must not hand out a c2_session cookie")
				}
			}
		})
	}
}

func TestLoginPageNeverSetsSessionCookie(t *testing.T) {
	for _, cookie := range []string{"", "c2_target_device=win-box-1", "c2_auth_token=AUTH_OK_1337"} {
		resp := runTunnel(t, "/", cookie)
		if !isLoginPage(resp.body) || resp.setSession {
			t.Fatalf("cookie %q: expected login page without session cookie (auth=%v)", cookie, resp.setSession)
		}
	}
}

// Previously these paths skipped the login gate entirely (they were on a public allowlist),
// so unauthenticated requests could read/delete files or execute shell commands.
func TestDataRoutesRequireSession(t *testing.T) {
	paths := []string{
		"/terminal/exec?cmd=echo+labrats-probe",
		"/device/shell?cmd=echo+labrats-probe",
		"/shell?cmd=echo+labrats-probe",
		"/files/view?path=/etc/hosts",
		"/files/download?path=/etc/hosts",
		"/files/search?q=labrats",
		"/files/delete?path=/tmp/labrats-does-not-exist",
		"/ghost/frame",
		"/camera/frame",
		"/files",
		"/device/processes",
	}
	for _, path := range paths {
		resp := runTunnel(t, path, "")
		if !isLoginPage(resp.body) {
			t.Errorf("path %q: expected login page, got non-login body %q", path, resp.body)
		}
		if resp.setSession {
			t.Errorf("path %q: unauthenticated request must not receive a session cookie", path)
		}
	}
}

// /self-destruct and /restart-server used to run before the auth check. In the test process these
// calls would delete or re-exec the test binary, so a login page here also proves they did not run.
func TestSelfDestructAndRestartRequireSession(t *testing.T) {
	for _, path := range []string{"/self-destruct", "/restart-server"} {
		resp := runTunnel(t, path, "")
		if !isLoginPage(resp.body) || resp.setSession {
			t.Errorf("path %q: expected login page without session cookie (setSession=%v)", path, resp.setSession)
		}
	}
}

func TestPublicHeaderAssets(t *testing.T) {
	for _, path := range []string{"/c2/header_dashboard_v160.png", "/c2/header_mac.png", "/c2/header_windows.png", "/c2/header_linux.png", "/c2/apple_header.png"} {
		resp := runTunnel(t, path, "")
		if resp.contentType != "image/png" {
			t.Errorf("path %q: expected image/png, got %q", path, resp.contentType)
		}
		if isLoginPage(resp.body) {
			t.Errorf("path %q: header assets must stay public", path)
		}
		if resp.setSession {
			t.Errorf("path %q: static asset must not set a session cookie", path)
		}
	}
}

// Cross-language vector: the relay (Node), Android agent and desktop agent must derive the same token.
func TestRelayAgentTokenVector(t *testing.T) {
	orig := c2Passcode
	c2Passcode = "admin1337"
	defer func() { c2Passcode = orig }()

	const want = "da3858664e6ee3714b39b186daf396c1"
	if got := getRelayAgentToken(); got != want {
		t.Fatalf("getRelayAgentToken() = %q, want %q", got, want)
	}
	if !isTunnelAuthenticated("c2_auth_token="+want, "") {
		t.Fatalf("relay-derived c2_auth_token must authenticate")
	}
	if isTunnelAuthenticated("c2_auth_token=AUTH_OK_1337", "") {
		t.Fatalf("legacy universal token must not authenticate")
	}
}

func TestParseCookieHeader(t *testing.T) {
	header := "labrats_route=x; c2_session=abc123; other=1; c2_session=second"
	values := parseCookieHeader(header, "c2_session")
	if len(values) != 2 || values[0] != "abc123" || values[1] != "second" {
		t.Fatalf("unexpected parse result: %v", values)
	}
	if got := parseCookieHeader("", "c2_session"); len(got) != 0 {
		t.Fatalf("empty header should yield no values, got %v", got)
	}
	if got := parseCookieHeader("c2_session_prefix=abc", "c2_session"); len(got) != 0 {
		t.Fatalf("cookie names must match exactly, got %v", got)
	}
}
