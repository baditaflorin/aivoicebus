package agentcfg

import (
	"html"
	"os"
	"strings"
)

// The listener (`aivoicebus listen install`) is a launchd user agent that taps the Mac's trackpad for mail as
// it arrives, with no session open. Unlike the hooks it is opt-in and `setup` never installs it: the person
// asks for it, and it is theirs to remove with `listen uninstall`. `aivoicebus uninstall` (and --purge) take
// it out too, the one thing here that setup did not add, because a machine that is being cleaned should not
// keep a process running.

const (
	// ListenerLabel is the agent's launchd label.
	ListenerLabel = "org.aivoicebus.listen"

	// listenerMarker is in the first lines of the file `listen install` writes: uninstall removes only a
	// file that carries it, never one the person made by hand.
	listenerMarker = "written by aivoicebus listen install"

	// ListenerTool is the name `uninstall --tools` takes to remove it alone.
	ListenerTool = "listen"
)

// ListenerPlist is where the launchd agent's file lives.
func (p Paths) ListenerPlist() string {
	return p.join("Library", "LaunchAgents", ListenerLabel+".plist")
}

// ListenerLog is where the agent's own output goes: only what it says when it changes what it does.
func (p Paths) ListenerLog() string { return p.join("Library", "Logs", "aivoicebus-listen.log") }

// ListenerAgent is the launchd agent that runs `bin listen`: started at login, started again when it fails
// (never when it ends by itself, which is how it ends on a stop), at a low priority. It carries no node
// address or token: the listener reads them from the same files the hooks do, so a changed node list is
// picked up when it restarts, and the file never goes stale.
func ListenerAgent(bin, log string) string {
	x := html.EscapeString
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- ` + listenerMarker + `; aivoicebus listen uninstall (or aivoicebus uninstall) removes it -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + ListenerLabel + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + x(bin) + `</string>
    <string>listen</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/usr/bin:/bin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>30</integer>
  <key>Nice</key>
  <integer>5</integer>
  <key>LowPriorityIO</key>
  <true/>
  <key>StandardOutPath</key>
  <string>` + x(log) + `</string>
  <key>StandardErrorPath</key>
  <string>` + x(log) + `</string>
</dict>
</plist>
`
}

// IsListenerAgent reports whether text is a file `listen install` wrote.
func IsListenerAgent(text string) bool {
	return strings.Contains(text, listenerMarker) && strings.Contains(text, "<string>"+ListenerLabel+"</string>")
}

// removeListener takes the listener's launchd agent away: stopped first (ListenerStop), then its file, and
// only when it is the one `listen install` wrote. Nothing is said when there is none.
func (in *installer) removeListener() {
	if len(in.o.Tools) > 0 && !in.explicit(ListenerTool) {
		return
	}
	file := in.p.ListenerPlist()
	cur, ok := readFile(file)
	if !ok || !IsListenerAgent(cur) {
		return
	}
	if !in.o.DryRun {
		if in.o.ListenerStop != nil {
			in.o.ListenerStop()
		}
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			in.add("listener", Failed, err.Error())
			return
		}
	}
	in.add("listener", Changed, file+" (the launchd agent of `aivoicebus listen install`, stopped)")
}
