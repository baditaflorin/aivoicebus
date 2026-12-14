// aivoicebus-kblight: flashes the built-in keyboard backlight of a MacBook, and always puts it back exactly as
// it found it.
//
// Built on the Mac that uses it, once, from this file (aivoicebus light on), because the backlight is reached
// through the private CoreBrightness framework and aivoicebus itself is a static Go binary without cgo. The
// framework is opened at run time and every call is checked against the signature this was written for, so a
// later macOS that changes the private API makes this refuse (exit 3), never guess.
//
//   aivoicebus-kblight --lock FILE [--trace] ITEM...    flash
//   aivoicebus-kblight --probe                          say which keyboard it finds, change nothing
//   aivoicebus-kblight --check ITEM...                  validate a pattern, touch nothing (no framework)
//   ITEM = AMOUNT,HOLD_MS[,RAMP_MS]
//     go to AMOUNT (0 = the level the keyboard has now, 1 = as far from it as it can go) over RAMP_MS
//     milliseconds (default 0: at once), then stay HOLD_MS; the keyboard is put back at the end.
//
// What it changes is the brightness and nothing else: not the auto-brightness setting, not the idle-dim time,
// and the level is set as a transient one (commit NO), never saved as the person's own choice.
//
// Safety, in the order a problem can come:
//  - A pattern is at most 16 items and 3 s; nothing is touched when the arguments are wrong (exit 2).
//  - One flash at a time: the lock file (flock) makes a second helper stop at once (exit 7). The file also holds a
//    journal of the level to go back to, so a flash that was killed hard is repaired by the next one.
//  - A signal (TERM, INT, HUP, QUIT) puts the level back and exits; so does the watchdog, 4.5 s after the start,
//    whatever the helper is doing.
//  - A guard process (this program again, --guard) is started first and holds the original level. It puts it back
//    when the helper dies without saying it finished (kill -9, a crash), and when the helper hangs for 6 s it kills
//    it first. It ignores the signals a terminal sends; only SIGKILL stops it, and it ends by itself after 6 s.
//  - The level is read back after it is restored, and set again if it did not take.
//
// Exit: 0 played (or probed), 2 usage, 3 the private API is not what this expects, 4 no built-in backlit keyboard,
// 5 the lid is closed, 6 a level could not be read, set or restored (or the lock or guard could not be set up),
// 7 another flash is running (this one is dropped), 9 the watchdog ended it, 128+N killed by signal N.

#import <Foundation/Foundation.h>
#import <IOKit/IOKitLib.h>
#import <dlfcn.h>
#import <fcntl.h>
#import <limits.h>
#import <mach-o/dyld.h>
#import <math.h>
#import <objc/message.h>
#import <objc/runtime.h>
#import <poll.h>
#import <pthread.h>
#import <signal.h>
#import <spawn.h>
#import <sys/file.h>
#import <sys/stat.h>
#import <time.h>
#import <unistd.h>

#define MAX_ITEMS 16
#define MAX_TOTAL_MS 3000.0
#define MAX_HOLD_MS 1000.0
#define RUN_LIMIT_MS 4500
#define GUARD_LIMIT_MS 6000
#define STEP_MS 30.0

extern char **environ;

typedef struct {
	double amount, holdMS, rampMS;
} Item;

static id client;
static unsigned long long kb;
static float orig, peak;
static bool trace;

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER; // every change of the level is made holding it
static bool aborting;                                  // set once the level is being put back: nothing is changed after that
static int lockfd = -1, guardfd = -1, selfpipe[2] = {-1, -1};
static struct timespec startedAt;

static int die(int code, const char *msg) {
	fprintf(stderr, "aivoicebus-kblight: %s\n", msg);
	return code;
}

static double msSince(const struct timespec *t) {
	struct timespec n;
	clock_gettime(CLOCK_MONOTONIC, &n);
	return (n.tv_sec - t->tv_sec) * 1000.0 + (n.tv_nsec - t->tv_nsec) / 1e6;
}

static void sleepMS(double ms) {
	if (ms <= 0) return;
	struct timespec ts = {(time_t)(ms / 1000), (long)(fmod(ms, 1000.0) * 1e6)};
	while (nanosleep(&ts, &ts) != 0 && errno == EINTR) {
	}
}

// ---- the private API, as far as it is used ----

static const struct {
	const char *sel, *enc;
	bool required;
} api[] = {
	{"copyKeyboardBacklightIDs", "@16@0:8", true},
	{"isKeyboardBuiltIn:", "B24@0:8Q16", true},
	{"brightnessForKeyboard:", "f24@0:8Q16", true},
	{"setBrightness:fadeSpeed:commit:forKeyboard:", "B36@0:8f16i20B24Q28", true},
	{"isAutoBrightnessEnabledForKeyboard:", "B24@0:8Q16", false}, // read to say so, never changed
	{"isBacklightDimmedOnKeyboard:", "B24@0:8Q16", false},
};

