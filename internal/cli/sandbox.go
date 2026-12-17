package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/ArtemyKessler/harness-as-a-code/internal/attest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/basectx"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	resolvers "github.com/ArtemyKessler/harness-as-a-code/internal/lock/resolve"
	"github.com/ArtemyKessler/harness-as-a-code/internal/plan"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/claudecode"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/codex"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"github.com/ArtemyKessler/harness-as-a-code/internal/version"
)

// State is what hac up leaves in the host state dir; drift compares against it.
type State struct {
	Project     string           `json:"project"`
	LockHash    string           `json:"lockHash"`
	ComposeHash string           `json:"composeHash"`
	Baseline    sandbox.Baseline `json:"baseline"`
	LocalBuild  bool             `json:"localBuild"`
	SSHPort     int              `json:"sshPort"`
	// ImageCommands records each image MCP's Entrypoint+Cmd so drift re-renders without Docker.
	ImageCommands map[string][]string `json:"imageCommands,omitempty"`
}

// ExitCodeError carries the exit code of a command run in the sandbox.
type ExitCodeError struct{ Code int }

func (e *ExitCodeError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// exitCodeOf maps a failed docker exec to its exit code (0 when err is not an exit status).
func exitCodeOf(err error) int {
	var ee *exec.ExitError
	var ce *ExitCodeError
	switch {
	case errors.As(err, &ee):
		return ee.ExitCode()
	case errors.As(err, &ce):
		return ce.Code
	}
	return 0
}

type upOpts struct{ build, accept, sshConfig bool }

// sandboxPaths are the host paths of one sandbox.
type sandboxPaths struct {
	root, project, state, hac, render, compose string
}

func pathsFor(dir string, d Deps) (sandboxPaths, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return sandboxPaths{}, err
	}
	project := sandbox.ProjectName(root)
	hac := filepath.Join(root, ".hac")
	return sandboxPaths{root: root, project: project, state: sandbox.StateDir(d.CacheHome, project), hac: hac,
		render: filepath.Join(hac, "render"), compose: filepath.Join(hac, "compose.yaml")}, nil
}

func step(name string, err error) error {
	if err == nil {
		return nil
	}
	var ee exitError
	if errors.As(err, &ee) {
		return err
	}
	return fmt.Errorf("up: %s: %w", name, err)
}

func violation(w io.Writer, rule, p, msg string) error {
	return report(w, []spec.Violation{{Rule: rule, Path: p, Msg: msg}})
}

// generatedFiles is everything hac up writes into the repository besides .hac/render.
type generatedFiles map[string][]byte // repo-relative path → content

// prepared is the result of the offline part of hac up, shared with drift.
type prepared struct {
	paths      sandboxPaths
	r          *spec.Resolved
	l          *lock.Lock
	lockBytes  []byte
	baseline   sandbox.Baseline
	gen        generatedFiles
	render     map[string]render.FileSet
	snapshot   plan.Snapshot
	components []sandbox.Component
	localBuild bool
	baseCtx    *basectx.Context // runtime.base context (worktree) when built locally
	baseTag    string
	basePull   string            // runtime base image@digest from harness.lock (CI-built)
	images     map[string]string // mcp name → pulled image ref (image MCPs)
	git        sandbox.GitLayout
}

