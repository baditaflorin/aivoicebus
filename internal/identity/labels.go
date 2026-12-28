package identity

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Labels describes this session for selector routing (`--to @repo=x`):
//
//	caps     what the session offers, from AIVOICEBUS_CAPS    ask+run   (read on every call, never pinned)
//	         plus gpu and metal|cuda|rocm where the machine has one (not when AIVOICEBUS_ME overrides the identity)
//	machine  the host part of the identity        laptop-a
//	tool     the tool part of the agent           claude
//	host     the plain hostname                   laptop        (not when AIVOICEBUS_ME overrides the identity)
//	chip     the Mac's chip                       m1pro
//	product  the Mac's product                    mbp
//	repo     the git repository of cwd (origin)   go-url-categorizer-api
//	origin   its owner/name when the remote has one  example-org/go-url-categorizer-api
//	branch   its checked-out branch               feature/x
//	role     the roles it claims (AIVOICEBUS_ROLE) build+review  (a send to @build finds it)
//	test     on when AIVOICEBUS_TEST=1: opted in to the test lane (read on every call, never pinned)
//	has      what the machine has: signing-key, release-key, deploy-token, fleet-guard-0.3.13, fleet-ctx-0.2.0, or none
//	ssh      the node ssh aliases that resolve on it     0mcp+0own   (both from facts.go, never pinned)
//
// cwd is the directory the session works in ("" means the current one). A
// AIVOICEBUS_LABELS="key=value,..." in the environment is laid over everything
// derived: the session-start hook exports the full set once, so later commands
// in the session agree with it even if they run from another directory. One
// thing is not pinned: when cwd is in the same repository the session started in,
// the branch is read again, so switching branches mid-session is followed. A
// command run from another repository never rewrites the session's repo or branch.
func Labels(cwd string) msg.Labels {
	l := msg.Labels{}
	host, agent, _ := strings.Cut(Me(), "/")
	if v := msg.CleanValue(host); v != "" {
		l["machine"] = v
	}
	if tool, _, _ := strings.Cut(agent, "."); tool != "" {
		if v := msg.CleanValue(tool); v != "" {
			l["tool"] = v
		}
	}
	if v := roleLabel(os.Getenv("AIVOICEBUS_ROLE")); v != "" {
		l[msg.RoleLabel] = v
	}
	if os.Getenv("AIVOICEBUS_ME") == "" { // an overridden identity says nothing about this machine
		if v := msg.CleanValue(Host()); v != "" {
			l["host"] = v
		}
		if suffix := hardwareSuffix(); suffix != "" {
			if chip, product, ok := strings.Cut(suffix, "-"); ok {
				l["chip"], l["product"] = chip, product
			} else {
				l["product"] = suffix
			}
		}
	}
	repo, branch, origin := gitInfo(cwd)
	if repo != "" {
		l["repo"] = repo
		if origin != "" { // for telling two repositories of one name apart (the collision radar)
			l["origin"] = origin
		}
		if branch != "" {
			l["branch"] = branch
		}
	}
	pinned := msg.ParseLabels(os.Getenv("AIVOICEBUS_LABELS"))
	// The machine's facts are worked out below and replace pinned ones, which are stale: dropped
	// before anything else is laid on, so a stale one never takes a place another label needs.
	// Under an AIVOICEBUS_ME identity nothing is said about this machine and a pinned value stands.
	ownMachine := os.Getenv("AIVOICEBUS_ME") == ""
	if ownMachine || FactsOff() {
		for _, k := range msg.FactLabels {
			delete(pinned, k)
		}
	}
	l = l.Overlay(pinned)
	if repo != "" && branch != "" && pinned["repo"] == repo {
		l = l.Overlay(msg.Labels{"branch": branch}) // a detached HEAD (mid-rebase, say) keeps the pinned branch
	}
	// Declared, never guessed (a tool cannot know what its user allows), and read afresh on every
	// call rather than pinned with the rest: dropping to read-only must take effect at once. The
	// one word added is the GPU, a fact of the machine rather than a permission.
	declared := os.Getenv("AIVOICEBUS_CAPS")
	if declared == "" {
		declared = l[msg.CapsLabel] // nothing in the environment: an explicit pin stands
	}
	if os.Getenv("AIVOICEBUS_ME") == "" {
		declared += " " + gpuCaps()
	}
	if caps := msg.CleanCaps(declared); caps != "" {
		l = l.Overlay(msg.Labels{msg.CapsLabel: caps})
		if l[msg.CapsLabel] == "" && !capsDropWarned.Swap(true) {
			fmt.Fprintf(warnOut, "aivoicebus: warning: AIVOICEBUS_CAPS is not advertised: a session holds at most %d labels and this one's are full (trim AIVOICEBUS_LABELS)\n", msg.MaxLabels)
		}
	}
	// The rooms the session joined, read on every call like the caps.
	if rooms := msg.CleanCaps(config.Rooms(Me())); rooms != "" {
		l = l.Overlay(msg.Labels{msg.RoomsLabel: rooms})
	}
	// A session with a job of its own takes no offered tasks, from the moment it says so (never pinned).
	if config.NoOffers(Me()) {
		l = l.WithOffers(msg.OffersNone)
	} else if config.AllOffers() {
		l = l.WithOffers(msg.OffersAll)
	} else if l[msg.OffersLabel] == msg.OffersNone {
		delete(l, msg.OffersLabel)
	}
	// The model, like the caps, is read on every call: a session can switch models while it runs.
	if m := msg.CleanModel(config.Model(Me())); m != "" {
		l = l.Overlay(msg.Labels{msg.ModelLabel: m})
	}
	// The test lane opt-in, read afresh like the caps: taking the variable away leaves the lane at once.
	if TestOptIn() {
		l = l.Overlay(msg.Labels{msg.TestLabel: msg.TestOn})
	} else {
		delete(l, msg.TestLabel) // a pinned test=on of an earlier shell is not an opt-in
	}
	// The machine's facts come last and only into the room that is left, so they never push out a
	// label routing depends on; both or neither, so a session that says has= has said everything
	// (msg/facts.go).
	if ownMachine && !FactsOff() {
		has, ssh := MachineFacts()
		need := 1
		if ssh != "" {
			need = 2
		}
		if has != "" && len(l)+need <= msg.MaxLabels {
			l[msg.HasLabel] = has
			if ssh != "" {
				l[msg.SSHLabel] = ssh
			}
		}
	}
	return l
}

