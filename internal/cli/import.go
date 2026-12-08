package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing/fstest"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/importer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// termAsker asks in the terminal: numbered options on stderr, a number (or empty for the default) on stdin.
type termAsker struct {
	in  *bufio.Reader
	out io.Writer
}

func (a termAsker) Choose(q string, opts []string, def int) int {
	fmt.Fprintln(a.out, q)
	for i, o := range opts {
		mark := ""
		if i == def {
			mark = " (по умолчанию)"
		}
		fmt.Fprintf(a.out, "  %d) %s%s\n", i+1, o, mark)
	}
	fmt.Fprint(a.out, "> ")
	line, _ := a.in.ReadString('\n')
	if n, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && n >= 1 && n <= len(opts) {
		return n - 1
	}
	return def
}

type importOpts struct {
	home                           string
	force, nonInteractive, offline bool
}

// inertSources are agent configs that no longer act inside the sandbox (§5.5).
var inertSources = []string{".mcp.json", ".claude/settings.json", ".claude/settings.local.json", ".codex/config.toml", ".codex/hooks.json"}

func addImport(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	var o importOpts
	c := &cobra.Command{
		Use:   "import",
		Short: "Draft harness.yaml and harness.local.yaml from existing Claude Code and Codex configs",
		Args:  cobra.NoArgs,
		RunE:  func(c *cobra.Command, _ []string) error { return runImportCmd(c.Context(), *dir, d, o, stdout, stderr) },
	}
	c.Flags().StringVar(&o.home, "home", "", "home directory with the user's agent configs (default: yours)")
	c.Flags().BoolVar(&o.force, "force", false, "harness.yaml exists: write harness.import.yaml and harness.local.import.yaml instead")
	c.Flags().BoolVar(&o.nonInteractive, "non-interactive", false, "ask nothing: take every default and list the rest in the report")
	c.Flags().BoolVar(&o.offline, "offline", false, "do not read package metadata from registries")
	root.AddCommand(c)
}

func runImportCmd(ctx context.Context, dir string, d Deps, o importOpts, stdout, stderr io.Writer) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	teamName, localName := "harness.yaml", "harness.local.yaml"
	_, teamErr := os.Stat(filepath.Join(abs, teamName))
	_, localErr := os.Stat(filepath.Join(abs, localName))
	if teamErr == nil || localErr == nil {
		existing := "harness.yaml"
		if teamErr != nil {
			existing = "harness.local.yaml"
		}
		if !o.force {
			return fail(stderr, "%s already exists: hac import writes only new drafts; pass --force to write harness.import.yaml and harness.local.import.yaml beside it", existing)
		}
		teamName, localName = "harness.import.yaml", "harness.local.import.yaml"
	}
	home := o.home
	if home == "" {
		home = d.Home
	}
	var homeFS fs.FS
	if home != "" {
		homeFS = os.DirFS(home)
	}
	var ask importer.Asker = importer.Defaults{}
	interactive := d.TTY && d.Stdin != nil && !o.nonInteractive
	if interactive {
		ask = termAsker{in: bufio.NewReader(d.Stdin), out: stderr}
	}
	var reg importer.Registry = importer.Offline{}
	if !o.offline && d.ImportRegistry != nil {
		reg = d.ImportRegistry
	}
	repoPath := abs
	if e, err := filepath.EvalSymlinks(abs); err == nil {
		repoPath = e
	}
	repoFS := os.DirFS(abs)

	src := importer.Read(repoFS, homeFS, repoPath)
	notes := slices.Clone(src.Problems)
	var ts []importer.Translated
	for _, s := range src.Servers {
		ts = append(ts, importer.Translate(s))
	}
	m := importer.Merge(ts, ask)
	notes = append(notes, m.Notes...)
	run := func(name string, args ...string) ([]byte, error) {
		if d.HostCmd == nil {
			return nil, errors.New("no host commands")
		}
		return d.HostCmd(ctx, name, args...)
	}
	versions, vn := importer.HostAgentVersions(run, reg)
	notes = append(notes, vn...)
	servers, pn := importer.PinVersions(m.Servers, reg)
	notes = append(notes, pn...)
	settings := importer.ConvertSettings(src, servers, repoFS, versions)
	notes = append(notes, settings.Notes...)

	files, gitErr := untrackedFiles(abs)
	if gitErr != nil {
		notes = append(notes, importer.Note{Text: "неотслеживаемые файлы не проверены: " + gitErr.Error()})
	}
	seed, sn := importer.ChooseSeed(importer.Untracked(files, nil), ask, interactive)
	notes = append(notes, sn...)

	in := importer.Inputs{Servers: servers, Settings: settings, Seed: seed, Copy: map[string][]byte{}}
	// sandbox services from the project's compose file, app_env from its env template (dev services design §6)
	cd, cn := importer.ReadCompose(repoFS)
	notes = append(notes, cn...)
	in.Compose = cd
	for _, f := range importer.EnvExamples {
		if b, err := fs.ReadFile(repoFS, f); err == nil {
			app, gen, en := importer.SuggestEnv(f, b, cd)
			in.AppEnv, in.Generated, in.EnvFile = app, gen, f
			notes = append(notes, en...)
			break
		}
	}
	for _, pf := range src.Instructions {
		if !interactive {
			notes = append(notes, importer.Note{Text: fmt.Sprintf("%s (личные %s) не скопирован: запустите import в терминале, чтобы подключить его в личном слое", pf.Path, pf.Kind)})
			continue
		}
		q := fmt.Sprintf("Скопировать %s в harness/local/ и подключить в личном слое?", pf.Path)
		if ask.Choose(q, []string{"скопировать", "пропустить"}, 1) != 0 {
			continue
		}
		if err := copyHome(homeFS, pf.Path, in.Copy); err != nil {
			notes = append(notes, importer.Note{Text: fmt.Sprintf("%s не скопирован: %v", pf.Path, err)})
			continue
		}
		in.Personal = append(in.Personal, pf)
	}

	draft, err := importer.Build(in)
	if err != nil {
		return err
	}
	notes = append(notes, draft.Notes...)

	// never overwrite a file import did not write before
	for p, b := range draft.Files {
		if old, err := os.ReadFile(filepath.Join(abs, filepath.FromSlash(p))); err == nil && string(old) != string(b) {
			return fail(stderr, "%s already exists with other content: move it away or merge by hand, then run hac import again", p)
		}
	}
	write := func(rel string, b []byte, mode os.FileMode) error {
		p := filepath.Join(abs, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := writeAtomic(p, b); err != nil {
			return err
		}
		return os.Chmod(p, mode)
	}
	if err := write(teamName, draft.Team, 0o644); err != nil {
		return err
	}
	if err := write(localName, draft.Local, 0o644); err != nil {
		return err
	}
	for _, p := range sortedKeys(draft.Files) {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(p, ".sh") && strings.Contains(p, "/hooks/") {
			mode = 0o755
		}
		if err := write(p, draft.Files[p], mode); err != nil {
			return err
		}
	}
	ignore := []string{"harness.local.yaml", "harness/local/", importer.ReportFile}
	if localName != "harness.local.yaml" {
		ignore = append(ignore, localName)
	}
	if err := appendGitignore(abs, ignore); err != nil {
		return err
	}

	vfs, err := draftFS(abs, teamName, localName, draft)
	if err != nil {
		return err
	}
	var vs []spec.Violation
	if _, rvs, err := policy.Resolve(vfs); err != nil {
		vs = []spec.Violation{{Rule: "load", Path: teamName, Msg: err.Error()}}
	} else {
		vs = rvs
	}
	var inert []string
	for _, f := range inertSources {
		if _, err := os.Stat(filepath.Join(abs, f)); err == nil {
			inert = append(inert, f)
		}
	}
	rep := importer.NewReport(importer.ReportInput{Servers: servers, Notes: notes, Violations: vs, Inert: inert})
	if err := write(importer.ReportFile, rep.Markdown(), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "черновики: %s, %s\n", teamName, localName)
	fmt.Fprint(stdout, rep.Summary())
	fmt.Fprintf(stdout, "отчёт: %s\n", importer.ReportFile)
	return nil
}

