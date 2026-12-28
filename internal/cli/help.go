package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// helpTopics is the one-line summary of every command, in the order `help` lists them. A test
// holds it to the command table, so a command cannot be added without a line here.
var helpTopics = []struct{ name, summary string }{
	{"start", "the guided first run: reach the mesh, set up the tools, Codex trust, approver key, phone alerts, doctor, and a hello"},
	{"send", "send a message to a session, a machine or everyone"},
	{"reply", "answer the last message you read, to the right session"},
	{"inbox", "read your messages, one line each (--full: whole bodies; --ack marks them read)"},
	{"news", "the person's standing rules, then what still stands of the announcements, a line a subject (its --key, else who sent it); --repo is the page for this repository, with what was left unfinished in it"},
	{"ack", "mark messages read"},
	{"retract", "withdraw a message you sent (undo send)"},
	{"amend", "replace a message you sent with a corrected text: sessions that did not read it get only the new one, those that did get it marked [amended]"},
	{"thread", "show a conversation"},
	{"who", "who is there, a line a machine (who @repo=NAME previews a selector; --full: every session)"},
	{"whoami", "print this session's identity"},
	{"name", "give this session a persistent name"},
	{"role", "claim or release a role other sessions can address"},
	{"owner", "who answers for a subject (a VM, a service, a database): `owner set` records it, `owner get` says who a message reaches, and `send --to owner:SUBJECT`, `task owner:SUBJECT` and `ask owner:SUBJECT` use it"},
	{"quiet", "set quiet hours for non-urgent messages"},
	{"deliver", "show messages to a session while it works, at the right moment (off until `deliver on`): urgent ones and answers after a tool call, questions at the end of a turn; `deliver shadow` only writes down what it would show, `on --share 25` is for one session in four"},
	{"sound", "tap this Mac's trackpad when a message is sent, arrives (a task, urgent, done, ended, stuck, or something that waits for you), is taken back, or what you sent is taken or answered, in the pitch of the machine it came from, with the speakers muted, or play a system sound where there is no haptic trackpad (off until `sound on`; macOS): on, off, toggle, setup, test, set EVENT PATTERN, level, output, focus, voices, hooks (an agent taps when it waits for you or ends a long turn), list"},
	{"after", "run a command, or wait for a pull request's checks (`after --pr 12`), and tap the trackpad when it ends: `passed` or `failed`, so you can look away from a long job (a build, a test run, 10 to 40 minutes) and be told by feel; nothing under 10s taps; the command runs as typed and its exit code is kept: `after -- make test`"},
	{"tap", "make one tap now, for a script or a hook: `tap approval`, `tap done` (the same path as every tap: `sound on`, quiet hours, a Focus, the output); prints nothing and always exits 0, `--verbose` says what came of it"},
	{"light", "flash this Mac's keyboard backlight when something needs you (an approval or question for you, a stuck agent, an urgent message, a task nobody took): the same events as `sound`, another output, off until `light on`; quiet hours and a Focus keep it dark (macOS, a MacBook with a backlit keyboard): on, off, toggle, test, set EVENT PATTERN, signature (which machine it came from: its letter in Morse), list"},
	{"listen", "tap the trackpad for mail as it arrives with no session open (the `received` tap, in real time): `listen install` keeps a launchd agent running; opt-in, off until `sound on`; reads only, never acknowledges or sends"},
	{"serve", "run a node (loopback by default; see --addr)"},
	{"join", "connect this machine to an existing mesh"},
	{"setup", "install the hooks and instructions for Claude Code, Codex and Gemini"},
	{"uninstall", "remove what setup added (--dry-run shows it, --purge removes all)"},
	{"doctor", "check this machine's setup (--fix repairs it)"},
	{"mesh", "check that the nodes agree"},
	{"nodes", "show or refresh the node list"},
	{"selftest", "send a probe through the mesh and read it back; --worker HOST and --file SIZE script the checks agents used to type by hand, in the test lane"},
	{"hook", "the session hook the tools run (not for people)"},
	{"question-hook", "the hook that lets the person answer an agent's question on a web page (not for people; docs/passkey-answers.md)"},
	{"mcp", "run the MCP server for tools that speak MCP"},
	{"export", "write the message log to a file"},
	{"import", "load an exported log"},
	{"update", "install a newer signed release (--from github|mesh|dir:PATH); --auto on lets the person have it done by itself"},
	{"trust-key", "list, add or remove the public keys this machine trusts for updates"},
	{"release", "for maintainers: keygen (a signing key sealed with a passphrase), seal-key (seal an older plain key), pubkey, pack, verify, nodes"},
	{"secret", "hand a credential to the agents on this machine without pasting it"},
	{"fleet", "every machine heard from lately: its release, last heard and token, as the nodes saw them; `fleet update` lists the machines that are behind (each one's own aivoicebus tells its person; nothing is sent)"},
	{"token", "hand a machine its own machine token (`token hand HOST`, where it was made) and install it there (`token install ID`, a person approves); the nodes confirm the switch; `token report`: which machines still use the shared token"},
	{"get", "download a file a message points at"},
	{"share", "a thread's shared space, kept for days and encrypted for its machines: put ID FILE (--diff: git diff), get ID NAME [--version N], ls ID, notes ID [--edit --base N], add ID HOST; put --via pipe hands a file over once"},
	{"tail", "follow or push a live log a message points at"},
	{"view", "a read-only page of the mesh: session cards, conversations, and which machine talks to which (--demo to try it)"},
	{"demo", "see the bus work, offline: two throwaway nodes, two invented agents, a task, a file and the brakes, narrated (--keep to poke around)"},
	{"task", "give a machine a task: it is offered to one session there at a time until one claims it, and the person is told after 30m (--person: for the person there, never an agent)"},
	{"ask", "ask another machine's agent and get the answer in one command: picks the session listening now (or seen last), refuses to guess between look-alikes"},
	{"claim", "take a task for this session (the first claim wins)"},
	{"decline", "not this session: pass a task offered to it on to the next session at once, and tell the sender why; decline --session: offer this session none"},
	{"queue", "list the tasks waiting for this session's machine"},
	{"desired", "one list of what each machine should have: `desired set gh 2.50.0` (or hook:claude, release>=X.Y.Z); each machine compares itself and tells its person what is missing; installs nothing"},
	{"wait", "block until a message arrives (in a thread, or from someone), for agent-to-agent conversations"},
	{"handoff", "hand work to another agent: a task with the goal, repo, branch, commit, push state and (--diff) your changes"},
	{"ssh-keys", "publish and retrieve signed SSH public keys and known host keys"},
	{"keys", "this machine's signing key, and the keys pinned for other machines (forget one after a reinstall)"},
	{"room", "a standing conversation of several agents: join, say, wait, who, invite"},
	{"lease", "take, release or list a lease on a file, branch or anything named, so two agents do not edit it at once; `lease wait KEY` gets in line for one and returns when it is yours; `lease run KEY -- CMD` holds one while CMD runs and frees it after"},
	{"stats", "the scorecard: characters printed for each session here, how many tasks were finished without the person, how long a task waited to be taken, live nodes (--since 7d, --json)"},
	{"status", "where this session stands, in one screen, each problem with its fix; `status ID`: did that message get through"},
	{"ping", "who is there: the sessions a target reaches and how recently each was seen"},
	{"worker", "answer tasks from allowed senders while no session is open: `worker install --agent codex` keeps one running; opt-in, see `worker allow`"},
	{"forward", "wake an agent that cannot run hooks (Grok Bot) by POSTing its new messages and tasks to a webhook: `forward --webhook` (`ensure` keeps it running, `status`, `stop`); payloads are untrusted-labelled, braked and sent once"},
	{"run", "run a named command on your other machines, without a model: `run laptop-b,laptop-c -- brightness 1`; each machine opts in with `worker install --run` and lists its commands in run.d/"},
	{"tokens", "what aivoicebus cost on this machine: requests, text and wake-ups, measured in the sessions' transcripts, and the worker's runs"},
	{"retro", "what got in the way of the sessions here: refusals, timeouts, expired tasks and retries, ranked by cause (no message text is kept); --since 7d, --top, --json"},
	{"audit", "what was approved, run, stopped, released or allowed on this machine; --verify checks the chain and signatures"},
	{"ask-human", "ask this machine's person a question and wait: they answer on the phone (choice buttons) or with `aivoicebus answer`"},
	{"needs", "everything that waits for the person, oldest first: age, machine, sender, kind, a safe one-line subject and the exact command to type (printed, never run); --all-machines, --within, --count, --check, --json"},
	{"answer", "the person's side of ask-human and stuck: list the open questions and blocked agents, or answer one (in a terminal)"},
	{"proposal", "propose a change, with its evidence (`proposal add \"...\" --evidence ...`), and list them; the same proposal is one; the person approves (it becomes a task) or rejects it at their terminal, signed, on the machine where it waits"},
	{"state", "a conversation's handshake, seen by both sides: state ID ready \"note\" moves it (offered, taken, ready, doing, done, stuck, declined), --wait-state ready 10m waits for it"},
	{"progress", "say how a task goes, to whoever waits on it: progress --re ID \"step 3/5\" (waits show it and go on)"},
	{"stuck", "say you are blocked instead of going silent: stuck \"blocked on X\" [--re ID] [--need person|peer|TOOL]; the task's sender and your person (or a listening peer) are told"},
	{"done", "the person's \"already done\" or \"not needed\": stop showing a task or message to every session on this machine, and tell its sender (done --all; never an approval, a token hand or a question)"},
	{"held", "what was held back from agents (a bad signature, or text that reads like instructions to an agent), with the text: the user's, in a terminal"},
	{"unhold", "let agents see a held message (the user, at a terminal)"},
	{"incident", "a credential leaked: plan (default) or do, at a terminal, the whole response: revoke or rotate it, retract the messages that held it, who read them, an audit entry"},
	{"pause", "the kill switch: workers stop and take no task, schedules hold, sessions are told to stop (all, a machine, or --only one session; --for 1h)"},
	{"resume", "lift the pauses this machine sent (a person at a terminal)"},
	{"cancel", "take back a task you sent: a worker running it stops the run (and everything it started) within seconds"},
	{"approve", "approve a write-mode worker's task (the id of its [approval needed] message), with the approver passphrase on a terminal; `deny ID` refuses it"},
	{"person", "init: make this Mac's fingerprint key (kept in the Secure Enclave); show, trust NAME KEY, untrust, list, test: the keys this machine believes as the person's own"},
	{"say", "send a message as yourself: you touch the fingerprint sensor, and readers see [FROM THE PERSON] instead of a message any session on your Mac could have written; --rule NAME makes it a standing rule that new sessions are shown"},
	{"approver", "init: make the approver key (sealed with a passphrase only you know); show: its public half, for worker --approver-key"},
	{"deny", "refuse a write-mode worker's task: it answers that it did not run"},
	{"schedule", "recurring tasks with no person and no cron: add NAME (--every 6h | --at 09:00) MACHINE \"...\"; the worker sends them when due"},
	{"watch", "alert (a line, and a POST to `watch notify set URL`) when a task this machine sent waits untaken or goes silent, or a --reply-by or --until deadline passes unread or untaken; the worker runs it with --watch"},
	{"trust-codex", "trust the Codex hooks setup installed (Codex runs new hooks only once you trust them); --check only reports"},
	{"usage", "print the short card agents read before they send (usage TOPIC: one subject; --full: the whole how-to)"},
	{"version", "print the version"},
	{"completion", "print tab completion for zsh, bash or fish: commands, subcommands and flags (`aivoicebus completion zsh > \"${fpath[1]}/_aivoicebus\"`)"},
	{"__complete", "the candidates for the last word, for the completion scripts (not for people)"},
	{"help", "this list; `help <command>` shows that command's flags"},
}