// TestOptIn reports whether this session opted in to the test lane (AIVOICEBUS_TEST=1): test messages
// may reach it, and only to a read that asks for them (see msg/testlane.go).
func TestOptIn() bool { return strings.TrimSpace(os.Getenv("AIVOICEBUS_TEST")) == "1" }

// capsDropWarned makes the warning above appear once per process; warnOut is where it goes.
var (
	capsDropWarned atomic.Bool
	warnOut        io.Writer = os.Stderr
)

// gitOutput runs git in cwd and returns its trimmed output, or "" on any
// failure. It is a variable so tests need no repository for the parsing parts.
var gitOutput = func(cwd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// gitInfo is the repository name and branch of the git checkout containing cwd.
// Only plumbing that reads (rev-parse, symbolic-ref, config --get) is used. The
// name comes from the origin remote, so a worktree directory named after a task
// still reports the real repository; without a remote it is the checkout's
// directory name.
func gitInfo(cwd string) (repo, branch, origin string) {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if cwd == "" {
		return "", "", ""
	}
	top := gitOutput(cwd, "rev-parse", "--show-toplevel")
	if top == "" {
		return "", "", ""
	}
	url := gitOutput(cwd, "config", "--get", "remote.origin.url")
	repo, origin = repoFromURL(url), ownerRepoFromURL(url)
	if repo == "" {
		repo = msg.CleanValue(filepath.Base(top))
	}
	// symbolic-ref fails on a detached HEAD, which then simply has no branch label
	branch = msg.CleanValue(gitOutput(cwd, "symbolic-ref", "--short", "-q", "HEAD"))
	return repo, branch, origin
}

// ownerRepoFromURL is owner/name in a remote URL (git@github.com:owner/name.git,
// https://github.com/owner/name/), "" for one that has no owner part, such as a path on disk.
func ownerRepoFromURL(u string) string {
	u = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), ".git")
	if !strings.Contains(u, "://") && !strings.Contains(u, "@") {
		return ""
	}
	parts := strings.FieldsFunc(u, func(r rune) bool { return r == '/' || r == ':' })
	need := 3 // user@host, owner, name
	if strings.Contains(u, "://") {
		need = 4 // scheme, host, owner, name
	}
	if len(parts) < need {
		return ""
	}
	return msg.CleanValue(parts[len(parts)-2] + "/" + parts[len(parts)-1])
}

// repoFromURL is the repository name in a remote URL:
// git@github.com:owner/name.git, https://github.com/owner/name/, /srv/git/name.git.
func repoFromURL(u string) string {
	u = strings.TrimSuffix(strings.TrimSpace(u), "/")
	u = strings.TrimSuffix(u, ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	return msg.CleanValue(u)
}

// roleLabel is the role label for a AIVOICEBUS_ROLE of "build" or "build,review": the valid role
// names, lower-cased, joined with '+' (msg.RolesOf reads it back). "" when none is valid.
func roleLabel(v string) string {
	var roles []string
	for _, r := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ',' || r == '+' || r == ' ' }) {
		if msg.ValidRoleName(r) && !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	return strings.Join(roles[:min(len(roles), msg.MaxRoles)], "+")
}
