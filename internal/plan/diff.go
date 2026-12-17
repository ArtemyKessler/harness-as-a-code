package plan

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// Change is one difference between two snapshots.
type Change struct {
	Kind  string `json:"kind"` // added | removed | changed
	Key   string `json:"key"`
	Old   string `json:"old,omitempty"`
	New   string `json:"new,omitempty"`
	Local bool   `json:"local"`
}

func itoa(n int) string { return strconv.Itoa(n) }

// Diff lists changes from old to new, sorted by key.
func Diff(old, new Snapshot) []Change {
	a, b := flatten(old), flatten(new)
	isLocal := func(k string) bool { return slices.Contains(new.Local, k) || slices.Contains(old.Local, k) }
	var cs []Change
	for k, nv := range b {
		ov, ok := a[k]
		switch {
		case !ok:
			cs = append(cs, Change{Kind: "added", Key: k, New: nv, Local: isLocal(k)})
		case ov != nv:
			cs = append(cs, Change{Kind: "changed", Key: k, Old: ov, New: nv, Local: isLocal(k)})
		}
	}
	for k, ov := range a {
		if _, ok := b[k]; !ok {
			cs = append(cs, Change{Kind: "removed", Key: k, Old: ov, Local: isLocal(k)})
		}
	}
	slices.SortFunc(cs, func(x, y Change) int {
		if x.Key < y.Key {
			return -1
		}
		if x.Key > y.Key {
			return 1
		}
		return 0
	})
	return cs
}

var marks = map[string]string{"added": "+", "removed": "-", "changed": "~"}

// FormatText prints a human-readable plan.
func FormatText(w io.Writer, changes []Change, s Snapshot) {
	if len(changes) == 0 {
		fmt.Fprintln(w, "No changes.")
	}
	for _, c := range changes {
		prefix := ""
		if c.Local {
			prefix = "local: "
		}
		line := fmt.Sprintf("%s%s %s", prefix, marks[c.Kind], c.Key)
		switch c.Kind {
		case "added":
			if c.New != "" {
				line += " = " + c.New
			}
		case "removed":
			if c.Old != "" {
				line += " (was " + c.Old + ")"
			}
		case "changed":
			line += ": " + c.Old + " -> " + c.New
		}
		fmt.Fprintln(w, line)
	}
	if len(s.AgentEnv) > 0 {
		fmt.Fprintf(w, "warning: agent_env: %s are real secrets visible to the agent: dev accounts only, revocable\n", strings.Join(s.AgentEnv, ", "))
	}
	if len(s.ExecSecrets) > 0 {
		fmt.Fprintf(w, "note: exec.secrets %s reach only hac exec --secrets, never the agent\n", strings.Join(s.ExecSecrets, ", "))
	}
	for _, wr := range s.Warnings {
		fmt.Fprintf(w, "warning: %s: %s: %s\n", wr.Agent, wr.Feature, wr.Msg)
	}
}

// FormatJSON prints the plan for CI.
func FormatJSON(w io.Writer, changes []Change, s Snapshot) error {
	if changes == nil {
		changes = []Change{}
	}
	b, err := json.MarshalIndent(struct {
		Changes  []Change `json:"changes"`
		Snapshot Snapshot `json:"snapshot"`
	}{changes, s}, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// FormatJSONWithBase is FormatJSON plus the base the snapshot was compared with (hac ci plan).
func FormatJSONWithBase(w io.Writer, changes []Change, s Snapshot, base string) error {
	if changes == nil {
		changes = []Change{}
	}
	b, err := json.MarshalIndent(struct {
		Base     string   `json:"base"`
		Changes  []Change `json:"changes"`
		Snapshot Snapshot `json:"snapshot"`
	}{base, changes, s}, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}
