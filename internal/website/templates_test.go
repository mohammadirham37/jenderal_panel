package website

import (
	"strings"
	"testing"
)

func TestRenderHTTPAndTLSProfiles(t *testing.T) {
	tests := []struct {
		profile string
		root    string
		want    []string
		notWant []string
	}{
		{"static", "/home/web_site/public", []string{"index index.html index.htm;", "try_files $uri $uri/ =404;"}, []string{"fastcgi_pass"}},
		{"php", "/home/web_site/public", []string{"index index.php index.html index.htm;", "include fastcgi_params;", "fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;"}, nil},
		{"codeigniter3", "/home/web_site/public", []string{"try_files $uri $uri/ /index.php?$query_string;", "error_page 404 /index.php;"}, nil},
		{"codeigniter4", "/home/web_site/app/public", []string{"root /home/web_site/app/public;", "try_files $uri $uri/ /index.php?$query_string;"}, nil},
		{"laravel", "/home/web_site/app/public", []string{"root /home/web_site/app/public;", "location ~ ^/index\\.php(/|$)", "fastcgi_param SCRIPT_FILENAME $realpath_root$fastcgi_script_name;", "add_header X-Content-Type-Options nosniff always;", "location ~ /\\.(?!well-known).*"}, []string{"location ~ \\.php$"}},
	}

	for _, tt := range tests {
		t.Run(tt.profile, func(t *testing.T) {
			base := VhostData{Domain: "example.com", DocumentRoot: tt.root, LogDir: "/home/web_site/logs", PHPVersion: "8.3", AppType: "php", Profile: tt.profile}
			httpOutput, err := RenderVhost(base)
			if err != nil {
				t.Fatal(err)
			}
			tlsOutput, err := RenderTLSVhost(TLSVhostData{VhostData: base, TLSDomain: "example.com", CertificatePath: "/cert.pem", PrivateKeyPath: "/key.pem"})
			if err != nil {
				t.Fatal(err)
			}
			for _, output := range []string{httpOutput, tlsOutput} {
				for _, want := range tt.want {
					if !strings.Contains(output, want) {
						t.Errorf("%s output missing %q:\n%s", tt.profile, want, output)
					}
				}
				for _, notWant := range tt.notWant {
					if strings.Contains(output, notWant) {
						t.Errorf("%s output unexpectedly contains %q:\n%s", tt.profile, notWant, output)
					}
				}
			}
		})
	}
}

func TestGeneratedWebsiteIncludesOpaqueSecuritySnippet(t *testing.T) {
	base := VhostData{Domain: "example.com", DocumentRoot: "/home/web_site/public", LogDir: "/home/web_site/logs", AppType: "static", SecurityInclude: "/etc/nginx/jenderal/security/sites/01SITE.conf"}
	httpOutput, err := RenderVhost(base)
	if err != nil {
		t.Fatal(err)
	}
	tlsOutput, err := RenderTLSVhost(TLSVhostData{VhostData: base, TLSDomain: "example.com", CertificatePath: "/cert.pem", PrivateKeyPath: "/key.pem"})
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{httpOutput, tlsOutput} {
		if !strings.Contains(output, "include /etc/nginx/jenderal/security/sites/01SITE.conf;") {
			t.Fatalf("security include missing:\n%s", output)
		}
	}
}

func TestRenderVhost_PHP(t *testing.T) {
	data := VhostData{
		Domain:       "example.com",
		Aliases:      "www.example.com",
		DocumentRoot: "/home/web_example_com/public",
		LogDir:       "/home/web_example_com/logs",
		PHPVersion:   "8.2",
		AppType:      "php",
	}

	output, err := RenderVhost(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	checks := []struct {
		name     string
		contains string
	}{
		{"server_name", "server_name example.com www.example.com;"},
		{"fastcgi_pass", "fastcgi_pass unix:/run/php/php8.2-fpm-example.com.sock;"},
		{"document_root", "root /home/web_example_com/public;"},
		{"deny_dotfiles", "deny all;"},
		{"try_files_php", "try_files $uri $uri/ /index.php?$query_string;"},
	}

	for _, tc := range checks {
		if !strings.Contains(output, tc.contains) {
			t.Errorf("%s: expected output to contain %q, got:\n%s", tc.name, tc.contains, output)
		}
	}
}

func TestRenderVhost_PHPUsesPackagedFastCGIParams(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:       "example.com",
		DocumentRoot: "/home/web_example_com/public",
		LogDir:       "/home/web_example_com/logs",
		PHPVersion:   "8.3",
		AppType:      "php",
	})
	if err != nil {
		t.Fatalf("RenderVhost() error = %v", err)
	}

	if !strings.Contains(output, "include fastcgi_params;") {
		t.Fatalf("PHP vhost does not include the packaged FastCGI params file:\n%s", output)
	}
	if strings.Contains(output, "snippets/fastcgi-params.conf") {
		t.Errorf("PHP vhost still includes the unavailable FastCGI params snippet:\n%s", output)
	}
	if !strings.Contains(output, "fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;") {
		t.Errorf("PHP vhost does not set SCRIPT_FILENAME explicitly:\n%s", output)
	}
}