static bool have(const char *sel) {
	Method m = class_getInstanceMethod(object_getClass(client), sel_registerName(sel));
	if (!m) return false;
	for (size_t i = 0; i < sizeof api / sizeof api[0]; i++)
		if (strcmp(api[i].sel, sel) == 0) return strcmp(method_getTypeEncoding(m), api[i].enc) == 0;
	return false;
}

// openClient loads the framework and makes the client; 0 when it is all as expected, else the message and exit code.
static int openClient(const char **why) {
	if (!dlopen("/System/Library/PrivateFrameworks/CoreBrightness.framework/CoreBrightness", RTLD_NOW)) {
		*why = "this macOS has no CoreBrightness framework";
		return 3;
	}
	Class c = NSClassFromString(@"KeyboardBrightnessClient");
	if (!c) {
		*why = "this macOS has no KeyboardBrightnessClient (it is a private framework that changed)";
		return 3;
	}
	client = [[c alloc] init];
	if (!client) {
		*why = "KeyboardBrightnessClient could not be created";
		return 3;
	}
	for (size_t i = 0; i < sizeof api / sizeof api[0]; i++) {
		if (api[i].required && !have(api[i].sel)) {
			*why = "this macOS's keyboard backlight API is not the one this was written for (it is a private framework that changed)";
			return 3;
		}
	}
	return 0;
}

static float getLevel(void) {
	return ((float (*)(id, SEL, unsigned long long))objc_msgSend)(client, sel_registerName("brightnessForKeyboard:"), kb);
}

static bool setLevel(float v) {
	return ((BOOL (*)(id, SEL, float, int, BOOL, unsigned long long))objc_msgSend)(client, sel_registerName("setBrightness:fadeSpeed:commit:forKeyboard:"), v, 0, NO, kb);
}

// flag asks an optional yes/no question of the keyboard: 1, 0, or -1 when this macOS does not answer it.
static int flag(const char *sel) {
	if (!have(sel)) return -1;
	return ((BOOL (*)(id, SEL, unsigned long long))objc_msgSend)(client, sel_registerName(sel), kb) ? 1 : 0;
}

// findKeyboard picks the built-in keyboard that has a backlight; false when there is none (an iMac, a Mac mini, an
// external keyboard only).
static bool findKeyboard(void) {
	NSArray *ids = ((id (*)(id, SEL))objc_msgSend)(client, sel_registerName("copyKeyboardBacklightIDs"));
	if (![ids isKindOfClass:[NSArray class]]) return false;
	for (id one in ids) {
		if (![one isKindOfClass:[NSNumber class]]) continue;
		unsigned long long id_ = [one unsignedLongLongValue];
		if (((BOOL (*)(id, SEL, unsigned long long))objc_msgSend)(client, sel_registerName("isKeyboardBuiltIn:"), id_)) {
			kb = id_;
			return true;
		}
	}
	return false;
}

// lidClosed: 1 closed, 0 open, -1 unknown (a desktop Mac has no lid).
static int lidClosed(void) {
	io_service_t root = IOServiceGetMatchingService(0, IOServiceMatching("IOPMrootDomain"));
	if (!root) return -1;
	CFTypeRef v = IORegistryEntryCreateCFProperty(root, CFSTR("AppleClamshellState"), NULL, 0);
	IOObjectRelease(root);
	if (!v) return -1;
	int r = CFGetTypeID(v) == CFBooleanGetTypeID() ? (CFBooleanGetValue(v) ? 1 : 0) : -1;
	CFRelease(v);
	return r;
}

// ready finds what there is to flash: 0, or the message and exit code why not.
static int ready(const char **why) {
	int rc = openClient(why);
	if (rc) return rc;
	if (!findKeyboard()) {
		*why = "no built-in backlit keyboard (an iMac or Mac mini, or only an external keyboard)";
		return 4;
	}
	if (lidClosed() == 1) {
		*why = "the lid is closed";
		return 5;
	}
	return 0;
}

// ---- the level, the journal and the way back ----

// The lock file holds "ORIGINAL LAST\n" while a flash is under way: the level to go back to and the last one set.
// A file that is not empty when the lock is taken is a flash that was killed before it could finish.

static void journal(float original, float last) {
	char buf[64];
	int n = snprintf(buf, sizeof buf, "%.9f %.9f\n", original, last);
	if (lockfd >= 0 && n > 0) (void)pwrite(lockfd, buf, (size_t)n, 0);
}

