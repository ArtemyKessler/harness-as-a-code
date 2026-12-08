package importer

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// ComposeFiles are the project compose files import looks at, first found wins.
var ComposeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// EnvExamples are the documented env templates import reads (never .env itself).
var EnvExamples = []string{".env.example", ".env.sample", ".env.template"}

// ServicePort is a service and the container port a host port was published from.
type ServicePort struct {
	Service string
	Port    int
}

// ComposeDraft is the services: draft taken from the project's compose file (dev services design §6).
type ComposeDraft struct {
	File      string
	Services  map[string]spec.Service
	Generated []string
	Published map[int]ServicePort // host port → service, container port
}

type composeFile struct {
	Services map[string]struct {
		Image       string      `yaml:"image"`
		Build       yaml.Node   `yaml:"build"`
		Environment yaml.Node   `yaml:"environment"`
		Ports       []yaml.Node `yaml:"ports"`
		Volumes     []yaml.Node `yaml:"volumes"`
		Healthcheck struct {
			Test yaml.Node `yaml:"test"`
		} `yaml:"healthcheck"`
		Privileged bool     `yaml:"privileged"`
		CapAdd     []string `yaml:"cap_add"`
	} `yaml:"services"`
}

var genSafe = regexp.MustCompile(`[^a-z0-9_]+`)

func genName(parts ...string) string {
	return strings.Trim(genSafe.ReplaceAllString(strings.ToLower(strings.Join(parts, "_")), "_"), "_")
}

// composeEnv reads environment: as a map or a list of K=V.
func composeEnv(n yaml.Node) map[string]string {
	out := map[string]string{}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			out[n.Content[i].Value] = n.Content[i+1].Value
		}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			k, v, _ := strings.Cut(c.Value, "=")
			out[k] = v
		}
	}
	return out
}

// ReadCompose drafts sandbox services from the project's compose file; what cannot be carried
// over (ports, builds, host mounts, privileges) becomes notes.
func ReadCompose(repo fs.FS) (ComposeDraft, []Note) {
	cd := ComposeDraft{Services: map[string]spec.Service{}, Published: map[int]ServicePort{}}
	var notes []Note
	var b []byte
	for _, f := range ComposeFiles {
		if data, err := fs.ReadFile(repo, f); err == nil {
			cd.File, b = f, data
			break
		}
	}
	if cd.File == "" {
		return cd, nil
	}
	var cf composeFile
	if err := yaml.Unmarshal(b, &cf); err != nil {
		return cd, []Note{{Origin: Origin{File: cd.File}, Text: fmt.Sprintf("%s не прочитан: %v", cd.File, err)}}
	}
	names := make([]string, 0, len(cf.Services))
	for n := range cf.Services {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, name := range names {
		c := cf.Services[name]
		o := Origin{File: cd.File, Key: name}
		note := func(text string) { notes = append(notes, Note{Origin: o, Text: text}) }
		if c.Image == "" {
			note(fmt.Sprintf("сервис %s собирается из исходников (нет image): в песочницу переносятся только готовые образы; это, скорее всего, само приложение, его запускает агент", name))
			continue
		}
		svcName := strings.ToLower(genSafe.ReplaceAllString(name, "-"))
		s := spec.Service{Image: c.Image, Env: map[string]string{}}
		env := composeEnv(c.Environment)
		for _, k := range sortedKeys(env) {
			v := env[k]
			switch {
			case policy.SecretEnvName(k):
				g := genName(svcName, k)
				cd.Generated = append(cd.Generated, g)
				s.Env[k] = "${gen." + g + "}"
			case strings.Contains(v, "$"):
				note(fmt.Sprintf("сервис %s: переменная %s берётся из окружения хоста; задайте значение в services.%s.env", name, k, svcName))
			default:
				s.Env[k] = v
			}
		}
		for _, t := range healthTest(c.Healthcheck.Test) {
			s.Ready = append(s.Ready, t)
		}
		for _, v := range c.Volumes {
			src, target, named := composeVolume(v)
			if named && s.Data == "" {
				s.Data = target
				continue
			}
			note(fmt.Sprintf("сервис %s: том %s не переносится (в песочнице нет монтирований с хоста; данные — только data)", name, src))
		}
		for _, p := range c.Ports {
			host, cont := composePort(p)
			if host == 0 || cont == 0 {
				note(fmt.Sprintf("сервис %s: ports %q не разобран", name, p.Value))
				continue
			}
			cd.Published[host] = ServicePort{Service: svcName, Port: cont}
			if host == 2222 {
				note(fmt.Sprintf("сервис %s: порт 2222 занят hac, проброс не добавлен", name))
				continue
			}
			s.Forward = append(s.Forward, fmt.Sprintf("%d:%d", host, cont))
		}
		if len(c.Ports) > 0 {
			note(fmt.Sprintf("сервис %s: ports на хост в песочнице не публикуются; приложению нужен адрес %s:<порт> (app_env), а forward оставлен для кода с зашитым 127.0.0.1", name, svcName))
		}
		if c.Privileged || len(c.CapAdd) > 0 {
			note(fmt.Sprintf("сервис %s: privileged/cap_add не переносятся", name))
		}
		if len(s.Env) == 0 {
			s.Env = nil
		}
		cd.Services[svcName] = s
	}
	return cd, notes
}

func healthTest(n yaml.Node) []string {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value != "" {
			return []string{"sh", "-c", n.Value}
		}
	case yaml.SequenceNode:
		var vs []string
		for _, c := range n.Content {
			vs = append(vs, c.Value)
		}
		if len(vs) == 0 {
			return nil
		}
		switch vs[0] {
		case "CMD":
			return vs[1:]
		case "CMD-SHELL":
			return []string{"sh", "-c", strings.Join(vs[1:], " ")}
		}
	}
	return nil
}

