package sandbox

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/version"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/claudecode"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/codex"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// MCPService is one MCP container.
type MCPService struct {
	Name      string            // service name without "mcp-"
	Image     string            // tag of the derived image (ImageTag)
	Workspace string            // "", "ro" or "rw" (from mounts)
	Command   bool              // command MCP: harness/ mounted read-only
	Secrets   []string          // names; values live in files under StateDir/secrets/<name>/
	HostFiles []string          // repository paths of the command, run from read-only host copies (render.HostRepo)
	Env       map[string]string // non-secret environment (mcp.<name>.env)
}

// Inputs is everything Compose needs; host paths are absolute.
type Inputs struct {
	Project, Root, StateDir, RenderDir string
	Components                         []Component // agent first (Components order)
	AgentImage                         string
	MCPs                               []MCPService // sorted by Name
	HostFiles                          []string     // hook scripts the agent's hooks run, from read-only host copies
	Git                                GitLayout
	Volumes                            []string // "node_modules" → /workspace/node_modules, "~/.cache" → /home/agent/.cache
	Agents                             []string // installed agents, for the rendered config mounts
	GitName, GitEmail                  string
	Registries                         bool                       // mount the sandbox CA (agent) and leaves (egress-agent)
	UID, GID                           int                        // host user: the agent image is built with it; MCPs and Envoys run as it
	LockHash, LocalHash                string                     // "sha256:<hex>" of harness.lock and harness.local.yaml ("" when absent)
	AgentVersions                      map[string]string          // agent → locked version (HAC_AGENTS, commit trailers)
	Auth                               map[string]spec.AuthChoice // effective sign-in per agent (auth.Effective)
	OAuth                              bool                       // remote OAuth MCPs: every agent keeps its tokens in a login volume
	Services                           []ServiceSpec              // sandbox services, sorted by Name (dev services design §4.1)
	EnvFiles                           bool                       // agent and exec read <StateDir>/env/{agent,exec}.env
	Forwards                           []string                   // "<local>=<service>:<port>" served on 127.0.0.1 of agent and exec
	Exec                               bool                       // the profile-only exec service of hac exec --secrets
}

// ServiceSpec is one sandbox service container.
type ServiceSpec struct {
	Name, Image string // Image is ref@digest
	Ready       []string
	Data        string
}

// ExecService is the one-shot container of hac exec --secrets (dev services design §5).
const ExecService = "exec"

// HostGateway is the host name exec.network uses to reach the developer's machine.
const HostGateway = "host.docker.internal"

// ServiceCaps are the only capabilities a sandbox service gets back (official images switch user at start).
var ServiceCaps = []any{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}

// HarnessService is the built-in harness MCP and audit journal (plan 4).
const HarnessService = "mcp-harness"

// AuditURL is where hooks and the agent wrapper post journal events.
const AuditURL = "http://" + HarnessService + ":8080/audit"

// AgentConfigMounts are the rendered paths each agent reads, mounted read-only (plan 1 contract).
var AgentConfigMounts = map[string][]string{
	"claude-code": {claudecode.ManagedDir, claudecode.SkillsDir},
	"codex":       {codex.SystemDir, codex.AgentsMD},
}

func bind(src, dst string, ro bool) m {
	v := m{"type": "bind", "source": src, "target": dst}
	if ro {
		v["read_only"] = true
	}
	return v
}

// VolumeTarget maps a declared volume to its path in the agent container.
func VolumeTarget(v string) string {
	if rest, ok := strings.CutPrefix(v, "~/"); ok {
		return path.Join(render.AgentHome, rest)
	}
	return render.WorkspacePath(v)
}