static void clearJournal(int fd) {
	if (fd >= 0) (void)ftruncate(fd, 0);
}

// restoreTo sets the level and reads it back; it tries again when it did not take.
static bool restoreTo(float level) {
	for (int i = 0; i < 4; i++) {
		setLevel(level);
		sleepMS(i == 0 ? 8 : 40);
		float now = getLevel();
		if (fabsf(now - level) <= 0.02f) return true;
	}
	return false;
}

// finish puts the original level back, then tells the guard it can stand down. It must hold mu. false: the
// level did not come back (the guard is then left to do it).
static bool finish(void) {
	aborting = true;
	if (!restoreTo(orig)) return false;
	clearJournal(lockfd);
	if (guardfd >= 0) {
		(void)write(guardfd, "k", 1);
		close(guardfd);
		guardfd = -1;
	}
	return true;
}

// The watcher waits for a signal or for the watchdog's time and then puts the level back and ends the process.
// It is a thread of its own so that a main thread stuck in a call cannot keep it from doing so.
static void *watcher(void *arg) {
	(void)arg;
	struct pollfd p = {selfpipe[0], POLLIN, 0};
	int code = 9, r;
	do {
		double left = RUN_LIMIT_MS - msSince(&startedAt);
		r = poll(&p, 1, left < 1 ? 1 : (int)left);
	} while (r < 0 && errno == EINTR);
	if (r > 0) {
		unsigned char sig = 0;
		(void)read(selfpipe[0], &sig, 1);
		code = 128 + sig;
	}
	pthread_mutex_lock(&mu);
	bool ok = finish();
	pthread_mutex_unlock(&mu);
	fflush(stdout);
	_exit(ok ? code : 6);
}

static void onSignal(int sig) {
	int saved = errno;
	unsigned char b = (unsigned char)sig;
	if (selfpipe[1] >= 0) (void)write(selfpipe[1], &b, 1);
	errno = saved;
}

// ---- the guard ----

// startGuard runs this program again, with --guard, in a process group of its own and with the pipe's read end and
// the lock file (so the lock stays held until the level is back): it restores the level when the pipe closes
// without the helper having said it finished.
static bool startGuard(void) {
	int fds[2];
	if (pipe(fds) != 0) return false;
	(void)fcntl(fds[1], F_SETFD, FD_CLOEXEC);
	char self[PATH_MAX];
	uint32_t size = sizeof self;
	if (_NSGetExecutablePath(self, &size) != 0) return false;
	char a[32], b[32], c[32], d[32], e[32];
	snprintf(a, sizeof a, "%d", fds[0]);
	snprintf(b, sizeof b, "%d", lockfd);
	snprintf(c, sizeof c, "%.9g", orig);
	snprintf(d, sizeof d, "%llu", kb);
	snprintf(e, sizeof e, "%d", (int)getpid());
	char *args[] = {self, "--guard", a, b, c, d, e, NULL};
	posix_spawnattr_t attr;
	posix_spawn_file_actions_t fa;
	posix_spawnattr_init(&attr);
	posix_spawn_file_actions_init(&fa);
	posix_spawnattr_setflags(&attr, POSIX_SPAWN_SETPGROUP | POSIX_SPAWN_CLOEXEC_DEFAULT);
	posix_spawnattr_setpgroup(&attr, 0);
	posix_spawn_file_actions_addopen(&fa, 0, "/dev/null", O_RDONLY, 0);
	posix_spawn_file_actions_addopen(&fa, 1, "/dev/null", O_WRONLY, 0);
	posix_spawn_file_actions_addopen(&fa, 2, "/dev/null", O_WRONLY, 0);
	posix_spawn_file_actions_addinherit_np(&fa, fds[0]);
	posix_spawn_file_actions_addinherit_np(&fa, lockfd);
	pid_t pid;
	int rc = posix_spawn(&pid, self, &fa, &attr, args, environ);
	posix_spawn_file_actions_destroy(&fa);
	posix_spawnattr_destroy(&attr);
	close(fds[0]);
	if (rc != 0) {
		close(fds[1]);
		return false;
	}
	guardfd = fds[1];
	return true;
}

