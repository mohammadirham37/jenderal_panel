package paneldomain

import (
	"strings"
	"testing"
)

func TestRenderHTTPVhost(t *testing.T) {
	out := renderHTTPVhost("panel.example.com", "/var/lib/jenderal/acme-challenges", "http://127.0.0.1:8443", "2g")
	for _, want := range []string{
		"server_name panel.example.com",
		"proxy_pass http://127.0.0.1:8443",
		"/var/lib/jenderal/acme-challenges",
		"$jenderal_ws_panel_example_com",
		// Restores upload up to 2 GB through this vhost.
		"client_max_body_size 2g",
		"proxy_read_timeout 7200s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("http vhost missing %q", want)
		}
	}
}

func TestRenderTLSVhost(t *testing.T) {
	out := renderTLSVhost("panel.example.com", "http://127.0.0.1:8443", "/certs/panel.crt", "/certs/panel.key", "/webroot", "2g")
	for _, want := range []string{
		"listen 443 ssl",
		"listen 80",
		"server_name panel.example.com",
		"ssl_certificate /certs/panel.crt",
		"ssl_certificate_key /certs/panel.key",
		"proxy_pass http://127.0.0.1:8443",
		"/webroot",
		"$jenderal_ws_panel_example_com_wss",
		// Restores upload up to 2 GB through this vhost.
		"client_max_body_size 2g",
		"proxy_read_timeout 7200s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tls vhost missing %q", want)
		}
	}
	// The final vhost must keep the port-80 ACME listener so renewals do not
	// fall onto some other site's default server.
	if strings.Count(out, "server {") != 2 {
		t.Errorf("tls vhost must carry the :80 and :443 servers, got %d", strings.Count(out, "server {"))
	}
}

func TestRenderVhostsHTTPSUpstream(t *testing.T) {
	const upstream = "https://127.0.0.1:8443"
	httpOut := renderHTTPVhost("panel.example.com", "/webroot", upstream, "2g")
	if !strings.Contains(httpOut, "proxy_pass "+upstream) {
		t.Errorf("http vhost missing https upstream: %q", httpOut)
	}
	tlsOut := renderTLSVhost("panel.example.com", upstream, "/c.pem", "/k.pem", "/webroot", "2g")
	if !strings.Contains(tlsOut, "proxy_pass "+upstream) {
		t.Errorf("tls vhost missing https upstream: %q", tlsOut)
	}
	// The panel's self-signed certificate would fail nginx verification.
	for _, out := range []string{httpOut, tlsOut} {
		if !strings.Contains(out, "proxy_ssl_verify off") {
			t.Errorf("vhost missing proxy_ssl_verify off for https upstream: %q", out)
		}
	}
	// Plain-HTTP upstreams must not carry the verification bypass.
	if strings.Contains(renderHTTPVhost("panel.example.com", "/w", "http://127.0.0.1:8443", "2g"), "proxy_ssl_verify") {
		t.Error("http upstream must not set proxy_ssl_verify")
	}
}

func TestWSMapVarSeparatesSchemes(t *testing.T) {
	if wsMapVar("panel.example.com", false) == wsMapVar("panel.example.com", true) {
		t.Error("http and https map variables must differ")
	}
}

func TestPanelDomainRegex(t *testing.T) {
	valid := []string{"panel.example.com", "a.io", "my.panel.example.com"}
	invalid := []string{"", "-panel.example.com", "panel..example.com", "panel example.com"}
	for _, d := range valid {
		if !panelDomainRegex.MatchString(d) {
			t.Errorf("domain %q should be valid", d)
		}
	}
	for _, d := range invalid {
		if panelDomainRegex.MatchString(d) {
			t.Errorf("domain %q should be invalid", d)
		}
	}
}

// The vhost body size must follow the configured restore upload cap so nginx
// never rejects uploads the panel itself would accept.
func TestRenderVhostCarriesConfiguredBodySize(t *testing.T) {
	httpOut := renderHTTPVhost("panel.example.com", "/w", "http://127.0.0.1:8443", "4096m")
	if !strings.Contains(httpOut, "client_max_body_size 4096m;") {
		t.Errorf("http vhost missing configured body size: %s", httpOut)
	}
	tlsOut := renderTLSVhost("panel.example.com", "http://127.0.0.1:8443", "/c.pem", "/k.pem", "/w", "4096m")
	if n := strings.Count(tlsOut, "client_max_body_size 4096m;"); n != 2 {
		t.Errorf("tls vhost should carry the configured body size twice, got %d", n)
	}
}

func TestWSMapVarStaysShortForLongDomains(t *testing.T) {
	long := "panel.production.my-very-long-company-name.example.co.id"
	for _, tls := range []bool{false, true} {
		if v := wsMapVar(long, tls); len(v) > 48 {
			t.Errorf("variable %q is %d bytes, want <= 48", v, len(v))
		}
	}
	if got := wsMapVar("panel.example.com", false); got != "$jenderal_ws_panel_example_com" {
		t.Errorf("short domains keep their name, got %q", got)
	}
}