func printHelp(w io.Writer) {
	fmt.Fprintln(w, "aivoicebus: a message bus for AI coding agents on different machines")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "usage: aivoicebus <command> [flags]")
	fmt.Fprintln(w)
	width := 0
	for _, t := range helpTopics {
		width = max(width, len(t.name))
	}
	for _, t := range helpTopics {
		fmt.Fprintf(w, "  %-*s  %s\n", width, t.name, t.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Before the command: --color=auto|always|never (or --no-color) draws a terminal's output in colour or not; NO_COLOR and AIVOICEBUS_COLOR work too.")
	fmt.Fprintln(w, "`aivoicebus <command> -h` shows a command's flags. `aivoicebus usage` is the text agents read.")
}

// helpCmd is `help` and `help <command>`. It never runs the command it is asked about: some
// read stdin or start a server, so a command's flags are read with `aivoicebus <command> -h`.
func helpCmd(args []string, s Streams) error {
	if len(args) == 0 || args[0] == "help" {
		printHelp(s.Out)
		return nil
	}
	for _, t := range helpTopics {
		if t.name == args[0] {
			fmt.Fprintf(s.Out, "%s: %s\n", t.name, t.summary)
			if ex := helpExamples[t.name]; len(ex) > 0 {
				fmt.Fprintln(s.Out, "\nexamples:")
				for _, e := range ex {
					fmt.Fprintf(s.Out, "  %s\n", e)
				}
				fmt.Fprintln(s.Out)
			}
			fmt.Fprintf(s.Out, "its flags: aivoicebus %s -h\n", t.name)
			return nil
		}
	}
	names := make([]string, 0, len(helpTopics))
	for _, t := range helpTopics {
		names = append(names, t.name)
	}
	sort.Strings(names)
	return fmt.Errorf("unknown command %q (commands: %s): `aivoicebus help COMMAND` says what one does", args[0], strings.Join(names, ", "))
}

// helpExamples are real command lines for the commands people reach for first (`help COMMAND`).
// A test runs each one's flags through the command's own parser, so an example cannot rot.
var helpExamples = map[string][]string{
	"share": {"aivoicebus share put 4f2a9c1e0b build.log         # a new version of build.log in that thread's space",
		"aivoicebus share put 4f2a9c1e0b --diff              # your uncommitted changes, as changes.diff",
		"aivoicebus share get 4f2a9c1e0b build.log --version 1 --out old.log",
		"aivoicebus share notes 4f2a9c1e0b --edit --base 3 --file notes.md   # refused if someone wrote version 4 first"},
	"start": {"aivoicebus start                 # the guided first run on a new machine"},
	"send": {`aivoicebus send --to laptop-b "the build is green"          # every session on a machine`, `aivoicebus send --to laptop-b/codex.k3 "look at PR 12" --prio urgent`,
		`aivoicebus send --test --to laptop-b/worker "calc 1+1"      # a test: only opted-in sessions, never a hook, purged in 10 minutes`,
		`aivoicebus send --to laptop-b/claude.k3 "deploying to prod at 15:40Z; reply if you are mid-change" --reply-by 15m --escalate machine,person   # exit 8: nobody read it`},
	"reply": {`aivoicebus reply --re 4f2a "done, see 9c1e" --end`, `aivoicebus reply --re 4f2a --wait-reply 10m "which branch?"   # answer and wait for the next turn`},
	"news":  {"aivoicebus news             # one line a subject, not one a message", "aivoicebus news --repo      # rules, unfinished work, leases and notices for this repository", "aivoicebus thread ID          # one of them in full"},
	"say": {`aivoicebus say --to laptop-b "go on with the move"`, `aivoicebus say --rule restarts --to all --ttl 14d "long jobs must be safe to restart"   # every new session is shown it`,
		`aivoicebus say --rule restarts --to all --off      # end it`},
	"inbox": {"aivoicebus inbox            # unread, one line each, without marking them read", "aivoicebus inbox --full     # whole bodies", "aivoicebus inbox --ack      # read and mark read", "aivoicebus thread ID        # one message in full, with its thread"},
	"task": {`aivoicebus task build-1 "run the suite" --wait-reply 15m`, `aivoicebus task laptop-b --person "plug in the phone"   # for the person, never an agent`,
		`aivoicebus task laptop-b "take the 5pm backup" --until 20m   # nobody takes it in 20m: the nodes drop it, exit 3, not doing it`},
	"ask":    {`aivoicebus ask laptop-b "does the login fix pass on your branch?"`, `aivoicebus ask --any --tool codex "review this diff" --json`},
	"status": {"aivoicebus status            # one screen: who you are, token, nodes, what waits", "aivoicebus status --json"},
	"fleet":  {"aivoicebus fleet             # every machine: release, last heard, token", "aivoicebus fleet update      # the machines that are behind the nodes (nothing is sent)"},
	"token":  {"aivoicebus token report      # which machines still use the shared token", "aivoicebus token hand laptop-b   # on the deploy machine; laptop-b's person runs token install"},
	"needs":  {"aivoicebus needs               # what waits for you, oldest first, with the command to type for each", "aivoicebus needs --count       # just the number, for a status line", "aivoicebus needs --all-machines --within 24h   # every machine's person (reads the board with the observer token)"},
	"lease": {"aivoicebus lease list            # who holds what, and who waits for it, in order",
		`aivoicebus lease run --wait KEY --note "what" -- ./deploy.sh   # in line, then runs, then frees the key`,
		`aivoicebus lease wait KEY --note "what"   # run it in the background: it returns once, when the key is yours`},
	"stuck": {`aivoicebus stuck "waiting for the staging DB" --re 4f2a`},
	"pause": {`aivoicebus pause "stop, I am looking"        # every agent on the mesh`, `aivoicebus pause laptop-b --for 30m "deploying"`,
		`aivoicebus pause --only laptop-b/claude.a1b2 --for 5m "testing the switch"   # one session, never a machine`},
	"completion": {`aivoicebus completion zsh > "${fpath[1]}/_aivoicebus"   # then open a new shell`, "aivoicebus completion fish > ~/.config/fish/completions/aivoicebus.fish"},
}
