package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// fakeOpenAlgo serves /api/v1/ping and /api/v1/analyzer.
func fakeOpenAlgo(t *testing.T, analyzeMode bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/ping":
			_, _ = w.Write([]byte(`{"status":"success","data":{"broker":"broker1","message":"pong"}}`))
		case "/api/v1/analyzer":
			if analyzeMode {
				_, _ = w.Write([]byte(`{"status":"success","data":{"analyze_mode":true,"mode":"analyze","total_logs":7}}`))
			} else {
				_, _ = w.Write([]byte(`{"status":"success","data":{"analyze_mode":false,"mode":"live","total_logs":0}}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDoctor_AllOK(t *testing.T) {
	isolateConfig(t)
	isolateHome(t)
	captureColorOutput(t)
	srv := fakeOpenAlgo(t, true)
	t.Setenv("OPENALGO_API_KEY", "doctor-key")
	t.Setenv("OPENALGO_HOST", srv.URL)

	var buf bytes.Buffer
	if err := runDoctor(&buf, "", false); err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, buf.String())
	}
	out := buf.String()
	for _, want := range []string{
		"[ok]   ping: connected (broker: broker1)",
		"analyzer (sandbox) mode: on (7 orders logged)",
		"WebSocket: ws://127.0.0.1:8765",
		"All checks passed.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "doctor-key") {
		t.Error("doctor output leaks the API key")
	}
}

func TestDoctor_AnalyzerOff(t *testing.T) {
	isolateConfig(t)
	isolateHome(t)
	captureColorOutput(t)
	srv := fakeOpenAlgo(t, false)
	t.Setenv("OPENALGO_API_KEY", "k")
	t.Setenv("OPENALGO_HOST", srv.URL)

	var buf bytes.Buffer
	_ = runDoctor(&buf, "", false)
	if !strings.Contains(buf.String(), "analyzer (sandbox) mode: off") {
		t.Errorf("output:\n%s", buf.String())
	}
}

func TestDoctor_UnencryptedHost(t *testing.T) {
	isolateConfig(t)
	isolateHome(t)
	captureColorOutput(t)
	t.Setenv("OPENALGO_API_KEY", "k")
	srv := fakeOpenAlgo(t, true)
	proxyURL, _ := url.Parse(srv.URL)
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	// The public name is answered by the local server, so that no test leaves this computer.
	http.DefaultTransport = &http.Transport{Proxy: http.ProxyURL(proxyURL)}

	for host, want := range map[string]int{"http://algo.example.com": 1, srv.URL: 0} {
		t.Setenv("OPENALGO_HOST", host)
		var buf bytes.Buffer
		var err error
		text := stderrOf(t, func() { err = runDoctor(&buf, "", false) })
		if err != nil {
			t.Errorf("%s: the warning must not fail the checks: %v\n%s", host, err, buf.String())
		}
		if got := strings.Count(text, "is not encrypted"); got != want {
			t.Errorf("%s: warned %d times, want %d: %q", host, got, want, text)
		}
	}
}

func TestDoctor_NoCredentials(t *testing.T) {
	isolateConfig(t)
	isolateHome(t)
	captureColorOutput(t)

	var buf bytes.Buffer
	err := runDoctor(&buf, "", false)
	if err == nil {
		t.Fatal("expected failure without credentials")
	}
	if !strings.Contains(buf.String(), "[FAIL] no API key") {
		t.Errorf("output:\n%s", buf.String())
	}
}

// TestDoctor_PingRefused: the server answers a wrong key and an ended broker
// session with the same 403, so doctor asks a second endpoint that checks
// only the key.
func TestDoctor_PingRefused(t *testing.T) {
	const refused = `{"status":"error","message":"Invalid openalgo apikey"}`
	cases := []struct {
		name       string
		pingStatus int
		keyStatus  int
		keyBody    string
		want       string
		wantProbe  bool
	}{
		{"broker logged out", 403, 200, `{"status":"success","data":[]}`, "API key is valid, broker is not logged in", true},
		{"wrong key", 403, 403, refused, "API key is wrong", true},
		{"wrong key, 401", 401, 401, refused, "API key is wrong", true},
		{"older server without the endpoint", 403, 404, `{"status":"error","message":"Not found"}`, "Unknown cause", true},
		{"blocked before the key is checked", 403, 403, "Access Denied: Your IP has been banned", "Unknown cause", true},
		{"another ping failure", 400, 200, `{"status":"success","data":[]}`, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolateConfig(t)
			isolateHome(t)
			captureColorOutput(t)
			probed := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/ping" {
					w.WriteHeader(c.pingStatus)
					_, _ = w.Write([]byte(refused))
					return
				}
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/portfolio/benchmarks" || r.URL.Query().Get("apikey") != "doctor-key" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				probed = true
				w.WriteHeader(c.keyStatus)
				_, _ = w.Write([]byte(c.keyBody))
			}))
			t.Cleanup(srv.Close)
			t.Setenv("OPENALGO_API_KEY", "doctor-key")
			t.Setenv("OPENALGO_HOST", srv.URL)

			var buf bytes.Buffer
			if err := runDoctor(&buf, "", false); err == nil {
				t.Error("a refused ping should fail the check")
			}
			out := buf.String()
			if !strings.Contains(out, "[FAIL] ping: Invalid openalgo apikey") {
				t.Errorf("output:\n%s", out)
			}
			if !strings.Contains(out, c.want) || probed != c.wantProbe {
				t.Errorf("want %q (key checked: %v, want %v):\n%s", c.want, probed, c.wantProbe, out)
			}
			for _, other := range []string{"API key is valid", "API key is wrong", "Unknown cause"} {
				if strings.Contains(out, other) && !strings.HasPrefix(c.want, other) {
					t.Errorf("output should not say %q:\n%s", other, out)
				}
			}
			if strings.Contains(out, "doctor-key") {
				t.Error("doctor output leaks the API key")
			}
		})
	}
}

func TestDoctor_Skill(t *testing.T) {
	doctor := func(t *testing.T) string {
		t.Helper()
		captureColorOutput(t)
		srv := fakeOpenAlgo(t, true)
		t.Setenv("OPENALGO_API_KEY", "k")
		t.Setenv("OPENALGO_HOST", srv.URL)
		var buf bytes.Buffer
		if err := runDoctor(&buf, "", false); err != nil {
			t.Errorf("the skill state should never fail doctor: %v", err)
		}
		return buf.String()
	}

	t.Run("no agent", func(t *testing.T) {
		isolateConfig(t)
		isolateHome(t)
		if out := doctor(t); !strings.Contains(out, "  - no coding agent found") {
			t.Errorf("output:\n%s", out)
		}
	})
	t.Run("missing", func(t *testing.T) {
		isolateConfig(t)
		home := isolateHome(t)
		mustMkdir(t, filepath.Join(home, ".claude"))
		out := doctor(t)
		if !strings.Contains(out, "  - claude: missing, run `openalgo skill install`") || strings.Contains(out, "codex") {
			t.Errorf("output:\n%s", out)
		}
	})
	t.Run("current and modified", func(t *testing.T) {
		isolateConfig(t)
		home := isolateHome(t)
		mustRun(t, "skill", "install", "--agent", "all")
		mustWrite(t, sharedSkill(home), "edited")
		out := doctor(t)
		if !strings.Contains(out, "[ok]   claude: current") || !strings.Contains(out, "  - codex: modified") {
			t.Errorf("output:\n%s", out)
		}
	})
	t.Run("reported without credentials", func(t *testing.T) {
		isolateConfig(t)
		isolateHome(t)
		captureColorOutput(t)
		var buf bytes.Buffer
		_ = runDoctor(&buf, "", false)
		if !strings.Contains(buf.String(), "Agent skill:") {
			t.Errorf("output:\n%s", buf.String())
		}
	})
}

func TestAnalyzerDescription(t *testing.T) {
	if got := analyzerDescription([]byte(`{"data":{"analyze_mode":true,"total_logs":3}}`)); got != "analyzer (sandbox) mode: on (3 orders logged)" {
		t.Errorf("on = %q", got)
	}
	if got := analyzerDescription([]byte(`{"data":{"analyze_mode":false}}`)); !strings.HasPrefix(got, "analyzer (sandbox) mode: off") {
		t.Errorf("off = %q", got)
	}
}

func TestJoinMax(t *testing.T) {
	if got := joinMax([]string{"a", "b"}, 5); got != "[a b]" {
		t.Errorf("got %q", got)
	}
	if got := joinMax([]string{"a", "b", "c"}, 2); got != "[a b] (+1 more)" {
		t.Errorf("got %q", got)
	}
}