// composeVolume returns the source, the target and whether the source is a named volume.
func composeVolume(n yaml.Node) (src, target string, named bool) {
	if n.Kind == yaml.MappingNode {
		m := composeEnv(n)
		return m["source"], m["target"], m["type"] == "volume" && m["source"] != ""
	}
	parts := strings.Split(n.Value, ":")
	if len(parts) < 2 {
		return n.Value, "", false
	}
	src, target = parts[0], parts[1]
	return src, target, !strings.ContainsAny(src[:1], "./~$")
}

// composePort returns the published host port and the container port.
func composePort(n yaml.Node) (int, int) {
	if n.Kind == yaml.MappingNode {
		m := composeEnv(n)
		h, _ := strconv.Atoi(m["published"])
		c, _ := strconv.Atoi(m["target"])
		return h, c
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(n.Value, "/tcp"), "/udp"), ":")
	if len(parts) < 2 {
		return 0, 0
	}
	h, _ := strconv.Atoi(parts[len(parts)-2])
	c, _ := strconv.Atoi(parts[len(parts)-1])
	return h, c
}

// SuggestEnv sorts the keys of an env template: a URL to a port the compose file publishes on
// localhost becomes app_env on the sandbox service with a generated password; every other key
// becomes a note for the human (agent_env or exec.secrets). Values are never quoted back.
func SuggestEnv(file string, example []byte, cd ComposeDraft) (map[string]string, []string, []Note) {
	app := map[string]string{}
	var gen []string
	var notes []Note
	sc := bufio.NewScanner(bytes.NewReader(example))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		o := Origin{File: file, Key: k}
		if u, err := url.Parse(v); err == nil && u.Scheme != "" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
			port, _ := strconv.Atoi(u.Port())
			if sp, ok := cd.Published[port]; ok {
				auth := ""
				if u.User != nil {
					g := genName(k)
					gen = append(gen, g)
					auth = u.User.Username() + ":${gen." + g + "}@"
				}
				rest := u.EscapedPath()
				if u.RawQuery != "" {
					rest += "?" + u.RawQuery
				}
				app[k] = fmt.Sprintf("%s://%s%s:%d%s", u.Scheme, auth, sp.Service, sp.Port, rest)
				continue
			}
		}
		where := "exec.secrets (только для разовых команд через hac exec --secrets)"
		if policy.SecretEnvName(k) {
			where = "agent_env (dev-ключ, нужен в обычной работе) или exec.secrets (только разовые команды)"
		}
		notes = append(notes, Note{Origin: o, Text: fmt.Sprintf("%s: решите сами — %s, либо не нужен в песочнице", k, where)})
	}
	return app, gen, notes
}
