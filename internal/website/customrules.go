package website

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// Custom nginx rules let a website's owner add directives to their own
// server blocks without admin rights. The vhost is loaded by the root nginx
// master, so arbitrary directives would hand out root (access_log/include
// to any path, server_name of another site, proxying internal services).
// Rules are therefore parsed, checked against an allowlist, and re-written
// in canonical form: nginx only ever sees text the panel produced itself.

// customRulesDir holds one root-owned snippet per website.
const customRulesDir = "/etc/nginx/jenderal/custom/sites"

// maxCustomRulesBytes caps the size of a site's custom rules.
const maxCustomRulesBytes = 32 << 10

// CustomRulesPath is the snippet file of a website.
func CustomRulesPath(websiteID string) string {
	return customRulesDir + "/" + websiteID + ".conf"
}

// CustomRulesInclude is the include argument the vhost templates render.
// The trailing glob makes nginx accept the include while the file is absent.
func CustomRulesInclude(websiteID string) string {
	return CustomRulesPath(websiteID) + "*"
}

// customRuleScope is what a site's rules may refer to.
type customRuleScope struct {
	// Home is the site's home directory; root/alias/auth files must stay
	// inside it.
	Home string
	// Upstreams are the proxy_pass targets of the site itself
	// (scheme://host:port), e.g. its app port.
	Upstreams []string
	// FastCGISocket is the site's own PHP-FPM socket ("" without PHP).
	FastCGISocket string
}

// customDirective is one parsed directive; Block is non-nil for block
// directives (location { ... }).
type customDirective struct {
	Name  string
	Args  []string
	Block []customDirective
	Line  int
}

// Directives allowed as plain statements (server, location and if context).
var customSimpleDirectives = map[string]bool{
	"return": true, "rewrite": true, "try_files": true, "add_header": true,
	"expires": true, "etag": true, "index": true, "autoindex": true,
	"autoindex_exact_size": true, "autoindex_localtime": true, "default_type": true,
	"client_max_body_size": true, "client_body_timeout": true,
	"keepalive_timeout": true, "send_timeout": true, "gzip": true, "gzip_types": true,
	"gzip_min_length": true, "gzip_comp_level": true, "gzip_vary": true, "gzip_proxied": true,
	"gzip_static": true, "charset": true, "allow": true, "deny": true, "satisfy": true,
	"error_page": true, "internal": true, "set": true, "break": true, "limit_rate": true,
	"limit_rate_after": true, "log_not_found": true, "access_log": true, "sendfile": true,
	"tcp_nopush": true, "if_modified_since": true, "add_trailer": true,
	"proxy_pass": true, "proxy_set_header": true, "proxy_hide_header": true,
	"proxy_pass_header": true, "proxy_read_timeout": true, "proxy_connect_timeout": true,
	"proxy_send_timeout": true, "proxy_buffering": true,
	"proxy_redirect": true, "proxy_http_version": true,
	"proxy_intercept_errors": true, "proxy_request_buffering": true,
	"fastcgi_pass": true, "fastcgi_param": true, "fastcgi_index": true,
	"fastcgi_read_timeout": true, "fastcgi_send_timeout": true,
	"fastcgi_split_path_info": true, "fastcgi_intercept_errors": true,
	"include": true, "root": true, "alias": true, "auth_basic": true, "auth_basic_user_file": true,
	"limit_req": true, "limit_conn": true,
}

// Block directives allowed; their bodies follow the same rules.
var customBlockDirectives = map[string]bool{"location": true, "if": true, "limit_except": true}

// Files an include may name (relative to /etc/nginx, shipped by nginx).
var customAllowedIncludes = map[string]bool{
	"fastcgi_params": true, "snippets/fastcgi-php.conf": true, "proxy_params": true,
	"fastcgi.conf": true, "mime.types": false,
}