// guardMain is the guard process: --guard READFD LOCKFD ORIGINAL KEYBOARD PARENT.
static int guardMain(char **argv) {
	int rfd = atoi(argv[2]);
	int lfd = atoi(argv[3]);
	float original = (float)atof(argv[4]);
	kb = strtoull(argv[5], NULL, 10);
	pid_t parent = (pid_t)atoi(argv[6]);
	if (!(original >= 0 && original <= 1) || kb == 0) return 2;
	signal(SIGINT, SIG_IGN);
	signal(SIGHUP, SIG_IGN);
	signal(SIGTERM, SIG_IGN);
	signal(SIGPIPE, SIG_IGN);
	struct pollfd p = {rfd, POLLIN, 0};
	struct timespec t0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	int r;
	do {
		double left = GUARD_LIMIT_MS - msSince(&t0);
		r = poll(&p, 1, left < 1 ? 1 : (int)left);
	} while (r < 0 && errno == EINTR);
	if (r > 0) {
		char c = 0;
		if (read(rfd, &c, 1) == 1 && c == 'k') return 0; // finished, and the level is back
	} else if (r == 0 && parent > 1) {
		kill(parent, SIGKILL); // hung: stop it first, so it cannot set another level after this one
	}
	const char *why;
	if (openClient(&why) != 0) return 3;
	bool ok = false;
	pthread_mutex_lock(&mu);
	orig = original;
	ok = restoreTo(original);
	pthread_mutex_unlock(&mu);
	if (ok) clearJournal(lfd);
	return ok ? 0 : 6;
}

// ---- arguments ----

static bool parseItem(const char *arg, Item *it) {
	char *end;
	it->amount = strtod(arg, &end);
	if (*end != ',') return false;
	it->holdMS = strtod(end + 1, &end);
	it->rampMS = 0;
	if (*end == ',') it->rampMS = strtod(end + 1, &end);
	return *end == 0 && isfinite(it->amount) && isfinite(it->holdMS) && isfinite(it->rampMS) && it->amount >= 0 && it->amount <= 1 &&
		   it->holdMS >= 0 && it->holdMS <= MAX_HOLD_MS && it->rampMS >= 0 && it->rampMS <= MAX_HOLD_MS;
}

// put sets the keyboard to a share of the way from its original level to the peak.
static bool put(double amount) {
	pthread_mutex_lock(&mu);
	if (aborting) {
		pthread_mutex_unlock(&mu);
		return false;
	}
	float v = orig + (float)amount * (peak - orig);
	v = v < 0 ? 0 : (v > 1 ? 1 : v);
	bool ok = setLevel(v);
	if (ok) journal(orig, v);
	if (trace) printf("t=%4.0fms set %.3f, reads %.3f\n", msSince(&startedAt), v, getLevel());
	pthread_mutex_unlock(&mu);
	return ok;
}

static bool play(const Item *items, int n) {
	double at = 0;
	for (int i = 0; i < n; i++) {
		const Item *it = &items[i];
		if (it->rampMS > 0) {
			int steps = (int)ceil(it->rampMS / STEP_MS);
			for (int s = 1; s <= steps; s++) {
				double x = (double)s / steps, e = x * x * (3 - 2 * x); // an eased ramp: it reads as breathing
				if (!put(at + (it->amount - at) * e)) return false;
				sleepMS(it->rampMS / steps);
			}
		} else if (!put(it->amount)) {
			return false;
		}
		at = it->amount;
		sleepMS(it->holdMS);
	}
	return true;
}

