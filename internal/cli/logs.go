package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

type logLine struct {
	e   audit.Event
	raw []byte // OTel line as written (nil for normalized proxy lines)
	res audit.Resource
}

// readJournal reads the service, host and proxy journals of a worktree.
func readJournal(dir string) (lines []logLine, malformed int, err error) {
	logs := filepath.Join(dir, ".hac", "logs")
	own, _ := filepath.Glob(filepath.Join(logs, "*.jsonl"))
	proxy, _ := filepath.Glob(filepath.Join(logs, "proxy", "*.jsonl"))
	read := func(p string, each func([]byte)) error {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		r := bufio.NewReaderSize(f, 64<<10)
		for {
			l, err := r.ReadBytes('\n')
			if l = bytes.TrimSpace(l); len(l) > 0 {
				each(l)
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
	for _, p := range own {
		if err := read(p, func(l []byte) {
			e, res, perr := audit.Parse(l)
			if perr != nil {
				malformed++
				return
			}
			lines = append(lines, logLine{e: e, raw: slices.Clone(l), res: res})
		}); err != nil {
			return nil, 0, err
		}
	}
	for _, p := range proxy {
		svc := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if err := read(p, func(l []byte) {
			e, ok := audit.NormalizeEnvoy(l, svc)
			if !ok {
				malformed++
				return
			}
			lines = append(lines, logLine{e: e})
		}); err != nil {
			return nil, 0, err
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].e.Time.Before(lines[j].e.Time) })
	return lines, malformed, nil
}

func parseSince(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--since %q: want a duration (2h) or an RFC 3339 time", s)
}

func formatLogLine(e audit.Event) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s %s %s", e.Time.UTC().Format(time.RFC3339), e.Source(), e.Event(), e.Body)
	keys := make([]string, 0, len(e.Attributes))
	for k := range e.Attributes {
		if k != "hac.event" && k != "hac.source" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if v := fmt.Sprint(e.Attributes[k]); v != "" {
			fmt.Fprintf(&b, " %s=%s", k, strings.ReplaceAll(v, "\n", `\n`))
		}
	}
	return requests.Sanitize(b.String())
}

func addLogs(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	var since, session string
	var events []string
	var asJSON bool
	cmd := &cobra.Command{
		Use: "logs", Short: "Show the session journal: tool calls, denials, requests, proxy decisions",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			from, err := parseSince(since, d.now())
			if err != nil {
				return err
			}
			lines, malformed, err := readJournal(*dir)
			if err != nil {
				return err
			}
			for _, l := range lines {
				e := l.e
				if !from.IsZero() && e.Time.Before(from) {
					continue
				}
				if len(events) > 0 && !slices.Contains(events, e.Event()) {
					continue
				}
				if session != "" && e.Attributes["hac.session"] != session && e.Attributes["hac.agent_session"] != session {
					continue
				}
				switch {
				case asJSON && l.raw != nil:
					fmt.Fprintln(stdout, requests.Sanitize(string(l.raw)))
				case asJSON:
					fmt.Fprint(stdout, requests.Sanitize(string(e.MarshalOTel(l.res))))
				default:
					fmt.Fprintln(stdout, formatLogLine(e))
				}
			}
			if malformed > 0 {
				fmt.Fprintf(stderr, "%d malformed lines skipped\n", malformed)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "only events after a duration ago (2h) or an RFC 3339 time")
	cmd.Flags().StringArrayVar(&events, "event", nil, "only these events (repeatable)")
	cmd.Flags().StringVar(&session, "session", "", "only this session (hac or agent session id)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "OpenTelemetry JSON lines")
	root.AddCommand(cmd)
}

// remindPending prints how many change requests wait for a human, if any.
func remindPending(dir string, w io.Writer) {
	list, err := requests.Store{Dir: requestsDir(dir)}.List()
	if err != nil {
		return
	}
	n := 0
	for _, r := range list {
		if r.Status == requests.StatusPending {
			n++
		}
	}
	if n > 0 {
		fmt.Fprintf(w, "%d pending harness change requests: hac requests\n", n)
	}
}