func TestRenderVhostUsesDedicatedACMEChallengeRoot(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:            "example.com",
		DocumentRoot:      "/home/web_example/public",
		ACMEChallengeRoot: "/var/lib/jenderal/acme-challenges",
		LogDir:            "/home/web_example/logs",
		AppType:           "static",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "location ^~ /.well-known/acme-challenge/ {\n        root /var/lib/jenderal/acme-challenges;") {
		t.Fatalf("ACME location does not use the dedicated challenge root:\n%s", output)
	}
}

func TestRenderVhost_OmitsIPv6WhenUnavailable(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:       "example.com",
		DocumentRoot: "/srv/example",
		LogDir:       "/var/log/example",
		AppType:      "static",
		IPv6:         false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "listen [::]:80;") {
		t.Fatalf("unexpected IPv6 listener:\n%s", output)
	}
}

func TestRenderVhost_IncludesIPv6WhenAvailable(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:       "example.com",
		DocumentRoot: "/srv/example",
		LogDir:       "/var/log/example",
		AppType:      "static",
		IPv6:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "listen [::]:80;") {
		t.Fatalf("missing IPv6 listener:\n%s", output)
	}
}

func TestRenderTLSVhost_RoutesAliasThroughPrimaryPHPPool(t *testing.T) {
	output, err := RenderTLSVhost(TLSVhostData{
		VhostData: VhostData{
			Domain:       "example.com",
			DocumentRoot: "/srv/example",
			LogDir:       "/var/log/example",
			PHPVersion:   "8.3",
			AppType:      "php",
			IPv6:         false,
		},
		TLSDomain:       "www.example.com",
		CertificatePath: "/etc/jenderal/ssl/www.example.com/cert.pem",
		PrivateKeyPath:  "/etc/jenderal/ssl/www.example.com/key.pem",
	})
	if err != nil {
		t.Fatal(err)
	}
	checks := []string{
		"listen 443 ssl;",
		"server_name www.example.com;",
		"php8.3-fpm-example.com.sock",
	}
	for _, check := range checks {
		if !strings.Contains(output, check) {
			t.Errorf("missing %q:\n%s", check, output)
		}
	}
	if strings.Contains(output, "listen [::]:443") {
		t.Fatalf("unexpected IPv6 listener:\n%s", output)
	}
}

func TestRenderVhost_SeparatesHTTPSRedirectDomains(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:          "example.com",
		Aliases:         "www.example.com api.example.com",
		DocumentRoot:    "/srv/example",
		LogDir:          "/var/log/example",
		AppType:         "static",
		RedirectDomains: []string{"www.example.com"},
		ForceHTTPS:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	checks := []string{
		"server_name example.com api.example.com;",
		"server_name www.example.com;",
		"location ^~ /.well-known/acme-challenge/",
		"return 301 https://$host$request_uri;",
	}
	for _, check := range checks {
		if !strings.Contains(output, check) {
			t.Errorf("missing %q:\n%s", check, output)
		}
	}
}

// With ForceHTTPS off, a certified domain keeps serving plain HTTP: the
// application vhost must keep the domain and drop the redirect server.
func TestRenderVhost_ForceHTTPSOffServesHTTP(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:          "example.com",
		Aliases:         "www.example.com api.example.com",
		DocumentRoot:    "/srv/example",
		LogDir:          "/var/log/example",
		AppType:         "static",
		RedirectDomains: []string{"www.example.com"},
		ForceHTTPS:      false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "return 301 https://") {
		t.Errorf("force-https-off vhost must not redirect:\n%s", output)
	}
	checks := []string{
		"server_name example.com www.example.com api.example.com;",
		"location ^~ /.well-known/acme-challenge/",
	}
	for _, check := range checks {
		if !strings.Contains(output, check) {
			t.Errorf("missing %q:\n%s", check, output)
		}
	}
}