int main(int argc, char **argv) {
	@autoreleasepool {
		for (int fd = 0; fd <= 2; fd++) // a lock file must never land on 0, 1 or 2
			if (fcntl(fd, F_GETFD) == -1) (void)open("/dev/null", O_RDWR);
		if (argc == 7 && strcmp(argv[1], "--guard") == 0) return guardMain(argv);
		signal(SIGPIPE, SIG_IGN);
		alarm(10); // the last backstop: a helper stuck before it changed anything (a hung framework call) ends by itself
		bool probe = false, check = false;
		const char *lockPath = NULL;
		Item items[MAX_ITEMS];
		int n = 0;
		double total = 0;
		for (int i = 1; i < argc; i++) {
			if (strcmp(argv[i], "--probe") == 0) {
				probe = true;
			} else if (strcmp(argv[i], "--check") == 0) {
				check = true;
			} else if (strcmp(argv[i], "--trace") == 0) {
				trace = true;
			} else if (strcmp(argv[i], "--lock") == 0 && i + 1 < argc) {
				lockPath = argv[++i];
			} else if (n < MAX_ITEMS && argv[i][0] != '-' && parseItem(argv[i], &items[n])) {
				total += items[n].holdMS + items[n].rampMS;
				n++;
			} else {
				return die(2, "usage: aivoicebus-kblight (--probe | --check ITEM... | --lock FILE [--trace] ITEM...), ITEM = AMOUNT,HOLD_MS[,RAMP_MS] (at most 16 items, 3 s in all)");
			}
		}
		if (probe && (n > 0 || check)) return die(2, "--probe takes nothing else");
		if (probe) {
			const char *why;
			int rc = ready(&why);
			if (rc) return die(rc, why);
			printf("keyboard id=%llu builtin=1 level=%.3f auto=%d dimmed=%d lid=%s\n", kb, getLevel(), flag("isAutoBrightnessEnabledForKeyboard:"),
				   flag("isBacklightDimmedOnKeyboard:"), lidClosed() == 0 ? "open" : "unknown");
			return 0;
		}
		if (n == 0) return die(2, "nothing to play");
		if (total > MAX_TOTAL_MS) return die(2, "that pattern is longer than 3 s");
		if (check) {
			printf("ok: %d items, %.0f ms\n", n, total);
			return 0;
		}
		if (!lockPath || !lockPath[0]) return die(2, "--lock FILE is required: it is what keeps two flashes from running at once");

		const char *why;
		int rc = ready(&why);
		if (rc) return die(rc, why);

		// One flash at a time; the file is the person's own and a plain file.
		lockfd = open(lockPath, O_RDWR | O_CREAT | O_NOFOLLOW, 0600);
		struct stat st;
		if (lockfd < 0 || fstat(lockfd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_uid != getuid())
			return die(6, "the lock file is not a plain file of this user");
		if (flock(lockfd, LOCK_EX | LOCK_NB) != 0) return die(7, "another flash is running");
		clock_gettime(CLOCK_MONOTONIC, &startedAt);

		// A journal left by a flash that was killed hard (the guard process killed too): when the keyboard is still
		// at the last level that flash set, nobody has touched it since, so the level to go back to is the one
		// the journal names. When it is anywhere else the person changed it, and what it is now is theirs.
		orig = getLevel();
		if (!(orig >= 0 && orig <= 1)) return die(6, "cannot read the keyboard's level");
		char buf[64] = {0};
		double jo, jl;
		if (pread(lockfd, buf, sizeof buf - 1, 0) > 0 && sscanf(buf, "%lf %lf", &jo, &jl) == 2 && jo >= 0 && jo <= 1 && jl >= 0 && jl <= 1 &&
			fabs(orig - jl) <= 0.01 && fabs(orig - jo) > 0.01) {
			if (!restoreTo((float)jo)) return die(6, "cannot put back the level a killed flash left");
			orig = (float)jo;
			if (trace) printf("repaired a killed flash: the keyboard was left at %.3f, back to %.3f\n", jl, jo);
		}
		peak = orig < 0.5f ? 1.0f : 0.0f; // from dim up to full, from bright down to dark: always the clearer change
		journal(orig, orig);
		if (trace) printf("keyboard %llu: level %.3f, peak %.1f, auto-brightness %d, dimmed %d\n", kb, orig, peak, flag("isAutoBrightnessEnabledForKeyboard:"), flag("isBacklightDimmedOnKeyboard:"));

		// The ways back are in place before the first change: the signals, the watcher with the watchdog, the guard.
		if (pipe(selfpipe) != 0) return die(6, "cannot set up the signal pipe");
		(void)fcntl(selfpipe[0], F_SETFD, FD_CLOEXEC);
		(void)fcntl(selfpipe[1], F_SETFD, FD_CLOEXEC);
		struct sigaction sa;
		memset(&sa, 0, sizeof sa);
		sa.sa_handler = onSignal;
		sigemptyset(&sa.sa_mask);
		sa.sa_flags = SA_RESTART;
		int sigs[] = {SIGTERM, SIGINT, SIGHUP, SIGQUIT};
		for (size_t i = 0; i < sizeof sigs / sizeof sigs[0]; i++) sigaction(sigs[i], &sa, NULL);
		pthread_t th;
		if (pthread_create(&th, NULL, watcher, NULL) != 0) {
			clearJournal(lockfd);
			return die(6, "cannot start the watchdog");
		}
		pthread_detach(th);
		if (!startGuard()) { // no net, no flash
			pthread_mutex_lock(&mu);
			aborting = true;
			pthread_mutex_unlock(&mu);
			clearJournal(lockfd);
			return die(6, "cannot start the guard process");
		}

		bool played = play(items, n);
		pthread_mutex_lock(&mu);
		bool back = finish();
		pthread_mutex_unlock(&mu);
		if (trace) printf("restored: reads %.3f (was %.3f)\n", getLevel(), orig);
		fflush(stdout);
		if (!back) return die(6, "the keyboard's level did not come back (the guard process will try again)");
		if (!played) return die(6, "the keyboard refused a level");
		return 0;
	}
}