// prepare resolves, verifies and renders without touching Docker. imageCmd answers the
// Entrypoint+Cmd of an MCP image (docker inspect in up, the recorded value in drift).
func prepare(dir string, d Deps, o upOpts, stdout io.Writer, imageCmd func(ref string) ([]string, error)) (*prepared, error) {
	p, err := pathsFor(dir, d)
	if err != nil {
		return nil, err
	}
	r, fsys, vs, err := resolve(dir)
	if err != nil {
		return nil, err
	}
	if err := report(stdout, vs); err != nil {
		return nil, err
	}
	lb, err := os.ReadFile(filepath.Join(p.root, lock.FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, violation(stdout, "lock.absent", lock.FileName, "no harness.lock: run hac lock")
	}
	if err != nil {
		return nil, err
	}
	l, err := lock.Parse(lb)
	if err != nil {
		return nil, err
	}
	lvs, _ := lock.Verify(r, fsys, l, d.HacVersion)
	rvs, _ := verifyRuntime(dir, r, l)
	for _, v := range rvs {
		// someone changing the base image builds it locally before CI and hac lock catch up
		if !(o.build && v.Rule == "lock.hash-mismatch") {
			lvs = append(lvs, v)
		}
	}
	if err := report(stdout, lvs); err != nil {
		return nil, err
	}
	comps, err := sandbox.Components(r)
	if err != nil {
		return nil, err
	}
	pr := &prepared{paths: p, r: r, l: l, lockBytes: lb, components: comps, gen: generatedFiles{}, images: map[string]string{}}
	e := r.Effective

	base := sandbox.DefaultBase
	if rb := e.Runtime.Base; rb != "" {
		if o.build {
			c, err := basectx.Load(p.root, path.Clean(rb), basectx.WorkTree)
			if err != nil {
				return nil, fmt.Errorf("runtime.base: %w", err)
			}
			pr.localBuild, pr.baseCtx = true, c
			pr.baseTag = sandbox.ImageTag("hac-base-"+p.project, []byte(c.Hash()))
			base = pr.baseTag
		} else {
			pin := l.Images["runtime"]
			if pin.Digest == "" {
				return nil, violation(stdout, "runtime.local-build", "runtime.base",
					"base image for this build context is not in harness.lock yet: wait for CI (job base-image) and run hac lock, or use hac up --build")
			}
			pr.basePull = pin.Image + "@" + pin.Digest
			base = pr.basePull
		}
	}

	// protected paths and git
	var skip []string
	for _, v := range e.Volumes {
		if !strings.HasPrefix(v, "~/") {
			skip = append(skip, path.Clean(v))
		}
	}
	scan, err := sandbox.Scan(sandbox.DirFS(p.root), skip)
	if err != nil {
		return nil, err
	}
	hostFS := os.DirFS("/")
	gl, err := sandbox.ReadGitLayout(hostFS, filepath.ToSlash(p.root))
	if err != nil {
		return nil, err
	}
	if err := checkHostRepo(gl); err != nil {
		return nil, err
	}
	pr.git = gl
	pr.baseline = scan.Baseline

	files, snap, err := build(r, fsys, l)
	if err != nil {
		return nil, err
	}
	pr.render, pr.snapshot = files, snap

	// images and Dockerfiles
	var agents []sandbox.AgentInstall
	var agentNames []string
	agentVersions := map[string]string{}
	for a := range e.Agents {
		pin := l.Agents[a]
		agentVersions[a] = pin.Version
		agents = append(agents, sandbox.AgentInstall{Agent: a, Package: pin.Package, Version: pin.Version})
		agentNames = append(agentNames, a)
	}
	slices.SortFunc(agents, func(x, y sandbox.AgentInstall) int { return strings.Compare(x.Agent, y.Agent) })
	slices.Sort(agentNames)
	agentDF := sandbox.AgentDockerfile(sandbox.AgentImage{Base: base, Runtime: version.RuntimeImage, Agents: agents, UID: d.UID, GID: d.GID})
	pr.gen[".hac/build/agent.Dockerfile"] = agentDF

	var mcps []sandbox.MCPService
	for _, name := range sortedKeys(e.MCP) {
		m := e.MCP[name]
		if m.Kind() == "url" && m.AuthMode() == spec.AuthOAuth {
			continue // the agent connects itself; no container
		}
		svc := sandbox.MCPService{Name: name, Secrets: slices.Clone(m.Secrets), Env: m.Env}
		for _, mt := range m.Mounts {
			svc.Workspace = strings.TrimPrefix(mt, "workspace:")
		}
		mi := sandbox.MCPImage{Kind: m.Kind(), Runtime: version.RuntimeImage, Args: m.Args, Bin: m.Bin}
		switch m.Kind() {
		case "image":
			ref := m.Image
			if !strings.Contains(ref, "@sha256:") {
				ref += "@" + l.Images["mcp:"+name].Digest
			}
			pr.images[name] = ref
			cmd, err := imageCmd(ref)
			if err != nil {
				return nil, err
			}
			mi.From, mi.Command = ref, cmd
		case "command":
			svc.Command = true
			cmd := path.Clean(m.Command)
			svc.HostFiles = []string{hostFileOf(cmd)}
			mi.From, mi.Command = base, []string{render.HostRepoPath(cmd)}
		case "package":
			pkg, err := spec.ParsePackage(m.Package)
			if err != nil {
				return nil, err
			}
			mi.Package, mi.From = pkg, base
			if pkg.Eco == "pypi" {
				mi.From = sandbox.UVImage
			}
			if pin, ok := l.Packages["mcp:"+name]; ok && r.Origin["mcp."+name] == spec.LayerTeam {
				mi.Version, mi.Locked, mi.Context = pin.Version, true, "mcp-"+name
				var sums []string
				for _, f := range lock.LockFiles(pkg.Eco) {
					sums = append(sums, l.Files[lock.LockDir(name)+"/"+f])
					b, err := fs.ReadFile(fsys, lock.LockDir(name)+"/"+f)
					if err != nil {
						return nil, err
					}
					pr.gen[".hac/build/mcp-"+name+"/"+f] = b
				}
				mi.LockSum = lock.HashBytes([]byte(strings.Join(sums, "\n")))
			} else {
				mi.Version = strings.TrimPrefix(pkg.Spec, "==") // personal: exact (policy local.unpinned)
			}
		case "url":
			mi.Upstream, mi.Headers = m.URL, m.Headers
		}
		df, err := sandbox.MCPDockerfile(mi)
		if err != nil {
			return nil, fmt.Errorf("mcp %s: %w", name, err)
		}
		pr.gen[".hac/build/mcp-"+name+".Dockerfile"] = df
		svc.Image = sandbox.ImageTag("hac-mcp-"+p.project+"-"+name, df)
		mcps = append(mcps, svc)
	}

	for _, c := range comps {
		pr.gen[".hac/envoy/"+c.Service+".yaml"] = sandbox.Envoy(c)
		if relay := sandbox.EnvoyRelay(c); relay != nil {
			pr.gen[".hac/envoy/tcp-"+c.Service+".yaml"] = relay
		}
	}
	pr.gen[".hac/envoy/"+sandbox.SSHRelayService+".yaml"] = sandbox.SSHRelay()
	var svcs []sandbox.ServiceSpec
	var forwards []string
	for _, n := range sortedKeys(e.Services) {
		sv := e.Services[n]
		ref := sv.Image
		if !strings.Contains(ref, "@sha256:") {
			ref += "@" + l.Images["service:"+n].Digest
		}
		svcs = append(svcs, sandbox.ServiceSpec{Name: n, Image: ref, Ready: sv.Ready, Data: sv.Data})
		for _, f := range sv.Forward {
			if fw, err := spec.ParseForward(f); err == nil {
				forwards = append(forwards, fmt.Sprintf("%d=%s:%d", fw.Local, n, fw.Port))
			}
		}
	}
	devEnv := len(e.Services)+len(e.AppEnv)+len(e.AgentEnv)+len(e.Exec.Secrets) > 0
	name, email := d.GitIdentity(p.root)
	compose, err := sandbox.Compose(sandbox.Inputs{
		Project: p.project, Root: p.root, StateDir: p.state, RenderDir: p.render,
		Components: comps, AgentImage: sandbox.ImageTag("hac-agent-"+p.project, agentDF), MCPs: mcps,
		HostFiles: hookHostFiles(e.Hooks), Git: gl, Volumes: e.Volumes, Agents: agentNames,
		GitName: name, GitEmail: email, Registries: len(comps[0].Registries) > 0, UID: d.UID, GID: d.GID,
		LockHash: sha(pr.lockBytes), LocalHash: localHash(p.root), AgentVersions: agentVersions,
		Auth: auth.Effective(e), OAuth: len(sandbox.OAuthMCPs(e)) > 0,
		Services: svcs, EnvFiles: devEnv, Forwards: forwards, Exec: len(e.Exec.Secrets) > 0,
	})
	if err != nil {
		return nil, err
	}
	pr.gen[".hac/compose.yaml"] = compose
	pr.gen[".devcontainer/hac/devcontainer.json"] = sandbox.Devcontainer(p.project)
	return pr, nil
}

// hostFileOf is what a command MCP needs from the host repository: the command's
// directory, or the command itself when it sits at the repository root.
func hostFileOf(cmd string) string {
	if d := path.Dir(cmd); d != "." {
		return d
	}
	return cmd
}

// hookHostFiles lists the pre_tool hook scripts, sorted and deduplicated: they run
// from the read-only host copy under render.HostRepo, never from the agent's clone.
func hookHostFiles(h spec.Hooks) []string {
	var out []string
	for _, r := range h.PreTool {
		if r.Run != "" {
			out = append(out, path.Clean(r.Run))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// localHash is the sha256 of harness.local.yaml, "" when there is none.
func localHash(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "harness.local.yaml"))
	if err != nil {
		return ""
	}
	return sha(b)
}

func sortedKeys[V any](mp map[string]V) []string {
	out := make([]string, 0, len(mp))
	for k := range mp {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// minDockerMajor: before Docker 26 the embedded DNS server forwards queries from internal
// networks to the host's resolvers, so a sandboxed process could exfiltrate over DNS (review I2).
const minDockerMajor = 26

func checkDockerVersion(ctx context.Context, dk docker.Runner) error {
	out, err := dk.Output(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return err
	}
	v := strings.TrimSpace(string(out))
	major, _, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return fmt.Errorf("unexpected Docker server version %q", v)
	}
	if n < minDockerMajor {
		return fmt.Errorf("Docker %s is too old: the sandbox needs Docker %d or newer (older versions resolve DNS from internal networks through the host)", v, minDockerMajor)
	}
	return nil
}

// checkHostRepo refuses host repositories that a clone from the read-only git dir would
// leave incomplete: shallow, partial (promisor) and alternates-backed object stores.
func checkHostRepo(g sandbox.GitLayout) error {
	refuse := func(why string) error {
		return fmt.Errorf("hac needs a complete local repository to clone for the agent: %s; "+
			"run git fetch --unshallow / git fetch --refetch, or clone without --reference", why)
	}
	if _, err := os.Lstat(filepath.Join(g.CommonDir, "shallow")); err == nil {
		return refuse("the repository is shallow")
	}
	if _, err := os.Lstat(filepath.Join(g.CommonDir, "objects", "info", "alternates")); err == nil {
		return refuse("the repository borrows objects from another one (objects/info/alternates)")
	}
	out, _ := exec.Command("git", "--git-dir="+g.CommonDir, "config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor)$`).Output()
	if strings.TrimSpace(string(out)) != "" {
		return refuse("the repository is a partial clone")
	}
	return nil
}

// hostHead is the host working copy's branch ("" when detached) and HEAD commit.
func hostHead(root string) (branch, commit string, err error) {
	c, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "-q", "HEAD^{commit}").Output()
	if err != nil {
		return "", "", errors.New("the repository has no commits yet: commit once, then run hac up (the agent works in a clone of HEAD)")
	}
	b, _ := exec.Command("git", "-C", root, "symbolic-ref", "--quiet", "--short", "HEAD").Output()
	return strings.TrimSpace(string(b)), strings.TrimSpace(string(c)), nil
}

// stageSeed copies the seed sources from the host working copy into dst (recreated on each
// up), which clone-init sees read-only. Only regular files are staged: a symlink could lead
// anywhere on the host. A missing source is skipped; clone-init warns about it.
func stageSeed(root, dst string, seed []spec.SeedEntry) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	src, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer src.Close()
	for _, e := range seed {
		from := path.Clean(e.From)
		st, err := src.Lstat(from)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		b, err := fs.ReadFile(src.FS(), from)
		if err != nil {
			return fmt.Errorf("seed %s: %w", from, err)
		}
		out := filepath.Join(dst, filepath.FromSlash(from))
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(out, b, st.Mode().Perm()|0o400); err != nil {
			return err
		}
	}
	return nil
}

// withoutGitKeys drops baseline entries of the host .git, which older versions recorded:
// the agent no longer sees the host .git, so they are not harness any more.
func withoutGitKeys(b sandbox.Baseline) sandbox.Baseline {
	out := sandbox.Baseline{}
	for k, v := range b {
		if k != ".git" && !strings.HasPrefix(k, ".git/") {
			out[k] = v
		}
	}
	return out
}

// baselineFile keeps the accepted harness baseline across hac down (review C3): a sandbox that
// is down must not let the next up adopt changes nobody reviewed. Only up --accept-changes moves it.
const baselineFile = "baseline.json"

// loadBaseline returns the last accepted baseline, falling back to state.json of older versions.
func loadBaseline(stateDir string) (sandbox.Baseline, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, baselineFile))
	if errors.Is(err, fs.ErrNotExist) {
		st, err := loadState(stateDir)
		if err != nil || st == nil {
			return nil, err
		}
		return st.Baseline, nil
	}
	if err != nil {
		return nil, err
	}
	var bl sandbox.Baseline
	if err := json.Unmarshal(b, &bl); err != nil {
		return nil, fmt.Errorf("%s: %w", baselineFile, err)
	}
	return bl, nil
}

