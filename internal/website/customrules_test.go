package website

import (
	"context"
	"strings"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

var testRuleScope = customRuleScope{
	Home:          "/home/web_shop_example_com",
	Upstreams:     []string{"http://127.0.0.1:3005"},
	FastCGISocket: "/run/php/php8.3-fpm-shop.example.com.sock",
}

func TestCustomRulesAcceptTypicalSiteRules(t *testing.T) {
	src := `
# cache static files
location ~* \.(jpg|jpeg|png|webp|css|js)$ {
    expires 30d;
    add_header Cache-Control "public, max-age=2592000";
    access_log off;
}
location = /old-page { return 301 /new-page; }
rewrite ^/blog/(.*)$ /news/$1 permanent;
client_max_body_size 64m;
location /api/ {
    proxy_pass http://127.0.0.1:3005/api/;
    proxy_set_header Host $host;
    proxy_read_timeout 120s;
}
location /private/ {
    auth_basic "Restricted";
    auth_basic_user_file /home/web_shop_example_com/.htpasswd;
}
location /files/ { alias /home/web_shop_example_com/storage/files/; }
if ($request_method = TRACE) { return 405; }
location ~ \.php$ {
    include fastcgi_params;
    fastcgi_pass unix:/run/php/php8.3-fpm-shop.example.com.sock;
    fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
}
`
	out, err := NormalizeCustomRules(src, testRuleScope)
	if err != nil {
		t.Fatalf("NormalizeCustomRules: %v", err)
	}
	for _, want := range []string{
		`location ~* \.(jpg|jpeg|png|webp|css|js)$ {`,
		`add_header Cache-Control "public, max-age=2592000";`,
		`proxy_pass http://127.0.0.1:3005/api/;`,
		`auth_basic Restricted;`,
		`if ($request_method = TRACE) {`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("canonical output lacks %q:\n%s", want, out)
		}
	}
	// The canonical text must itself validate to the same text.
	again, err := NormalizeCustomRules(out, testRuleScope)
	if err != nil || again != out {
		t.Errorf("canonical output is not stable: err=%v\n%s\n---\n%s", err, out, again)
	}
}

// Every one of these would give a site owner root, another site's traffic
// or files, or access to internal services.
func TestCustomRulesRejectPrivilegeEscalation(t *testing.T) {
	cases := map[string]string{
		"write file as root":       `access_log /etc/cron.d/pwn;`,
		"error log as root":        `error_log /root/.ssh/authorized_keys;`,
		"include secret":           `include /etc/shadow;`,
		"include glob":             `include /etc/nginx/*.conf;`,
		"hijack domain":            `server_name other.example.com;`,
		"extra listen":             `listen 8080;`,
		"close server block":       "} server { listen 81; server_name x; location / { root /; } ",
		"unbalanced open":          `location / {`,
		"root outside home":        `root /home/web_other_example_com/public;`,
		"root traversal":           `root /home/web_shop_example_com/../web_other_example_com;`,
		"root variable":            `root $document_root/../../;`,
		"alias system":             `location /x/ { alias /etc/; }`,
		"htpasswd outside":         `auth_basic_user_file /etc/shadow;`,
		"proxy panel":              `location /p/ { proxy_pass https://127.0.0.1:8443; }`,
		"proxy other app":          `location /p/ { proxy_pass http://127.0.0.1:3006; }`,
		"proxy variable":           `location /p/ { proxy_pass http://127.0.0.1:3005$request_uri; }`,
		"proxy prefix trick":       `location /p/ { proxy_pass http://127.0.0.1:30050; }`,
		"fastcgi other pool":       `location ~ \.php$ { fastcgi_pass unix:/run/php/php8.3-fpm-other.example.com.sock; }`,
		"ssl key":                  `ssl_certificate_key /etc/shadow;`,
		"load module":              `load_module modules/evil.so;`,
		"lua":                      `content_by_lua_block { os.execute("id") }`,
		"perl":                     `perl_set $x 'sub { system("id") }';`,
		"uppercase name":           `ACCESS_LOG /tmp/x;`,
		"memory exhaustion":        `client_body_buffer_size 4g;`,
		"brace variable":           `return 200 ${host};`,
		"unknown block":            `upstream x { server 127.0.0.1:22; }`,
		"map block":                `map $a $b { default 1; }`,
		"quoted name":              `"access_log" /etc/x;`,
		"unterminated":             `add_header X "abc;`,
		"location without block":   `location /x;`,
		"nested escape":            "location / { }\n}",
		"access_log quoted path":   `access_log "/etc/x";`,
		"include allowed then bad": "include fastcgi_params;\ninclude /etc/passwd;",
	}
	for name, src := range cases {
		if out, err := NormalizeCustomRules(src, testRuleScope); err == nil {
			t.Errorf("%s: accepted, produced:\n%s", name, out)
		}
	}
}

func TestCustomRulesWithoutUpstreamOrPHP(t *testing.T) {
	scope := customRuleScope{Home: "/home/web_static_example_com"}
	if _, err := NormalizeCustomRules(`location /a/ { proxy_pass http://127.0.0.1:3005; }`, scope); err == nil {
		t.Error("proxy_pass must be refused for a site without an upstream")
	}
	if _, err := NormalizeCustomRules(`location ~ \.php$ { fastcgi_pass unix:/run/php/php8.3-fpm-x.sock; }`, scope); err == nil {
		t.Error("fastcgi_pass must be refused for a site without PHP")
	}
	if out, err := NormalizeCustomRules("   \n# only a comment\n", scope); err != nil || out != "" {
		t.Errorf("blank rules = %q, %v; want empty", out, err)
	}
}