func TestRenderVhost_Static(t *testing.T) {
	data := VhostData{
		Domain:       "static.example.com",
		DocumentRoot: "/home/web_static_example_com/public",
		LogDir:       "/home/web_static_example_com/logs",
		AppType:      "static",
	}

	output, err := RenderVhost(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if strings.Contains(output, "fastcgi") {
		t.Errorf("static vhost should not contain fastcgi block, got:\n%s", output)
	}

	if !strings.Contains(output, "try_files $uri $uri/ =404;") {
		t.Errorf("expected static try_files directive, got:\n%s", output)
	}

	if !strings.Contains(output, "server_name static.example.com;") {
		t.Errorf("expected server_name, got:\n%s", output)
	}
}

func TestRenderPool(t *testing.T) {
	data := PoolData{
		Domain:     "example.com",
		WebUser:    "web_example_com",
		PHPVersion: "8.2",
		HomeDir:    "/home/web_example_com",
		LogDir:     "/home/web_example_com/logs",
	}

	output, err := RenderPool(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	checks := []struct {
		name     string
		contains string
	}{
		{"pool_name", "[example.com]"},
		{"user", "user = web_example_com"},
		{"socket", "listen = /run/php/php8.2-fpm-example.com.sock"},
		{"open_basedir", "php_admin_value[open_basedir] = /home/web_example_com:/tmp:/usr/share/php"},
		{"session_save_path", "php_admin_value[session.save_path] = /home/web_example_com/tmp"},
		{"pm_dynamic", "pm = dynamic"},
		{"max_children", "pm.max_children = 5"},
	}

	for _, tc := range checks {
		if !strings.Contains(output, tc.contains) {
			t.Errorf("%s: expected output to contain %q, got:\n%s", tc.name, tc.contains, output)
		}
	}
}

func TestDomainToUser(t *testing.T) {
	tests := []struct {
		domain   string
		expected string
	}{
		{"example.com", "web_example_com"},
		{"sub.my-site.com", "web_sub_my_site_com"},
		{"test.org", "web_test_org"},
		{"my-app.dev", "web_my_app_dev"},
		{"a.b.c.d.com", "web_a_b_c_d_com"},
	}

	for _, tc := range tests {
		got := DomainToUser(tc.domain)
		if got != tc.expected {
			t.Errorf("DomainToUser(%q) = %q, want %q", tc.domain, got, tc.expected)
		}
	}
}

func TestDomainToUserCapsLongDomainsAtUseraddLimit(t *testing.T) {
	longDomains := []string{
		"backend.absen.jenderalcorp.com",
		"backend.absensi.jenderalcorp.com",
		"backend.absen.jenderalcorp.com.extra.sub.and.more.example.com",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.com",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaab.com",
	}

	seen := make(map[string]string, len(longDomains))
	for _, domain := range longDomains {
		got := DomainToUser(domain)
		if len(got) > 32 {
			t.Errorf("DomainToUser(%q) = %q is longer than 32 characters", domain, got)
		}
		if !webUserRegex.MatchString(got) {
			t.Errorf("DomainToUser(%q) = %q does not match webUserRegex", domain, got)
		}
		if !strings.HasPrefix(got, "web_") {
			t.Errorf("DomainToUser(%q) = %q lost the web_ prefix", domain, got)
		}
		if previous, clash := seen[got]; clash {
			t.Errorf("DomainToUser collision: %q and %q both map to %q", previous, domain, got)
		}
		seen[got] = domain

		if again := DomainToUser(domain); again != got {
			t.Errorf("DomainToUser(%q) is not deterministic: %q vs %q", domain, got, again)
		}
	}

	if got := DomainToUser("backend.absen.jenderalcorp.com"); got == "web_backend_absen_jenderalcorp_com" {
		t.Errorf("long domain kept its too-long user name %q", got)
	}
}

func TestRenderSuspendedVhost(t *testing.T) {
	content, err := RenderSuspendedVhost(SuspendedVhostData{
		Domain:      "example.com",
		Aliases:     "www.example.com",
		CertDomains: []string{"example.com"},
		IPv6:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"server_name example.com www.example.com;",
		"listen 443 ssl;",
		"listen [::]:443 ssl;",
		"server_name example.com;",
		"ssl_certificate /etc/jenderal/ssl/example.com/cert.pem;",
		"ssl_certificate_key /etc/jenderal/ssl/example.com/key.pem;",
		"return 503;",
		"root /var/www/jenderal-suspend;",
		"error_page 503 /suspended.html;",
		"acme-challenge",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("rendered vhost missing %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "fastcgi_pass") {
		t.Error("suspended vhost must not serve PHP")
	}
}

func TestRenderVhost_ReverseProxy(t *testing.T) {
	data := VhostData{
		Domain:       "app.example.com",
		DocumentRoot: "/home/web_app_example_com/public",
		LogDir:       "/home/web_app_example_com/logs",
		AppType:      "reverse-proxy",
		Profile:      "reverse-proxy",
		ProxyScheme:  "http",
		ProxyHost:    "127.0.0.1",
		ProxyPort:    3000,
	}

	output, err := RenderVhost(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	checks := []struct {
		name     string
		contains string
	}{
		{"proxy_pass", "proxy_pass http://127.0.0.1:3000;"},
		{"websocket_map", "map $http_upgrade $jenderal_app_app_example_com_ws"},
		{"forwarded_host", "proxy_set_header Host $host;"},
		{"forwarded_proto", "proxy_set_header X-Forwarded-Proto $scheme;"},
		{"upgrade_header", "proxy_set_header Upgrade $http_upgrade;"},
	}
	for _, tc := range checks {
		if !strings.Contains(output, tc.contains) {
			t.Errorf("%s: expected output to contain %q, got:\n%s", tc.name, tc.contains, output)
		}
	}
	if strings.Contains(output, "try_files $uri $uri/ @app;") {
		t.Errorf("reverse proxy must not keep the static try_files fallback:\n%s", output)
	}
	if strings.Contains(output, "fastcgi_pass") {
		t.Errorf("reverse proxy must not render a PHP pool:\n%s", output)
	}
}

func TestRenderVhost_ReverseProxyIPv6Target(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:       "app.example.com",
		DocumentRoot: "/home/web_app_example_com/public",
		LogDir:       "/home/web_app_example_com/logs",
		AppType:      "reverse-proxy",
		Profile:      "reverse-proxy",
		ProxyScheme:  "http",
		ProxyHost:    "::1",
		ProxyPort:    3000,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(output, "proxy_pass http://[::1]:3000;") {
		t.Errorf("expected bracketed IPv6 upstream, got:\n%s", output)
	}
}

func TestRenderVhost_ReverseProxyWithoutUpstreamFallsBackToStatic(t *testing.T) {
	output, err := RenderVhost(VhostData{
		Domain:       "app.example.com",
		DocumentRoot: "/home/web_app_example_com/public",
		LogDir:       "/home/web_app_example_com/logs",
		AppType:      "reverse-proxy",
		Profile:      "reverse-proxy",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(output, "proxy_pass") {
		t.Errorf("missing upstream must not render proxy_pass:\n%s", output)
	}
	if !strings.Contains(output, "root /home/web_app_example_com/public;") {
		t.Errorf("fallback should serve the placeholder docroot, got:\n%s", output)
	}
}

func TestRenderTLSVhostHSTSIsOptIn(t *testing.T) {
	base := VhostData{Domain: "example.com", DocumentRoot: "/home/web_site/public", LogDir: "/home/web_site/logs", AppType: "static"}
	off, err := RenderTLSVhost(TLSVhostData{VhostData: base, TLSDomain: "example.com", CertificatePath: "/c", PrivateKeyPath: "/k"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(off, "Strict-Transport-Security") {
		t.Fatalf("HSTS sent without opting in:\n%s", off)
	}
	on, err := RenderTLSVhost(TLSVhostData{VhostData: base, TLSDomain: "example.com", CertificatePath: "/c", PrivateKeyPath: "/k", HSTS: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(on, `add_header Strict-Transport-Security "max-age=31536000" always;`) {
		t.Fatalf("HSTS header missing:\n%s", on)
	}
	// The HTTP vhost never carries HSTS (browsers ignore it over HTTP).
	if http, _ := RenderVhost(base); strings.Contains(http, "Strict-Transport-Security") {
		t.Fatal("HSTS in the HTTP vhost")
	}
}

// A long domain must not produce a map variable nginx cannot fit in
// variables_hash (default bucket 64 bytes: "could not build variables_hash").
func TestWebsocketMapVarStaysShortForLongDomains(t *testing.T) {
	long := "api-gateway-service.production.my-very-long-company-name.example.co.id"
	other := "api-gateway-service.production.another-company.example.co.id"
	for _, tls := range []bool{false, true} {
		name := "jenderal_app_" + websocketMapSuffix(long, tls)
		if len(name) > 48 {
			t.Errorf("variable %q is %d bytes, want <= 48", name, len(name))
		}
		if websocketMapSuffix(long, tls) == websocketMapSuffix(other, tls) {
			t.Error("distinct long domains must get distinct variables")
		}
	}
	if websocketMapSuffix(long, false) == websocketMapSuffix(long, true) {
		t.Error("http and https variables must differ")
	}
	if got := websocketMapSuffix("app.example.com", false); got != "app_example_com_ws" {
		t.Errorf("short domains keep their readable name, got %q", got)
	}
}