func loadState(stateDir string) (*State, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	return &s, json.Unmarshal(b, &s)
}

func up(ctx context.Context, dir string, d Deps, o upOpts, stdout, stderr io.Writer) (err error) {
	if d.UID == 0 {
		fmt.Fprintln(stderr, "hac up: refusing to run the agent as root: the agent user takes the host UID (0 here); run hac as a regular user")
		return exitError{2}
	}
	dk := d.Docker
	quiet := docker.IO{Stdout: stderr, Stderr: stderr}
	cmds := map[string][]string{}
	pr, err := prepare(dir, d, o, stdout, func(ref string) ([]string, error) {
		if err := dk.Run(ctx, quiet, "pull", ref); err != nil {
			return nil, fmt.Errorf("pull %s: %w", ref, err)
		}
		c, err := docker.ImageCommand(ctx, dk, ref)
		cmds[ref] = c
		return c, err
	})
	if err != nil {
		return step("prepare", err)
	}
	p, e := pr.paths, pr.r.Effective
	if err := checkDockerVersion(ctx, dk); err != nil {
		return step("docker", err)
	}

	prev, err := loadBaseline(p.state)
	if err != nil {
		return step("state", err)
	}
	if prev != nil {
		if changes := sandbox.Diff(withoutGitKeys(prev), pr.baseline); len(changes) > 0 {
			fmt.Fprintln(stdout, "harness paths changed since the last hac up (review them; the agent may have made them):")
			for _, c := range changes {
				fmt.Fprintf(stdout, "  %s %s\n", c.Kind, c.Path)
			}
			if !o.accept {
				fmt.Fprintln(stdout, "run hac up --accept-changes to accept them")
				return exitError{ExitViolations}
			}
		}
	}

	// accepted (no changes, or --accept-changes)
	if err := os.MkdirAll(p.state, 0o700); err != nil {
		return step("state", err)
	}
	if err := writeAtomic(filepath.Join(p.state, baselineFile), render.JSON(pr.baseline)); err != nil {
		return step("state", err)
	}
	// written only by mcp-harness and the Envoys (as the host user); bind sources must exist
	for _, dir := range []string{".hac/requests", ".hac/logs/proxy"} {
		if err := os.MkdirAll(filepath.Join(p.root, filepath.FromSlash(dir)), 0o755); err != nil {
			return step("state", err)
		}
	}
	if err := rotateProxyLogs(filepath.Join(p.root, ".hac", "logs", "proxy"), audit.DefaultMaxBytes); err != nil {
		return step("state", err)
	}

	// From here on the mounted inputs (render, secrets, PKI) are being replaced under a possibly
	// running sandbox. If up fails part way, stop the sandbox rather than leave it running on
	// half-replaced inputs (review C2): fail closed.
	defer func() {
		if err == nil {
			return
		}
		_ = dk.Run(ctx, quiet, docker.Compose(p.project, p.compose, "down")...)
		_ = os.Remove(filepath.Join(p.state, "state.json"))
		fmt.Fprintln(stderr, "hac up: failed after updating the sandbox inputs, so the sandbox was stopped; fix the error and run hac up again")
	}()

	// render, git skills, mount points
	if err := writeRender(p.render, pr.render, pr.snapshot); err != nil {
		return step("render", err)
	}
	for _, s := range pr.r.Expanded.Skills {
		if !spec.IsRemote(s) {
			continue
		}
		pin, ok := pr.l.Skills[s]
		if !ok {
			return violation(stdout, "skills.unlocked", s, "personal git skills are not supported yet; move it to harness.yaml and run hac lock")
		}
		url, _, err := lock.SplitGitRef(s)
		if err != nil {
			return step("skills", err)
		}
		for _, a := range sortedKeys(e.Agents) {
			dst := filepath.Join(p.render, a, filepath.FromSlash(skillsDirs[a]))
			if _, err := resolvers.Materialize(d.GitCache, url, pin.Commit, pin.SHA256, dst); err != nil {
				if strings.Contains(err.Error(), "already exists") {
					return violation(stdout, "skills.collision", s, err.Error())
				}
				return step("skills", err)
			}
		}
	}
	for _, a := range sortedKeys(e.Agents) {
		for _, mp := range sandbox.AgentConfigMounts[a] {
			full := filepath.Join(p.render, a, filepath.FromSlash(mp))
			if _, err := os.Stat(full); errors.Is(err, fs.ErrNotExist) && path.Ext(mp) == "" {
				if err := os.MkdirAll(full, 0o755); err != nil {
					return step("render", err)
				}
			}
		}
	}

	// host state: pki, secrets, ssh key
	if err := os.MkdirAll(p.state, 0o755); err != nil {
		return step("state", err)
	}
	if regs := pr.components[0].Registries; len(regs) > 0 {
		if err := ensurePKI(p, d, regs); err != nil {
			return step("pki", err)
		}
	}
	if err := writeSecrets(ctx, p, d, e, stdout); err != nil {
		return err
	}
	if err := writeAuth(ctx, p, d, e, stdout); err != nil {
		return err
	}
	if len(e.Services)+len(e.AppEnv)+len(e.AgentEnv)+len(e.Exec.Secrets) > 0 {
		if err := writeDevEnv(ctx, p, d, e, stdout); err != nil {
			return err
		}
	}
	pub, err := ensureSSHKey(p)
	if err != nil {
		return step("ssh", err)
	}
	if err := os.WriteFile(filepath.Join(p.state, "ssh", "authorized_keys"), pub, 0o644); err != nil {
		return step("ssh", err)
	}

	// generated files
	for rel, b := range pr.gen {
		full := filepath.Join(p.root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return step("write", err)
		}
		if err := os.WriteFile(full, b, 0o644); err != nil {
			return step("write", err)
		}
	}

	// docker
	if pr.localBuild {
		pipeR, pipeW := io.Pipe()
		go func() { pipeW.CloseWithError(pr.baseCtx.WriteTar(pipeW)) }()
		in := quiet
		in.Stdin = pipeR
		err := dk.Run(ctx, in, "build", "-f", pr.baseCtx.Dockerfile, "-t", pr.baseTag, "-")
		pipeR.Close()
		if err != nil {
			return step("build base", err)
		}
	}
	if pr.basePull != "" {
		if err := verifyBaseAttestation(ctx, d, pr.paths.root, e.Runtime, pr.basePull, stderr); err != nil {
			return step("base image attestation", err)
		}
		if err := dk.Run(ctx, quiet, "pull", pr.basePull); err != nil {
			msg := err.Error()
			if strings.Contains(msg, "unauthorized") || strings.Contains(msg, "denied") {
				err = fmt.Errorf("%w (docker login %s with a token that has read:packages)", err, strings.SplitN(pr.basePull, "/", 2)[0])
			}
			return step("pull base", err)
		}
	}
	if err := dk.Run(ctx, quiet, "pull", sandbox.EnvoyImage); err != nil {
		return step("pull", err)
	}
	if err := dk.Run(ctx, quiet, docker.Compose(p.project, p.compose, "build")...); err != nil {
		return step("build", err)
	}
	if err := ensureAuthVolumes(ctx, dk, e); err != nil {
		return step("auth volumes", err)
	}
	if err := cloneInit(ctx, dk, pr, d, stdout, stderr); err != nil {
		return step("clone", err)
	}
	if agentRunning(ctx, d, p) {
		repairCredLinks(ctx, d, p, e) // recreating the container would drop a login saved by rename
	}
	if len(e.Services) > 0 {
		if err := dk.Run(ctx, quiet, docker.Compose(p.project, p.compose, append([]string{"pull"}, sortedKeys(e.Services)...)...)...); err != nil {
			return step("pull services", err)
		}
	}
	if err := dk.Run(ctx, quiet, docker.Compose(p.project, p.compose, "up", "-d", "--wait", "--remove-orphans", "--force-recreate")...); err != nil {
		reportUnreadyServices(ctx, dk, p, e, stdout)
		return step("start", err)
	}
	port, err := sshPort(ctx, dk, p)
	if err != nil {
		return step("ssh", err)
	}
	hostKey, err := dk.Output(ctx, docker.Compose(p.project, p.compose, "exec", "-T", "agent", "cat", "/var/lib/hac-ssh/ssh_host_ed25519_key.pub")...)
	if err != nil {
		return step("ssh", err)
	}
	if err := writeSSHConfig(p, d, port, hostKey, o.sshConfig, stdout); err != nil {
		return step("ssh", err)
	}

	st := State{Project: p.project, LockHash: sha(pr.lockBytes), ComposeHash: sha(pr.gen[".hac/compose.yaml"]),
		Baseline: pr.baseline, LocalBuild: pr.localBuild, SSHPort: port, ImageCommands: cmds}
	if err := writeAtomic(filepath.Join(p.state, "state.json"), render.JSON(st)); err != nil {
		return step("state", err)
	}
	local := 0
	for _, l := range pr.r.Origin {
		if l == spec.LayerLocal {
			local++
		}
	}
	fmt.Fprintf(stdout, "sandbox %s is up\n  lock     %s\n  ssh      ssh %s\n  personal %d local: item(s)\n", p.project, st.LockHash, p.project, local)
	if len(e.AgentEnv) > 0 {
		_ = hostEvent(p.root, d, "agent_env", "agent started with dev secrets",
			map[string]any{"hac.agent_env": strings.Join(e.AgentEnv, ","), "hac.agent_env_sources": agentEnvSources(e)})
	}
	remindPending(p.root, stdout)
	autoFetch(ctx, p.root, d, stdout, stderr)
	authOrgWarnings(ctx, d, p, e, stderr)
	if pr.localBuild {
		fmt.Fprintln(stdout, "  runtime  local-build (not the CI image)")
	}
	return nil
}

