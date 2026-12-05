package incontainer

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// ProtectPaths is the PreToolUse hook that refuses edits of harness paths (spec §7.1).
// The read-only mounts are the boundary; this tells the agent why and what to do instead.
// Exit 2 with the reason on stderr blocks the tool call; unreadable input fails closed.
// A refusal is journaled as tool.denied through post (fail-open; post may be nil).
func ProtectPaths(stdin io.Reader, stderr io.Writer, post func(audit.Event) error) int {
	var in struct {
		ToolName  string `json:"tool_name"`
		ToolInput struct {
			Command  *string `json:"command"`
			FilePath string  `json:"file_path"`
			Notebook string  `json:"notebook_path"`
		} `json:"tool_input"`
	}
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		fmt.Fprintln(stderr, "hac: protect-paths could not read the hook input:", err)
		return 2
	}
	var paths []string
	switch {
	case in.ToolName == "apply_patch":
		if in.ToolInput.Command == nil {
			fmt.Fprintln(stderr, "hac: protect-paths: apply_patch input has no command")
			return 2
		}
		for _, l := range strings.Split(*in.ToolInput.Command, "\n") {
			for _, p := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
				if rest, ok := strings.CutPrefix(l, p); ok {
					paths = append(paths, strings.TrimSpace(rest))
				}
			}
		}
	case in.ToolInput.FilePath != "":
		paths = append(paths, in.ToolInput.FilePath)
	case in.ToolInput.Notebook != "":
		paths = append(paths, in.ToolInput.Notebook)
	}
	for _, p := range paths {
		if rel, ok := workspaceRel(p); ok && protected(rel) {
			if post != nil {
				e := event(audit.ToolDenied, "harness path is read-only", map[string]any{"hac.tool": in.ToolName, "hac.path": rel,
					"hac.agent": os.Getenv("HAC_AGENT"), "hac.session": os.Getenv("HAC_SESSION")})
				e.Severity = "WARN"
				_ = post(e)
			}
			fmt.Fprintf(stderr, "hac: %s is part of the harness and read-only in the sandbox; ask for a harness change with the harness MCP tool request_change\n", rel)
			return 2
		}
	}
	return 0
}

// workspaceRel maps an absolute or /workspace-relative path to a repository path.
func workspaceRel(p string) (string, bool) {
	if !path.IsAbs(p) {
		p = path.Join(render.Workspace, p)
	}
	p = path.Clean(p)
	rel, ok := strings.CutPrefix(p, render.Workspace+"/")
	return rel, ok
}

func protected(rel string) bool {
	for _, pat := range render.ProtectedPaths {
		if ok, _ := doublestar.Match(pat, rel); ok {
			return true
		}
	}
	return false
}