// CustomRulesAllowedDirectives lists the allowlist for the UI.
func CustomRulesAllowedDirectives() []string {
	names := make([]string, 0, len(customSimpleDirectives)+len(customBlockDirectives))
	for name := range customSimpleDirectives {
		names = append(names, name)
	}
	for name := range customBlockDirectives {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// NormalizeCustomRules validates rules for a site and returns the canonical
// text to install. Empty input yields "".
func NormalizeCustomRules(content string, scope customRuleScope) (string, error) {
	if len(content) > maxCustomRulesBytes {
		return "", model.NewValidationError(fmt.Sprintf("custom rules are limited to %d KB", maxCustomRulesBytes>>10))
	}
	if strings.TrimSpace(content) == "" {
		return "", nil
	}
	directives, err := parseCustomRules(content)
	if err != nil {
		return "", model.NewValidationError(err.Error())
	}
	if err := checkCustomDirectives(directives, scope, 0); err != nil {
		return "", model.NewValidationError(err.Error())
	}
	if len(directives) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("# Managed by Jenderal Panel: custom rules of this website (validated)\n")
	writeCustomDirectives(&b, directives, 0)
	return b.String(), nil
}

// ─── Tokenizer / parser ───────────────────────────────────────────

type customToken struct {
	text   string
	quoted bool
	line   int
}

// tokenizeCustomRules splits nginx config text into words and the
// structural characters ; { }. It follows nginx: # starts a comment only at
// a token boundary, quotes group a word, backslash escapes the next byte.
func tokenizeCustomRules(src string) ([]customToken, error) {
	var tokens []customToken
	line := 1
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == ';' || c == '{' || c == '}':
			tokens = append(tokens, customToken{text: string(c), line: line})
			i++
		case c == '"' || c == '\'':
			quote := c
			start := line
			i++
			var w strings.Builder
			closed := false
			for i < len(src) {
				ch := src[i]
				if ch == '\\' && i+1 < len(src) {
					next := src[i+1]
					switch next {
					case quote, '\\':
						w.WriteByte(next)
					case 'n':
						w.WriteByte('\n')
					case 't':
						w.WriteByte('\t')
					case 'r':
						w.WriteByte('\r')
					default:
						w.WriteByte('\\')
						w.WriteByte(next)
					}
					i += 2
					continue
				}
				if ch == quote {
					closed = true
					i++
					break
				}
				if ch == '\n' {
					line++
				}
				w.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("line %d: unterminated quoted string", start)
			}
			if i < len(src) && !isCustomBoundary(src[i]) {
				return nil, fmt.Errorf("line %d: unexpected character after a quoted string", line)
			}
			tokens = append(tokens, customToken{text: w.String(), quoted: true, line: start})
		default:
			var w strings.Builder
			for i < len(src) && !isCustomBoundary(src[i]) {
				ch := src[i]
				if ch == '"' || ch == '\'' {
					return nil, fmt.Errorf("line %d: quotes must surround a whole value", line)
				}
				if ch == '\\' && i+1 < len(src) {
					w.WriteByte(ch)
					w.WriteByte(src[i+1])
					i += 2
					continue
				}
				if ch == '$' && i+1 < len(src) && src[i+1] == '{' {
					return nil, fmt.Errorf("line %d: write variables as $name, not ${name}", line)
				}
				w.WriteByte(ch)
				i++
			}
			tokens = append(tokens, customToken{text: w.String(), line: line})
		}
	}
	return tokens, nil
}

func isCustomBoundary(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';' || c == '{' || c == '}'
}

func parseCustomRules(src string) ([]customDirective, error) {
	tokens, err := tokenizeCustomRules(src)
	if err != nil {
		return nil, err
	}
	pos := 0
	directives, err := parseCustomBlock(tokens, &pos, 0)
	if err != nil {
		return nil, err
	}
	if pos != len(tokens) {
		return nil, fmt.Errorf("line %d: unexpected \"}\" (it would close the website's server block)", tokens[pos].line)
	}
	return directives, nil
}

func parseCustomBlock(tokens []customToken, pos *int, depth int) ([]customDirective, error) {
	if depth > 8 {
		return nil, fmt.Errorf("blocks are nested too deeply")
	}
	var out []customDirective
	for *pos < len(tokens) {
		t := tokens[*pos]
		if !t.quoted && t.text == "}" {
			if depth == 0 {
				return out, nil // reported by the caller
			}
			return out, nil
		}
		if !t.quoted && (t.text == ";" || t.text == "{") {
			return nil, fmt.Errorf("line %d: expected a directive name before %q", t.line, t.text)
		}
		if t.quoted {
			return nil, fmt.Errorf("line %d: a directive name cannot be quoted", t.line)
		}
		d := customDirective{Name: t.text, Line: t.line}
		*pos++
		for {
			if *pos >= len(tokens) {
				return nil, fmt.Errorf("line %d: %q is missing a \";\"", d.Line, d.Name)
			}
			a := tokens[*pos]
			if !a.quoted && a.text == ";" {
				*pos++
				break
			}
			if !a.quoted && a.text == "{" {
				*pos++
				body, err := parseCustomBlock(tokens, pos, depth+1)
				if err != nil {
					return nil, err
				}
				if *pos >= len(tokens) {
					return nil, fmt.Errorf("line %d: the block of %q is not closed with \"}\"", d.Line, d.Name)
				}
				*pos++ // consume "}"
				if body == nil {
					body = []customDirective{}
				}
				d.Block = body
				break
			}
			if !a.quoted && a.text == "}" {
				return nil, fmt.Errorf("line %d: %q is missing a \";\"", d.Line, d.Name)
			}
			d.Args = append(d.Args, a.text)
			*pos++
		}
		out = append(out, d)
	}
	if depth > 0 {
		return nil, fmt.Errorf("a block is not closed with \"}\"")
	}
	return out, nil
}

// ─── Policy ───────────────────────────────────────────────────────