// verifyBaseAttestation checks the base image's attestation when runtime.attest is set; a
// machine without gh, a login or a known repository gets a warning, not a failure (CI design §5.4).
func verifyBaseAttestation(ctx context.Context, d Deps, dir string, rt spec.Runtime, ref string, stderr io.Writer) error {
	if !rt.Attest || d.Attest == nil {
		return nil
	}
	repo := attestRepo(d, dir)
	if repo == "" {
		fmt.Fprintln(stderr, "warning: origin is not a github.com repository, attestation not checked")
		return nil
	}
	err := d.Attest(ctx, ref, repo)
	switch {
	case errors.Is(err, attest.ErrNoGH):
		fmt.Fprintln(stderr, "warning: gh not found, attestation not checked")
		return nil
	case errors.Is(err, attest.ErrUnavailable):
		fmt.Fprintf(stderr, "warning: %v; attestation not checked\n", err)
		return nil
	}
	return err
}

// seedMount is where clone-init sees the staged seed sources.
const seedMount = "/run/hac/seed"

// cloneInit creates the agent's clone in the workspace volume (once: an existing clone holds
// the agent's work and is left alone) by running hac clone-init in a one-shot agent container.
func cloneInit(ctx context.Context, dk docker.Runner, pr *prepared, d Deps, stdout, stderr io.Writer) error {
	p, e := pr.paths, pr.r.Effective
	branch, commit, err := hostHead(p.root)
	if err != nil {
		return err
	}
	seedDir := filepath.Join(p.state, "seed")
	if err := stageSeed(p.root, seedDir, e.Workspace.Seed); err != nil {
		return err
	}
	args := []string{"run", "--rm", "--no-deps", "-T", "--user", fmt.Sprintf("%d:%d", d.UID, d.GID),
		"-v", seedDir + ":" + seedMount + ":ro", "--entrypoint", "/usr/local/lib/hac/hac", "agent", "clone-init",
		"--dir", render.Workspace, "--host-repo", incontainer.HostRepoDir, "--branch", branch, "--commit", commit, "--seed-dir", seedMount}
	for _, s := range e.Workspace.Seed {
		args = append(args, "--seed-from", path.Clean(s.From), "--seed-to", path.Clean(s.To))
	}
	var out bytes.Buffer
	if err := dk.Run(ctx, docker.IO{Stdout: io.MultiWriter(stdout, &out), Stderr: stderr}, docker.Compose(p.project, p.compose, args...)...); err != nil {
		return err
	}
	return hostEvent(p.root, d, audit.CloneInit, "agent clone checked", map[string]any{
		"hac.clone.branch": branch, "hac.clone.commit": commit,
		"hac.clone.created": strings.Contains(out.String(), incontainer.CloneCreated),
	})
}

