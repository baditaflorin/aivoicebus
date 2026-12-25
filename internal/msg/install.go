package msg

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// InstallCond is the condition under which "install TOOL VERSION" is done: this program's own release for
// aivoicebus, else the tool's version.
func InstallCond(tool, version string) (Cond, error) {
	tool, version = strings.ToLower(strings.TrimSpace(tool)), strings.TrimPrefix(strings.TrimSpace(version), "v")
	s := CondTool + ":" + tool + ">=" + version
	if tool == ToolAiVoiceBus {
		s = "release>=" + version
	}
	c, err := ParseCond(s)
	if err != nil {
		return Cond{}, fmt.Errorf("--install %q %q: a tool is one word, such as gh, and a version numbers, such as 2.50.0 (aivoicebus takes three)", tool, version)
	}
	return c, nil
}

// InstallText is what a task built from --install asks, in words.
func InstallText(tool, version string) string {
	return fmt.Sprintf("Install or update %s to %s or newer.", strings.ToLower(strings.TrimSpace(tool)), strings.TrimPrefix(strings.TrimSpace(version), "v"))
}

var (
	// a package manager's own install command, naming the package
	installCmdRe = regexp.MustCompile(`(?i)\b(?:brew (?:install|upgrade)|apt(?:-get)? (?:-y )?install(?: -y)?|npm (?:i|install|update) -g|pipx? install(?: -U| --upgrade)?|cargo install|uv tool (?:install|upgrade))\s+([a-z0-9][a-z0-9._+-]{0,39})`)
	setupCmdRe   = regexp.MustCompile(`(?i)\baivoicebus setup\b`)
)

// InstallHint is the condition a task that reads as an install or update could carry, as the flags to add,
// or "". It goes by shape, not by words such as "please update": a tool that can be checked (extra names
// those this machine added) followed by a version, an install command, or `aivoicebus setup`.
func InstallHint(text string, extra []string) string {
	names := append(slices.Collect(maps.Keys(ToolCommands)), ToolAiVoiceBus, ToolFleetGuard)
	names = append(names, extra...)
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for i := range names {
		names[i] = regexp.QuoteMeta(names[i])
	}
	versioned := regexp.MustCompile(`(?i)(?:^|[^a-z0-9._/-])(` + strings.Join(names, "|") + `)\s+(?:(?:to|version|at least|>=)\s+)*v?([0-9]+\.[0-9]+(?:\.[0-9]+)?)\b`)
	if g := versioned.FindStringSubmatch(text); g != nil {
		if _, err := InstallCond(g[1], g[2]); err == nil {
			return "--install " + strings.ToLower(g[1]) + " " + g[2]
		}
	}
	if g := installCmdRe.FindStringSubmatch(text); g != nil {
		return "--install " + strings.ToLower(strings.TrimRight(g[1], ".")) + " VERSION"
	}
	if setupCmdRe.MatchString(text) {
		return "--done-when hook:claude"
	}
	return ""
}
