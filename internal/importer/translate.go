package importer

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpcatalog"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// SecretRef is a secret an imported server needs and where its value comes from.
type SecretRef struct {
	Name    string
	Source  spec.SecretSource
	Literal bool // the source held the value itself: a keychain stub, the report says where to put it
	Origin  Origin
}

// Translated is one server in the harness model.
type Translated struct {
	Name        string
	MCP         spec.MCP
	Secrets     []SecretRef
	Origin      Origin
	Caveats     []string
	Skipped     string // non-empty: not transferable, and why
	MergeKey    string // npm:<name>, pypi:<name>, url:<url>, else name:<name>
	WantVersion bool   // a package with no version: PinVersions fills it in
}

var (
	envRef     = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)(:-[^}]*)?\}$`)
	envRefIn   = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-[^}]*)?\}`)
	tokenShape = regexp.MustCompile(`^[A-Za-z0-9_\-.+/=]{24,}$`)
	// pathKey is a long opaque path segment: remote MCP URLs like /mcp/<key>/sse carry the key in the path.
	pathKey = regexp.MustCompile(`^[A-Za-z0-9_-]{20,}$`)
	// userinfoURL is a URL with a password: scheme://user:pass@host
	userinfoURL = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^/\s@:]*:[^/\s@]+@`)
	// secretNameRe widens the policy's env name rule for import (PASS, PWD, AUTH, CREDENTIAL).
	secretNameRe = regexp.MustCompile(`(?i)(TOKEN|KEY|SECRET|PASS|PWD|AUTH|CREDENTIAL)`)
)

func secretKeyName(n string) bool { return policy.SecretEnvName(n) || secretNameRe.MatchString(n) }

// hasSecret reports whether free text (a command, a permission) holds something that looks like a credential.
func hasSecret(s string) bool {
	if policy.SecretLiteral(s) || userinfoURL.MatchString(s) {
		return true
	}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" \t'\"()=,;", r) }) {
		if looksSecret(f) {
			return true
		}
	}
	return false
}

// looksSecret: a known token format, or a long opaque string mixing letters and digits.
func looksSecret(v string) bool {
	if policy.SecretLiteral(v) || userinfoURL.MatchString(v) {
		return true
	}
	return tokenShape.MatchString(v) && strings.ContainsAny(v, "0123456789") && strings.IndexFunc(v, func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	}) >= 0 && !strings.Contains(v, "/")
}

// SecretName makes an environment-safe secret name.
func SecretName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	n := b.String()
	if n == "" || n[0] >= '0' && n[0] <= '9' {
		n = "S_" + n
	}
	return n
}

type translator struct {
	t       Translated
	pkgName string // package name without version, for the catalog
}

func (x *translator) caveat(format string, a ...any) {
	x.t.Caveats = append(x.t.Caveats, fmt.Sprintf(format, a...))
}

func (x *translator) secret(name string, src spec.SecretSource, literal bool) {
	if !slices.Contains(x.t.MCP.Secrets, name) {
		x.t.MCP.Secrets = append(x.t.MCP.Secrets, name)
		x.t.Secrets = append(x.t.Secrets, SecretRef{Name: name, Source: src, Literal: literal, Origin: x.t.Origin})
	}
}

func keychain(name string) spec.SecretSource {
	return spec.SecretSource{Keychain: &spec.Keychain{Service: "hac", Account: name}}
}

// env classifies one environment entry: reference → secret from env, secret literal → keychain stub, else env.
func (x *translator) env(k, v string) {
	if m := envRef.FindStringSubmatch(v); m != nil {
		x.secret(SecretName(k), spec.SecretSource{Env: m[1]}, false)
		return
	}
	if m := envRefIn.FindStringSubmatch(v); m != nil {
		x.secret(SecretName(k), spec.SecretSource{Env: m[1]}, false)
		x.caveat("env %s был шаблоном со ссылкой на %s: секрет получит только значение %s, остальной текст задайте в источнике", k, m[1], m[1])
		return
	}
	if secretKeyName(k) || looksSecret(v) {
		x.secret(SecretName(k), keychain(SecretName(k)), true)
		return
	}
	if strings.Contains(v, "$") {
		x.caveat("env %s содержит $, а значения env передаются как есть: значение не перенесено", k)
		return
	}
	if x.t.MCP.Env == nil {
		x.t.MCP.Env = map[string]string{}
	}
	x.t.MCP.Env[k] = v
}

// header classifies one header value of a remote server.
func (x *translator) header(h, v string) {
	if x.t.MCP.Headers == nil {
		x.t.MCP.Headers = map[string]string{}
	}
	refs := envRefIn.FindAllStringSubmatch(v, -1)
	if len(refs) > 0 {
		for _, m := range refs {
			x.secret(m[1], spec.SecretSource{Env: m[1]}, false)
		}
		x.t.MCP.Headers[h] = envRefIn.ReplaceAllString(v, "$${$1}")
		return
	}
	if policy.CredentialHeader(h) || secretNameRe.MatchString(h) || looksSecret(v) || policy.SecretLiteral(v) {
		name := SecretName(x.t.Name + "_" + h)
		prefix := ""
		if p, _, ok := strings.Cut(v, " "); ok && (strings.EqualFold(p, "Bearer") || strings.EqualFold(p, "Token") || strings.EqualFold(p, "Basic")) {
			prefix = p + " "
		}
		x.secret(name, keychain(name), true)
		x.t.MCP.Headers[h] = prefix + "${" + name + "}"
		return
	}
	x.t.MCP.Headers[h] = v
}

// network sets the catalog hosts or an empty list with a caveat.
func (x *translator) network(e mcpcatalog.Entry, known bool) {
	hosts := []string{}
	if known {
		hosts = append(hosts, e.Hosts...)
		if e.Hint != "" {
			x.caveat("справочник: %s", e.Hint)
		}
	}
	if len(hosts) == 0 && !(known && x.t.MCP.URL != "") {
		x.caveat("сеть неизвестна: оставлено network: []; запустите сессию и hac egress suggest")
	}
	x.t.MCP.Network = &hosts
}

// args copies arguments, dropping secret literals; pos is the 1-based position in the source's args.
func (x *translator) args(args []string, offset int) []string {
	var out []string
	for i, a := range args {
		if looksSecret(a) || policy.SecretLiteral(a) {
			// the flag naming the value goes too: a dangling --token would break the server
			if n := len(out); n > 0 && strings.HasPrefix(out[n-1], "-") && !strings.Contains(out[n-1], "=") {
				out = out[:n-1]
				x.caveat("аргументы %d–%d (%s и значение, похожее на секрет) не перенесены: передайте значение через env и secrets", offset+i, offset+i+1, args[i-1])
				continue
			}
			x.caveat("аргумент %d похож на секрет и не перенесён: передайте его через env и secrets", offset+i+1)
			continue
		}
		out = append(out, a)
	}
	return out
}

// Translate turns one source server into the harness model (§5.2).
func Translate(s Server) Translated {
	x := &translator{t: Translated{Name: s.Name, Origin: s.Origin, MergeKey: "name:" + s.Name}}
	if s.URL != "" || s.Type == "http" || s.Type == "sse" {
		x.remote(s)
	} else {
		x.local(s)
	}
	if x.t.Skipped != "" {
		x.t.MCP = spec.MCP{}
		x.t.Secrets = nil
	}
	slices.Sort(x.t.MCP.Secrets)
	slices.SortFunc(x.t.Secrets, func(a, b SecretRef) int { return strings.Compare(a.Name, b.Name) })
	return x.t
}

func (x *translator) remote(s Server) {
	u, err := url.Parse(s.URL)
	if err != nil {
		x.t.Skipped = "адрес не разобран (в нём может быть пароль, поэтому он здесь не показан)"
		return
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		x.t.Skipped = fmt.Sprintf("адрес %q не https: hac подключает удалённые MCP только по https", redactURL(s.URL))
		return
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if looksSecret(seg) || pathKey.MatchString(seg) {
			x.t.Skipped = "в пути адреса похоже на ключ: такой сервер нельзя закоммитить; подключите его через заголовок с секретом (auth: header), если сервер это умеет"
			return
		}
	}
	for k, vs := range u.Query() {
		for _, v := range vs {
			if secretKeyName(k) || looksSecret(v) {
				x.t.Skipped = fmt.Sprintf("параметр %s в адресе похож на ключ: такой сервер нельзя закоммитить; подключите его через заголовок с секретом (auth: header), если сервер это умеет", k)
				return
			}
		}
	}
	if u.User != nil {
		u.User = nil
		x.caveat("логин и пароль из url не перенесены: используйте auth: header с секретом")
	}
	x.t.MCP.URL = u.String()
	x.t.MergeKey = "url:" + x.t.MCP.URL
	if s.Type == "sse" {
		x.caveat("транспорт sse: сервер должен поддерживать streamable HTTP на этом адресе")
	}
	for _, h := range sortedKeys(s.Headers) {
		x.header(h, s.Headers[h])
	}
	if s.BearerEnv != "" {
		x.header("Authorization", "Bearer ${"+s.BearerEnv+"}")
	}
	for _, h := range sortedKeys(s.EnvHeaders) {
		x.header(h, "${"+s.EnvHeaders[h]+"}")
	}
	for _, k := range sortedKeys(s.Env) {
		x.caveat("env %s удалённого сервера не переносится", k)
	}
	e, known := mcpcatalog.ForURL(x.t.MCP.URL)
	switch {
	case len(x.t.MCP.Headers) > 0:
		x.t.MCP.Auth = spec.AuthHeader
	case known && e.Auth == spec.AuthOAuth:
		x.t.MCP.Auth = spec.AuthOAuth
	case known && e.Auth == spec.AuthHeader:
		x.caveat("справочник: серверу нужен заголовок (%s), а в источнике его нет", e.Hint)
	}
	x.network(e, known)
}

// unwrap removes a Windows "cmd /c" wrapper.
func unwrap(cmd string, args []string) (string, []string) {
	c := strings.ToLower(path.Base(strings.ReplaceAll(cmd, `\`, "/")))
	if (c == "cmd" || c == "cmd.exe") && len(args) >= 2 && strings.EqualFold(args[0], "/c") {
		return args[1], args[2:]
	}
	return cmd, args
}

var (
	npmPkgFlags    = []string{"-p", "--package"}
	npmValueFlags  = []string{"--registry", "--cache", "--node-options", "--userconfig", "--prefix", "-c", "--call", "--workspace", "-w"}
	pypiPkgFlags   = []string{"--from", "--spec"}
	pypiValueFlags = []string{"-p", "--python", "--with", "-w", "--with-requirements", "--with-editable", "--index-url", "-i",
		"--extra-index-url", "--index", "--default-index", "--find-links", "-f", "--pip-args", "--constraints", "-c", "--overrides"}
)

// runner recognises package runners: npx, bunx, pnpm dlx, uvx, pipx run.
func runner(cmd string, args []string) (eco, pkg, bin string, rest []string, consumed int, ok bool) {
	base := path.Base(cmd)
	switch {
	case base == "npx" || base == "bunx":
		eco = "npm"
	case base == "pnpm" && len(args) > 0 && args[0] == "dlx":
		eco, args, consumed = "npm", args[1:], 1
	case base == "uvx":
		eco = "pypi"
	case base == "pipx" && len(args) > 0 && args[0] == "run":
		eco, args, consumed = "pypi", args[1:], 1
	default:
		return "", "", "", nil, 0, false
	}
	pkgFlags, valueFlags := npmPkgFlags, npmValueFlags
	if eco == "pypi" {
		pkgFlags, valueFlags = pypiPkgFlags, pypiValueFlags
	}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		a := args[i]
		name, val, hasVal := strings.Cut(a, "=")
		switch {
		case slices.Contains(pkgFlags, name) && hasVal:
			pkg = val
		case slices.Contains(pkgFlags, name):
			if i+1 < len(args) {
				pkg = args[i+1]
				i++
			}
		case slices.Contains(valueFlags, name) && !hasVal:
			i++ // the flag's value
		}
		i++
	}
	if i >= len(args) {
		return "", "", "", nil, 0, false
	}
	if pkg == "" {
		pkg = args[i]
	} else {
		bin = args[i]
	}
	return eco, pkg, bin, args[i+1:], consumed + i + 1, true
}

func (x *translator) local(s Server) {
	cmd, args := unwrap(s.Command, s.Args)
	offset := len(s.Args) - len(args)
	if eco, pkg, bin, rest, n, ok := runner(cmd, args); ok {
		x.pkg(eco, pkg, bin)
		if x.t.Skipped != "" {
			return
		}
		x.t.MCP.Args = x.args(rest, offset+n)
		x.envs(s.Env)
		e, known := mcpcatalog.ForPackage(eco, x.pkgName)
		x.network(e, known)
		return
	}
	if path.Base(cmd) == "docker" && len(args) > 0 && args[0] == "run" {
		x.docker(args[1:], offset+1)
		return
	}
	c := strings.ReplaceAll(cmd, `\`, "/")
	if c == "" || path.IsAbs(c) || strings.HasPrefix(c, "~") || !strings.Contains(c, "/") || strings.HasPrefix(path.Clean(c), "..") {
		x.t.Skipped = fmt.Sprintf("команда %q не из репозитория и не известный запускатель пакетов: оберните сервер в образ (image) или скрипт в harness/tools/", path.Base(c))
		return
	}
	rel := path.Clean(c)
	x.t.MCP.Command = "./" + rel
	if !strings.HasPrefix(rel, "harness/") {
		x.caveat("скрипт вне защищённых путей: git mv %s harness/tools/%s и поправьте command", rel, path.Base(rel))
	}
	x.t.MCP.Args = x.args(args, offset)
	x.envs(s.Env)
	x.network(mcpcatalog.Entry{}, false)
}

func (x *translator) envs(env map[string]string) {
	for _, k := range sortedKeys(env) {
		x.env(k, env[k])
	}
}

func (x *translator) pkg(eco, ref, bin string) {
	if name, ok := strings.CutSuffix(ref, "@latest"); ok && name != "" {
		ref = name
	}
	if eco == "pypi" {
		if name, ver, ok := strings.Cut(ref, "@"); ok && name != "" && ver != "" {
			ref = name + "==" + ver // uvx tool@version
		}
	}
	var p spec.Package
	var err error
	if eco == "npm" {
		p, err = spec.ParsePackage("npm:" + ref)
	} else {
		p, err = spec.ParsePackage("pypi:" + ref)
	}
	if err != nil {
		x.t.Skipped = fmt.Sprintf("пакет %q не разобран: %v", ref, err)
		return
	}
	x.pkgName = p.Name
	x.t.MCP.Package = p.String()
	x.t.MCP.Bin = bin
	key := p.Name
	if eco == "pypi" {
		key = strings.ToLower(strings.ReplaceAll(key, "_", "-"))
	}
	x.t.MergeKey = eco + ":" + key
	x.t.WantVersion = p.Spec == "" || p.Spec == "*"
}

var dockerBool = []string{"-i", "-t", "-it", "-ti", "--rm", "--init", "--interactive", "--tty", "-d", "--detach"}

func (x *translator) docker(args []string, offset int) {
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		a := args[i]
		switch {
		case slices.Contains(dockerBool, a):
		case a == "-e" || a == "--env":
			if i+1 < len(args) {
				i++
				x.dockerEnv(args[i])
			}
		case strings.HasPrefix(a, "--env="):
			x.dockerEnv(strings.TrimPrefix(a, "--env="))
		case strings.Contains(a, "="):
			x.caveat("флаг docker %s не переносится", strings.SplitN(a, "=", 2)[0])
		default:
			x.caveat("флаг docker %s не переносится", a)
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && i+2 < len(args) {
				i++ // its value
			}
		}
	}
	if i >= len(args) {
		x.t.Skipped = "в docker run нет образа"
		return
	}
	x.t.MCP.Image = args[i]
	x.t.MergeKey = "image:" + strings.SplitN(strings.SplitN(args[i], "@", 2)[0], ":", 2)[0]
	x.t.MCP.Args = x.args(args[i+1:], offset+i+1)
	x.network(mcpcatalog.Entry{}, false)
}

func (x *translator) dockerEnv(kv string) {
	k, v, ok := strings.Cut(kv, "=")
	if !ok { // passes the host variable through
		x.secret(SecretName(k), spec.SecretSource{Env: k}, false)
		return
	}
	x.env(k, v)
}

func redactURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return raw
}
