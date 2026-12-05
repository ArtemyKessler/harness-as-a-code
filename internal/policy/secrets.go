package policy

import "regexp"

// secretPatterns match common credential formats that must never appear in harness files.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`ghp_[A-Za-z0-9]{36}`),
	regexp.MustCompile(`github_pat_\w{20,}`),
	regexp.MustCompile(`sk-ant-[\w-]{20,}`),
	regexp.MustCompile(`sk-(proj-)?[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`xox[baprs]-[\w-]{10,}`),
}

func containsSecret(b []byte) bool {
	for _, re := range secretPatterns {
		if re.Match(b) {
			return true
		}
	}
	return false
}