// VolumeSlug names a declared volume ("node_modules" → "node-modules", "~/.cache" → "cache").
func VolumeSlug(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(v) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func proxyEnv(svc string, noProxy []string) m {
	p := "http://egress-" + svc + ":" + fmt.Sprint(ProxyPort)
	np := strings.Join(append([]string{"localhost", "127.0.0.1"}, noProxy...), ",")
	return m{"HTTPS_PROXY": p, "HTTP_PROXY": p, "https_proxy": p, "http_proxy": p, "NO_PROXY": np, "no_proxy": np}
}

// withEnv adds extra to env; the proxy variables win.
func withEnv(env m, extra map[string]string) m {
	out := m{}
	for k, v := range extra {
		out[k] = strings.ReplaceAll(v, "$", "$$") // compose must not fill values from the host env
	}
	for k, v := range env {
		out[k] = v
	}
	return out
}

var hardening = m{"cap_drop": []any{"ALL"}, "security_opt": []any{"no-new-privileges:true"}}

func with(base m, extra m) m {
	out := m{}
	for k, v := range hardening {
		out[k] = v
	}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// WorkspaceVolume is the compose key of the agent's clone (agent clone design §4.1).
const WorkspaceVolume = "workspace"

// cloneMount is the agent's clone at /workspace.
func cloneMount(ro bool) m {
	v := m{"type": "volume", "source": WorkspaceVolume, "target": render.Workspace}
	if ro {
		v["read_only"] = true
	}
	return v
}

// hostFileMounts binds the host's copies of files the sandbox runs on trust, read-only.
func hostFileMounts(in Inputs, files []string) []any {
	var vs []any
	for _, p := range files {
		vs = append(vs, bind(path.Join(in.Root, p), render.HostRepoPath(p), true))
	}
	return vs
}

func envoyService(in Inputs, name, config string, nets m, extra []any) m {
	vols := append([]any{bind(path.Join(in.Root, ".hac", "envoy", config), "/etc/envoy/envoy.yaml", true),
		bind(path.Join(in.Root, ".hac", "logs", "proxy"), ProxyLogDir, false)}, extra...)
	return with(m{
		"image": EnvoyImage, "user": fmt.Sprintf("%d:%d", in.UID, in.GID), "read_only": true, "tmpfs": []any{"/tmp"},
		"command": []any{"-c", "/etc/envoy/envoy.yaml", "--log-level", "warn"},
		"volumes": vols, "networks": nets, "restart": "unless-stopped",
		"labels": m{"dev.hac.project": in.Project, "dev.hac.role": "egress"},
	}, nil)
}

func aliases(c Component) []any {
	var out []any
	for _, d := range c.TCP() {
		out = append(out, d.Host)
	}
	return out
}

// Compose renders .hac/compose.yaml (spec §5.5, §7.1, §7.2). Network layout per component:
// <svc>-egress joins the component and its Envoy; <svc>-tcp joins the component and the TCP relay
// that owns the destination aliases; link-<mcp> joins the agent and one MCP; only Envoys see outside.
func Compose(in Inputs) ([]byte, error) {
	if len(in.Components) == 0 || in.Components[0].Service != "agent" {
		return nil, fmt.Errorf("compose: agent component missing")
	}
	services, networks := m{}, m{"outside": m{"name": in.Project + "_outside"}}
	internal := func(n string) { networks[n] = m{"internal": true, "name": in.Project + "_" + n} }

	for _, c := range in.Components {
		eg := c.Service + "-egress"
		internal(eg)
		var extra []any
		if c.Service == "agent" && in.Registries {
			extra = append(extra, bind(path.Join(in.StateDir, "pki", "leaves"), PKIDir, true))
		}
		services["egress-"+c.Service] = envoyService(in, "egress-"+c.Service, c.Service+".yaml", m{"outside": m{}, eg: m{}}, extra)
		if len(c.TCP()) > 0 {
			tcp := c.Service + "-tcp"
			internal(tcp)
			services["tcp-"+c.Service] = envoyService(in, "tcp-"+c.Service, "tcp-"+c.Service+".yaml",
				m{eg: m{}, tcp: m{"aliases": aliases(c)}}, nil)
		}
		// only the exec component may reach the developer's machine (dev services design §5)
		if c.Service == ExecService && slices.ContainsFunc(c.Egress, func(d spec.Dest) bool { return d.Host == HostGateway }) {
			for _, svc := range []string{"egress-" + c.Service, "tcp-" + c.Service} {
				if def, ok := services[svc].(m); ok {
					def["extra_hosts"] = []any{HostGateway + ":host-gateway"}
				}
			}
		}
	}

	relay := envoyService(in, SSHRelayService, SSHRelayService+".yaml", m{"outside": m{}, "agent-egress": m{}}, nil)
	relay["ports"] = []any{"127.0.0.1::2222"}
	relay["labels"] = m{"dev.hac.project": in.Project, "dev.hac.role": "ssh"}
	services[SSHRelayService] = relay

	// agent
	agentNets := m{"agent-egress": m{}}
	if len(in.Components[0].TCP()) > 0 {
		agentNets["agent-tcp"] = m{}
	}
	internal("link-harness")
	agentNets["link-harness"] = m{}
	mcpHosts := []string{HarnessService}
	for _, s := range in.MCPs {
		internal("link-" + s.Name)
		agentNets["link-"+s.Name] = m{}
		mcpHosts = append(mcpHosts, "mcp-"+s.Name)
	}
	var svcNames []string
	for _, sv := range in.Services {
		internal("svc-" + sv.Name)
		agentNets["svc-"+sv.Name] = m{}
		svcNames = append(svcNames, sv.Name)
	}
	env := proxyEnv("agent", append(mcpHosts, svcNames...))
	if len(in.Forwards) > 0 {
		env[incontainer.ForwardsEnv] = strings.Join(in.Forwards, ",")
	}
	env["HAC_SANDBOX"], env["HAC_PROJECT"] = "1", in.Project
	env["HAC_LOCK_HASH"], env["HAC_LOCAL_HASH"], env["HAC_AUDIT_URL"] = in.LockHash, in.LocalHash, AuditURL
	var pins []string
	for _, a := range sortedAgents(in.AgentVersions) {
		pins = append(pins, a+"@"+in.AgentVersions[a])
	}
	env["HAC_AGENTS"] = strings.Join(pins, ",")
	// every git hook goes through the dispatcher, which runs the repository's own hook and adds
	// the Harness-* trailers to agent commits; env config outranks the repository's core.hooksPath
	env["GIT_CONFIG_COUNT"], env["GIT_CONFIG_KEY_0"], env["GIT_CONFIG_VALUE_0"] = "1", "core.hooksPath", incontainer.GitHooksDir
	env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = in.GitName, in.GitName
	env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = in.GitEmail, in.GitEmail
	vols := append([]any{cloneMount(false), bind(in.Git.CommonDir, incontainer.HostRepoDir, true)}, hostFileMounts(in, in.HostFiles)...)
	agents := slices.Clone(in.Agents)
	slices.Sort(agents)
	for _, a := range agents {
		for _, p := range AgentConfigMounts[a] {
			vols = append(vols, bind(path.Join(in.RenderDir, a, p), p, true))
		}
	}
	topVols := m{"ssh": m{"name": in.Project + "-ssh"}, WorkspaceVolume: m{"name": in.Project + "-" + WorkspaceVolume}}
	// sign-in: the profile's login volume (external: it outlives every project) and the
	// agent-only key files; values never appear here (agent login design §5)
	if len(in.Auth) > 0 {
		env[auth.Env] = auth.EnvValue(in.Auth)
	}
	for _, a := range sortedAgents(in.Auth) {
		c := in.Auth[a]
		if c.Method == auth.Subscription || in.OAuth {
			profile := c.Profile
			if profile == "" {
				profile = auth.DefaultProfile
			}
			key := "auth-" + a
			topVols[key] = m{"name": auth.Volume(a, profile), "external": true}
			vols = append(vols, m{"type": "volume", "source": key, "target": path.Join(auth.VolumeDir, a)})
		}
		if auth.KeyFile(c.Method) != "" {
			vols = append(vols, bind(path.Join(in.StateDir, "auth", a), path.Join(auth.RunDir, a), true))
		}
	}
	var targets []string
	for _, v := range in.Volumes {
		slug := VolumeSlug(v)
		topVols[slug] = m{"name": in.Project + "-" + slug}
		vols = append(vols, m{"type": "volume", "source": slug, "target": VolumeTarget(v)})
		targets = append(targets, VolumeTarget(v))
	}
	if len(targets) > 0 {
		env[incontainer.VolumesEnv] = strings.Join(targets, ":")
	}
	vols = append(vols, m{"type": "volume", "source": "ssh", "target": "/var/lib/hac-ssh"},
		bind(path.Join(in.StateDir, "ssh", "authorized_keys"), "/etc/hac/authorized_keys", true))
	if in.Registries {
		vols = append(vols, bind(path.Join(in.StateDir, "pki", "ca.crt"), incontainer.CACert, true))
		env["NODE_EXTRA_CA_CERTS"] = incontainer.CACert
		for _, k := range []string{"REQUESTS_CA_BUNDLE", "SSL_CERT_FILE", "PIP_CERT", "CARGO_HTTP_CAINFO"} {
			env[k] = "/etc/ssl/certs/ca-certificates.crt"
		}
	}
	agentDef := with(m{
		"image": in.AgentImage, "build": m{"context": path.Join(in.Root, ".hac", "build"), "dockerfile": "agent.Dockerfile"},
		"init": true, "hostname": "sandbox",
		"cap_add":  []any{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETGID", "SETUID", "SYS_CHROOT"},
		"networks": agentNets, "environment": env, "volumes": vols,
		"healthcheck": m{"test": []any{"CMD", "/usr/local/lib/hac/hac", "probe", "tcp://127.0.0.1:2222"}, "interval": "5s", "timeout": "3s", "retries": 30},
		"labels":      m{"dev.hac.project": in.Project, "dev.hac.role": "agent"},
	}, nil)
	if in.EnvFiles {
		agentDef["env_file"] = []any{path.Join(in.StateDir, "env", "agent.env")}
	}
	services["agent"] = agentDef

	for _, sv := range in.Services {
		services[sv.Name], topVols = serviceDef(in, sv, topVols)
	}
	if in.Exec {
		services[ExecService] = execDef(in, svcNames)
	}

	for _, s := range in.MCPs {
		svc := "mcp-" + s.Name
		nets := m{"link-" + s.Name: m{}, svc + "-egress": m{}}
		var comp Component
		for _, c := range in.Components {
			if c.Service == svc {
				comp = c
			}
		}
		if len(comp.TCP()) > 0 {
			nets[svc+"-tcp"] = m{}
		}
		var mv []any
		if len(s.Secrets) > 0 {
			mv = append(mv, bind(path.Join(in.StateDir, "secrets", s.Name), "/run/hac/secrets", true))
		}
		if s.Workspace == "ro" || s.Workspace == "rw" {
			mv = append(mv, cloneMount(s.Workspace == "ro"))
		}
		if s.Command {
			mv = append(mv, hostFileMounts(in, s.HostFiles)...)
		}
		svcDef := m{
			"image": s.Image, "build": m{"context": path.Join(in.Root, ".hac", "build"), "dockerfile": svc + ".Dockerfile"},
			"networks": nets, "environment": withEnv(proxyEnv(svc, nil), s.Env),
			"healthcheck": m{"test": []any{"CMD", "/hac/hac", "probe", "http://127.0.0.1:8080/healthz"}, "interval": "5s", "timeout": "3s", "retries": 30},
			"labels":      m{"dev.hac.project": in.Project, "dev.hac.role": "mcp"},
		}
		if len(mv) > 0 {
			svcDef["volumes"] = mv
		}
		svcDef["user"] = fmt.Sprintf("%d:%d", in.UID, in.GID)
		services[svc] = with(svcDef, nil)
	}
	services[HarnessService] = harnessService(in)
	return marshal(m{"name": in.Project, "services": services, "networks": networks, "volumes": topVols}), nil
}

// serviceDef is a sandbox service: its own internal network only, no egress, no ports, no host
// mounts, the fixed capability set (dev services design §4.1).
func serviceDef(in Inputs, sv ServiceSpec, topVols m) (m, m) {
	def := with(m{
		"image": sv.Image, "env_file": []any{path.Join(in.StateDir, "env", "svc-"+sv.Name+".env")},
		"networks": m{"svc-" + sv.Name: m{}}, "restart": "unless-stopped", "cap_add": ServiceCaps,
		"labels": m{"dev.hac.project": in.Project, "dev.hac.role": "service"},
	}, nil)
	if len(sv.Ready) > 0 {
		test := []any{"CMD"}
		for _, a := range sv.Ready {
			test = append(test, a)
		}
		def["healthcheck"] = m{"test": test, "interval": "5s", "timeout": "3s", "retries": 60}
	}
	if sv.Data != "" {
		key := "svc-" + sv.Name
		topVols[key] = m{"name": in.Project + "-" + key}
		def["volumes"] = []any{m{"type": "volume", "source": key, "target": sv.Data}}
	}
	return def, topVols
}

// execDef is the one-shot container of hac exec --secrets: the agent image over the clone, with
// the services and its own egress, but no agent configs, sign-in, ssh or MCP links (§5).
func execDef(in Inputs, svcNames []string) m {
	nets := m{ExecService + "-egress": m{}}
	for _, c := range in.Components {
		if c.Service == ExecService && len(c.TCP()) > 0 {
			nets[ExecService+"-tcp"] = m{}
		}
	}
	for _, n := range svcNames {
		nets["svc-"+n] = m{}
	}
	env := proxyEnv(ExecService, svcNames)
	env["HAC_SANDBOX"], env["HAC_PROJECT"] = "1", in.Project
	if len(in.Forwards) > 0 {
		env[incontainer.ForwardsEnv] = strings.Join(in.Forwards, ",")
	}
	vols := []any{cloneMount(false), bind(in.Git.CommonDir, incontainer.HostRepoDir, true)}
	var targets []string
	for _, v := range in.Volumes {
		vols = append(vols, m{"type": "volume", "source": VolumeSlug(v), "target": VolumeTarget(v)})
		targets = append(targets, VolumeTarget(v))
	}
	if len(targets) > 0 {
		env[incontainer.VolumesEnv] = strings.Join(targets, ":")
	}
	def := with(m{
		"image": in.AgentImage, "profiles": []any{ExecService}, "user": "agent", "working_dir": render.Workspace,
		"init": true, "entrypoint": []any{"/usr/local/lib/hac/hac", "secret-exec", "--"},
		"networks": nets, "environment": env, "volumes": vols,
		"labels": m{"dev.hac.project": in.Project, "dev.hac.role": "exec"},
	}, nil)
	if in.EnvFiles {
		def["env_file"] = []any{path.Join(in.StateDir, "env", "exec.env")}
	}
	return def
}

// harnessService is the only writer of .hac/requests and .hac/logs: it files change
// requests (MCP) and appends journal events; it has no route outside the sandbox.
func harnessService(in Inputs) m {
	// the human's declaration, read-only: mcp-harness is hac's own service, the agent cannot write it
	vols := append([]any{bind(in.Root, render.Workspace, true)},
		bind(path.Join(in.Root, ".hac", "requests"), "/requests", false),
		bind(path.Join(in.Root, ".hac", "logs"), "/logs", false))
	return with(m{
		"image": version.RuntimeImage, "user": fmt.Sprintf("%d:%d", in.UID, in.GID),
		"command": []any{"/hac/hac", "harness-server", "--listen", ":8080", "--requests", "/requests",
			"--logs", "/logs", "--workspace", render.Workspace},
		"read_only": true, "tmpfs": []any{"/tmp"}, "restart": "unless-stopped",
		"networks": m{"link-harness": m{}}, "volumes": vols,
		"environment": m{"HAC_PROJECT": in.Project, "HAC_LOCK_HASH": in.LockHash, "HAC_LOCAL_HASH": in.LocalHash},
		"healthcheck": m{"test": []any{"CMD", "/hac/hac", "probe", "http://127.0.0.1:8080/healthz"}, "interval": "5s", "timeout": "3s", "retries": 30},
		"labels":      m{"dev.hac.project": in.Project, "dev.hac.role": "harness"},
	}, nil)
}

func sortedAgents[V any](mp map[string]V) []string {
	out := make([]string, 0, len(mp))
	for k := range mp {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