// untrackedFiles lists untracked and ignored files (git ls-files, no shell).
func untrackedFiles(dir string) ([]string, error) {
	var all []string
	for _, args := range [][]string{{"ls-files", "--others", "--exclude-standard"}, {"ls-files", "--others", "--ignored", "--exclude-standard"}} {
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := c.Output()
		if err != nil {
			return nil, fmt.Errorf("git ls-files: %w", err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l != "" && !slices.Contains(all, l) {
				all = append(all, l)
			}
		}
	}
	slices.Sort(all)
	return all, nil
}

// copyHome reads a ~/ file, or every file of a ~/ directory, into dst.
func copyHome(home fs.FS, p string, dst map[string][]byte) error {
	if home == nil {
		return errors.New("no home directory")
	}
	rel := strings.TrimPrefix(p, "~/")
	return fs.WalkDir(home, rel, func(q string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.Type()&fs.ModeSymlink != 0 || de.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(home, q)
		if err != nil {
			return err
		}
		dst["~/"+q] = b
		return nil
	})
}

func appendGitignore(dir string, lines []string) error {
	gi := filepath.Join(dir, ".gitignore")
	existing, _ := os.ReadFile(gi)
	have := strings.Split(string(existing), "\n")
	var add []string
	for _, l := range lines {
		if !slices.Contains(have, l) {
			add = append(add, l)
		}
	}
	if len(add) == 0 {
		return nil
	}
	prefix := ""
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		prefix = "\n"
	}
	f, err := os.OpenFile(gi, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(prefix + strings.Join(add, "\n") + "\n")
	return err
}

// draftFS is the repository as validate would see it with the drafts at their normal names.
func draftFS(dir, teamName, localName string, d importer.Draft) (fs.FS, error) {
	if teamName == "harness.yaml" {
		return os.DirFS(dir), nil
	}
	m := fstest.MapFS{"harness.yaml": {Data: d.Team}, "harness.local.yaml": {Data: d.Local}}
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if de.IsDir() {
			if rel == ".git" || rel == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "harness.yaml" || rel == "harness.local.yaml" || path.Base(rel) == ".DS_Store" {
			return nil
		}
		info, err := de.Info()
		if err != nil || info.Size() > 1<<20 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		m[rel] = &fstest.MapFile{Data: b, Mode: info.Mode()}
		return nil
	})
	return m, err
}