// skillsDirs is where each agent reads skills (git skills are materialized there).
var skillsDirs = map[string]string{claudecode.Agent: claudecode.SkillsDir, codex.Agent: codex.SkillsDir}

func ensurePKI(p sandboxPaths, d Deps, hosts []string) error {
	dir := filepath.Join(p.state, "pki")
	if old, err := sandbox.LoadPKI(os.DirFS(p.state), "pki"); err == nil && old.Covers(hosts, d.Now()) {
		keys, _ := filepath.Glob(filepath.Join(dir, "leaves", "*.key")) // 0644 before plan 4
		for _, k := range keys {
			if err := os.Chmod(k, 0o600); err != nil {
				return err
			}
		}
		return nil
	}
	pk, err := sandbox.NewPKI(d.Rand, d.Now(), p.project, hosts)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(dir, "leaves")); err != nil {
		return err
	}
	for name, b := range pk.Files() {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".key") { // Envoys run as the host user (plan 4)
			mode = 0o600
		}
		if err := os.WriteFile(full, b, mode); err != nil {
			return err
		}
		if err := os.Chmod(full, mode); err != nil {
			return err
		}
	}
	return nil
}

func ensureSSHKey(p sandboxPaths) ([]byte, error) {
	dir := filepath.Join(p.state, "ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, "id_ed25519")
	if b, err := os.ReadFile(keyPath + ".pub"); err == nil {
		return b, nil
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	blk, err := ssh.MarshalPrivateKey(priv, "hac sandbox "+p.project)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(blk), 0o600); err != nil {
		return nil, err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	b := ssh.MarshalAuthorizedKey(sp)
	return b, os.WriteFile(keyPath+".pub", b, 0o644)
}

func sshPort(ctx context.Context, dk docker.Runner, p sandboxPaths) (int, error) {
	out, err := dk.Output(ctx, docker.Compose(p.project, p.compose, "port", sandbox.SSHRelayService, "2222")...)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(strings.Split(strings.TrimSpace(string(out)), "\n")[0])
	i := strings.LastIndexByte(s, ':')
	port, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return 0, fmt.Errorf("unexpected port %q", s)
	}
	return port, nil
}

const sshInclude = "Include ~/.config/hac/ssh/config.d/*\n"

func sshEntryPath(d Deps, project string) string {
	return filepath.Join(d.Home, ".config", "hac", "ssh", "config.d", project)
}

func writeSSHConfig(p sandboxPaths, d Deps, port int, hostKey []byte, addInclude bool, stdout io.Writer) error {
	f := strings.Fields(string(hostKey))
	if len(f) < 2 {
		return fmt.Errorf("unexpected host key %q", hostKey)
	}
	kh := filepath.Join(p.state, "ssh", "known_hosts")
	if err := os.WriteFile(kh, []byte(fmt.Sprintf("[127.0.0.1]:%d %s %s\n", port, f[0], f[1])), 0o644); err != nil {
		return err
	}
	entry := fmt.Sprintf("# %s\nHost %s\n  HostName 127.0.0.1\n  Port %d\n  User agent\n  IdentityFile %s\n  IdentitiesOnly yes\n  UserKnownHostsFile %s\n  StrictHostKeyChecking yes\n",
		render.GeneratedHeader, p.project, port, filepath.Join(p.state, "ssh", "id_ed25519"), kh)
	ep := sshEntryPath(d, p.project)
	if err := os.MkdirAll(filepath.Dir(ep), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(ep, []byte(entry), 0o644); err != nil {
		return err
	}
	return sshInclusion(d, ep, p.project, addInclude, stdout)
}

// sshDeclined marks that the user said no to the Include line, so hac up stops asking.
func sshDeclined(d Deps) string { return filepath.Join(d.Home, ".config", "hac", "ssh", "no-include") }

// sshInclusion adds the Include line for hac's entries to ~/.ssh/config only with the
// user's consent: --ssh-config, or yes to a question in a terminal (asked until answered no).
// Otherwise it says how to reach the sandbox without it.
func sshInclusion(d Deps, entry, project string, add bool, stdout io.Writer) error {
	cfg := filepath.Join(d.Home, ".ssh", "config")
	old, err := os.ReadFile(cfg)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if strings.Contains(string(old), strings.TrimSpace(sshInclude)) {
		return nil
	}
	line := strings.TrimSpace(sshInclude)
	if !add {
		if _, err := os.Stat(sshDeclined(d)); err == nil || !d.TTY || d.Stdin == nil {
			fmt.Fprintf(stdout, "ssh (Claude Desktop, IDEs): ssh -F %s %s, or add %q to %s (hac up --ssh-config does it)\n", entry, project, line, cfg)
			return nil
		}
		fmt.Fprintf(stdout, "add %q to the top of %s, so Claude Desktop and ssh reach the sandbox as host %q? [y/N] ", line, cfg, project)
		var answer string
		fmt.Fscanln(d.Stdin, &answer)
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintf(stdout, "left %s unchanged; hac up will not ask again (hac up --ssh-config adds the line)\n", cfg)
			return os.WriteFile(sshDeclined(d), nil, 0o644)
		}
	}
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		return err
	}
	if len(old) > 0 {
		if err := os.WriteFile(cfg+".hac-bak", old, 0o600); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "added %q to the top of %s (backup: %s.hac-bak)\n", line, cfg, cfg)
	return os.WriteFile(cfg, append([]byte(sshInclude), old...), 0o600)
}