func checkCustomDirectives(directives []customDirective, scope customRuleScope, depth int) error {
	for _, d := range directives {
		name := strings.ToLower(d.Name)
		if d.Name != name {
			return fmt.Errorf("line %d: write directive names in lowercase (%s)", d.Line, d.Name)
		}
		for _, r := range name {
			if !(unicode.IsLower(r) || unicode.IsDigit(r) || r == '_') {
				return fmt.Errorf("line %d: invalid directive name %q", d.Line, d.Name)
			}
		}
		for _, a := range d.Args {
			if strings.ContainsRune(a, 0) {
				return fmt.Errorf("line %d: invalid character in %s", d.Line, name)
			}
		}
		if d.Block != nil {
			if !customBlockDirectives[name] {
				return fmt.Errorf("line %d: the block directive %q is not allowed in custom rules", d.Line, name)
			}
			if len(d.Args) == 0 {
				return fmt.Errorf("line %d: %s needs an argument", d.Line, name)
			}
			if err := checkCustomDirectives(d.Block, scope, depth+1); err != nil {
				return err
			}
			continue
		}
		if customBlockDirectives[name] {
			return fmt.Errorf("line %d: %s needs a { ... } block", d.Line, name)
		}
		if !customSimpleDirectives[name] {
			return fmt.Errorf("line %d: the directive %q is not allowed in custom rules (ask an administrator to add it to the vhost)", d.Line, name)
		}
		if err := checkCustomArgs(d, name, scope); err != nil {
			return err
		}
	}
	return nil
}

func checkCustomArgs(d customDirective, name string, scope customRuleScope) error {
	fail := func(msg string) error { return fmt.Errorf("line %d: %s %s", d.Line, name, msg) }
	switch name {
	case "access_log":
		if len(d.Args) != 1 || d.Args[0] != "off" {
			return fail("only accepts \"off\" (the site already logs to its own logs folder)")
		}
	case "include":
		if len(d.Args) != 1 || !customAllowedIncludes[d.Args[0]] {
			return fail("may only include fastcgi_params, fastcgi.conf, proxy_params or snippets/fastcgi-php.conf")
		}
	case "root", "alias", "auth_basic_user_file":
		if len(d.Args) != 1 {
			return fail("takes exactly one path")
		}
		if !pathInside(d.Args[0], scope.Home) {
			return fail("must point inside " + scope.Home)
		}
	case "proxy_pass":
		if len(d.Args) != 1 || !upstreamAllowed(d.Args[0], scope.Upstreams) {
			allowed := "none (this website has no app upstream)"
			if len(scope.Upstreams) > 0 {
				allowed = strings.Join(scope.Upstreams, ", ")
			}
			return fail("may only target this website's own upstream: " + allowed)
		}
	case "fastcgi_pass":
		if scope.FastCGISocket == "" || len(d.Args) != 1 || d.Args[0] != "unix:"+scope.FastCGISocket {
			if scope.FastCGISocket == "" {
				return fail("is not available: this website has no PHP-FPM pool")
			}
			return fail("may only target this website's PHP-FPM socket: unix:" + scope.FastCGISocket)
		}
	}
	return nil
}

// pathInside reports whether p is an absolute, variable-free path within
// home after cleaning.
func pathInside(p, home string) bool {
	if home == "" || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "$\\") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return false
		}
	}
	clean := path.Clean(p)
	home = path.Clean(home)
	return clean == home || strings.HasPrefix(clean, home+"/")
}

// upstreamAllowed accepts one of the site's upstreams, optionally followed
// by a URI path; variables are refused so the target cannot be steered.
func upstreamAllowed(target string, upstreams []string) bool {
	if strings.ContainsAny(target, "$\\") {
		return false
	}
	for _, u := range upstreams {
		if target == u || strings.HasPrefix(target, u+"/") {
			return true
		}
	}
	return false
}

// ─── Canonical writer ─────────────────────────────────────────────

func writeCustomDirectives(b *strings.Builder, directives []customDirective, depth int) {
	indent := strings.Repeat("    ", depth+1)
	for _, d := range directives {
		b.WriteString(indent)
		b.WriteString(d.Name)
		for _, a := range d.Args {
			b.WriteByte(' ')
			b.WriteString(quoteCustomArg(a))
		}
		if d.Block != nil {
			b.WriteString(" {\n")
			writeCustomDirectives(b, d.Block, depth+1)
			b.WriteString(indent)
			b.WriteString("}\n")
			continue
		}
		b.WriteString(";\n")
	}
}

// quoteCustomArg emits an argument so nginx reads back exactly the parsed
// value: bare when it has no structural characters, double-quoted otherwise.
func quoteCustomArg(a string) string {
	// Bare values keep their backslashes exactly as the user wrote them
	// (regex escapes such as \.php$); nginx reads them back the same way.
	if a != "" && !strings.ContainsAny(a, " \t\r\n;{}#\"'") {
		return a
	}
	// Otherwise double-quote, escaping only " and \ as nginx expects.
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(a); i++ {
		if a[i] == '"' || a[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(a[i])
	}
	b.WriteByte('"')
	return b.String()
}