func TestCustomRulesQuotingRoundTrips(t *testing.T) {
	src := `add_header X-Test "a;b \"quoted\" {c} #d";` + "\n" + `return 200 'it\'s ok';`
	out, err := NormalizeCustomRules(src, testRuleScope)
	if err != nil {
		t.Fatalf("NormalizeCustomRules: %v", err)
	}
	ds, err := parseCustomRules(out)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if ds[0].Args[1] != `a;b "quoted" {c} #d` || ds[1].Args[1] != "it's ok" {
		t.Errorf("values changed through the canonical form: %q / %q", ds[0].Args[1], ds[1].Args[1])
	}
}

func customRulesMock(calls *[]string, nginxExit int, vhostHasInclude bool) *executor.MockExecutor {
	return &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			line := strings.Join(append([]string{name}, args...), " ")
			*calls = append(*calls, line)
			switch {
			case name == "test":
				return &executor.Result{ExitCode: 1}, nil
			case name == "grep":
				if vhostHasInclude {
					return &executor.Result{ExitCode: 0}, nil
				}
				return &executor.Result{ExitCode: 1}, nil
			case name == "nginx" && len(args) == 1 && args[0] == "-t":
				return &executor.Result{ExitCode: nginxExit, Stderr: "emerg: duplicate location \"/\""}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
}

func TestSaveCustomRulesInstallsAndStoresCanonicalRules(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-custom", "custom.example.com", "static", "", "active")
	var calls []string
	svc := NewService(db, customRulesMock(&calls, 0, false), nil)

	view, err := svc.SaveCustomRules(context.Background(), "ws-custom", "location = /ping {return 200 'pong';}")
	if err != nil {
		t.Fatalf("SaveCustomRules: %v", err)
	}
	if !strings.Contains(view.Content, "return 200 pong;") {
		t.Errorf("stored content not canonical: %q", view.Content)
	}
	joined := strings.Join(calls, "\n")
	for _, want := range []string{
		"cp /", // snippet written through a panel-owned temp file
		CustomRulesPath("ws-custom"),
		"nginx -t",
		"systemctl reload nginx",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in calls:\n%s", want, joined)
		}
	}
	// The old vhost lacked the include, so it was re-rendered with it.
	if !strings.Contains(joined, "/etc/nginx/sites-available/custom.example.com") {
		t.Errorf("vhost without the include was not regenerated:\n%s", joined)
	}
	for _, c := range calls {
		if strings.Contains(c, "restart") {
			t.Errorf("saving custom rules must not restart services: %q", c)
		}
	}
}

func TestSaveCustomRulesRollsBackWhenNginxRejects(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-custom-bad", "custombad.example.com", "static", "", "active")
	var calls []string
	svc := NewService(db, customRulesMock(&calls, 1, true), nil)

	_, err := svc.SaveCustomRules(context.Background(), "ws-custom-bad", "location / { return 200; }")
	if err == nil || !strings.Contains(err.Error(), "duplicate location") {
		t.Fatalf("want nginx's reason, got %v", err)
	}
	if !hasCall(calls, "rm -f "+CustomRulesPath("ws-custom-bad")) {
		t.Errorf("rejected snippet not removed:\n%s", strings.Join(calls, "\n"))
	}
	if hasCall(calls, "systemctl reload nginx") {
		t.Error("nginx reloaded after a rejected config")
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM website_nginx_custom`).Scan(&n)
	if n != 0 {
		t.Error("rejected rules were stored")
	}
}

func TestSaveCustomRulesRejectsUnsafeRulesBeforeTouchingTheSystem(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-custom-evil", "evil.example.com", "static", "", "active")
	var calls []string
	svc := NewService(db, customRulesMock(&calls, 0, true), nil)
	if _, err := svc.SaveCustomRules(context.Background(), "ws-custom-evil", "access_log /etc/cron.d/x;"); err == nil {
		t.Fatal("unsafe rules accepted")
	}
	if len(calls) != 0 {
		t.Errorf("system touched for rejected rules: %v", calls)
	}
}

func TestVhostsIncludeCustomRules(t *testing.T) {
	data := VhostData{Domain: "inc.example.com", DocumentRoot: "/home/web_inc_example_com/public", LogDir: "/home/web_inc_example_com/logs",
		AppType: "static", CustomInclude: CustomRulesInclude("ws-inc")}
	httpConf, err := RenderVhost(data)
	if err != nil {
		t.Fatal(err)
	}
	tlsConf, err := RenderTLSVhost(TLSVhostData{VhostData: data, TLSDomain: "inc.example.com", CertificatePath: "/c", PrivateKeyPath: "/k"})
	if err != nil {
		t.Fatal(err)
	}
	want := "include " + CustomRulesInclude("ws-inc") + ";"
	if !strings.Contains(httpConf, want) || !strings.Contains(tlsConf, want) {
		t.Errorf("custom include missing:\nHTTP:\n%s\nTLS:\n%s", httpConf, tlsConf)
	}
}
