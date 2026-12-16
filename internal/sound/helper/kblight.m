// aivoicebus-kblight: flashes the built-in keyboard backlight of a MacBook, and always puts it back exactly as
// it found it.
//
// Built on the Mac that uses it, once, from this file (aivoicebus light on), because the backlight is reached
// through the private CoreBrightness framework and aivoicebus itself is a static Go binary without cgo. The
// framework is opened at run time and every call is checked against the signature this was written for, so a
// later macOS that changes the private API makes this refuse (exit 3), never guess.
//
//   aivoicebus-kblight --lock FILE [--result FILE] [--trace] ITEM...    flash
//   aivoicebus-kblight --probe                          say which keyboard it finds, change nothing
//   aivoicebus-kblight --check ITEM...                  validate a pattern, touch nothing (no framework)
//   ITEM = AMOUNT,HOLD_MS[,RAMP_MS]
//     go to AMOUNT (0 = the level the keyboard has now, 1 = as far from it as it can go) over RAMP_MS
//     milliseconds (default 0: at once), then stay HOLD_MS; the keyboard is put back at the end.
//
// What it changes is the brightness, and, only when macOS will not take a level without it, auto-brightness for the
// length of the flash ("Adjust keyboard brightness in low light"). Nothing else: not the idle-dim time, and a
// level is set as a transient one (commit NO), never saved as the person's own choice.
//
// macOS holds the keyboard at 0 when it judges the room too bright for the backlight, and then ignores a level that is
// set by hand while auto-brightness is on: the call says yes and the level reads back unchanged (the daemon logs
// "Manual keyboard brightness adjustment not allowed"). So the first level that should change what the keyboard
// shows is read back; when it did not take and auto-brightness is on, auto-brightness is switched off, the level is
// set again, and at the end the original level is set and auto-brightness is switched on again. A level that does not
// take even then is a flash that cannot show: the keyboard is put back and the helper says so (exit 8).
//
// Safety, in the order a problem can come:
//  - A pattern is at most 16 items and 3 s; nothing is touched when the arguments are wrong (exit 2).
//  - One flash at a time: the lock file (flock) makes a second helper stop at once (exit 7). The file also holds a
//    journal of the level to go back to and of whether auto-brightness was switched off, so a flash that was killed
//    hard is repaired by the next one.
//  - A signal (TERM, INT, HUP, QUIT) puts the level back, auto-brightness on again if it was switched off, and exits;
//    so does the watchdog, 4.5 s after the start, whatever the helper is doing.
//  - A guard process (this program again, --guard) is started first and holds the original level. It puts the level
//    and auto-brightness back when the helper dies without saying it finished (kill -9, a crash), and when the helper
//    hangs for 6 s it kills it first. It ignores the signals a terminal sends; only SIGKILL stops it, and it ends by
//    itself after 6 s. Whether auto-brightness is off is written to the journal before it is switched off.
//  - The level is read back after it is restored, and set again if it did not take; auto-brightness is read back
//    after it is switched on, and again if it did not take.
//
// --result FILE keeps one line about how the last flash went (at=UNIX_SECONDS result=shown|shown-auto-off|ignored|
// unchecked level=.. auto=.. saturated=..), for `aivoicebus light`; the file is the person's own and a plain file.
//
// Exit: 0 played (or probed), 2 usage, 3 the private API is not what this expects, 4 no built-in backlit keyboard,
// 5 the lid is closed, 6 a level could not be read, set or restored (or the lock or guard could not be set up),
// 7 another flash is running (this one is dropped), 8 the keyboard took no level: nothing showed, 9 the watchdog
// ended it, 128+N killed by signal N.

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

static int autoWas = -1;         // auto-brightness when the flash began: 1 on, 0 off, -1 this macOS does not say
static bool autoOff;             // this process switched auto-brightness off and has not switched it on again
static bool proven, viaAuto;     // a level that changed what the keyboard shows has been read back; it took only with auto-brightness off
static bool refused;             // the keyboard took no level that should have changed what it shows
static bool triedAuto;           // auto-brightness was switched off to try again
static const char *resultPath;   // --result FILE
static int saturatedAtStart = -1;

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
	{"isAutoBrightnessEnabledForKeyboard:", "B24@0:8Q16", false},
	{"enableAutoBrightness:forKeyboard:", "B28@0:8B16Q20", false}, // switched off for a flash macOS would ignore, and on again
	{"isBacklightDimmedOnKeyboard:", "B24@0:8Q16", false},
	{"isBacklightSuppressedOnKeyboard:", "B24@0:8Q16", false}, // read to say so, never changed
	{"isBacklightSaturatedOnKeyboard:", "B24@0:8Q16", false},
};

// The keyboard behind the calls below is CoreBrightness's. The tests build this file with -DKBLIGHT_BACKEND='"kbsim.h"'
// to put a pretend one in its place (internal/sound/testdata/kbsim.h), so the journal, the guard and the way
// auto-brightness is put back can be run for real without a keyboard; the helper that is shipped is built without it.
#ifdef KBLIGHT_BACKEND
#include KBLIGHT_BACKEND
#else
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

// setAuto switches auto-brightness on or off; false when this macOS has no such call or it refused.
static bool setAuto(bool on) {
	if (!have("enableAutoBrightness:forKeyboard:")) return false;
	return ((BOOL (*)(id, SEL, BOOL, unsigned long long))objc_msgSend)(client, sel_registerName("enableAutoBrightness:forKeyboard:"), on ? YES : NO, kb);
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
#endif // KBLIGHT_BACKEND

// getAuto: 1 auto-brightness is on, 0 off, -1 this macOS does not say.
static int getAuto(void) { return flag("isAutoBrightnessEnabledForKeyboard:"); }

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

// The lock file holds "ORIGINAL LAST AUTOOFF\n" while a flash is under way: the level to go back to, the last one set,
// and 1 when auto-brightness has been switched off (it is written before it is switched off, so a process that dies in
// the next instruction still leaves word that it must be switched on again). A file that is not empty when the lock is
// taken is a flash that was killed before it could finish; one written by an earlier release has no third word, which is 0.

static bool journal(float original, float last, int off) {
	char buf[64];
	int n = snprintf(buf, sizeof buf, "%.9f %.9f %d\n", original, last, off);
	if (lockfd < 0 || n <= 0 || pwrite(lockfd, buf, (size_t)n, 0) != n) return false;
	(void)ftruncate(lockfd, n);
	return true;
}

static void clearJournal(int fd) {
	if (fd >= 0) (void)ftruncate(fd, 0);
}

// readJournal reads what a flash left in the lock file: false when there is nothing, or nothing that makes sense.
static bool readJournal(int fd, double *original, double *last, int *off) {
	char buf[64] = {0};
	*off = 0;
	if (fd < 0 || pread(fd, buf, sizeof buf - 1, 0) <= 0) return false;
	int n = sscanf(buf, "%lf %lf %d", original, last, off);
	if (n < 2 || !(*original >= 0 && *original <= 1 && *last >= 0 && *last <= 1)) return false;
	if (n < 3) *off = 0;
	return true;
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

// autoOnAgain switches auto-brightness on and reads the setting back; it tries again when it did not take.
static bool autoOnAgain(void) {
	for (int i = 0; i < 4; i++) {
		setAuto(true);
		sleepMS(i == 0 ? 10 : 40);
		if (getAuto() == 1) return true;
	}
	return false;
}

// putBack is the way back: the original level, and auto-brightness on again when it was switched off. With
// auto-brightness off the keyboard is put to the original level first, so that it never shows the flash's level once
// the system takes the keyboard back; with it on again the level is the system's own. It must hold mu. false:
// something did not come back (the guard is then left to do it).
static bool putBack(void) {
	if (autoOff) {
		setLevel(orig);
		sleepMS(8);
		if (!autoOnAgain()) return false;
		autoOff = false;
		(void)journal(orig, orig, 0);
		return true;
	}
	return restoreTo(orig);
}

// finish puts everything back, then tells the guard it can stand down. It must hold mu.
static bool finish(void) {
	aborting = true;
	if (!putBack()) return false;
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
	double jo, jl;
	int off = 0;
	pthread_mutex_lock(&mu);
	orig = original;
	autoOff = readJournal(lfd, &jo, &jl, &off) && off != 0; // the helper wrote it before it switched auto-brightness off
	ok = putBack();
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

// took says whether the keyboard now reads v: it may take a few milliseconds to.
static bool took(float v) {
	for (int i = 0; i < 3; i++) {
		if (fabsf(getLevel() - v) <= 0.02f) return true;
		sleepMS(8);
	}
	return false;
}

// autoOffNow switches auto-brightness off for the rest of the flash. The journal says so first, so that the guard and
// a later flash switch it on again even when this process dies in the next instruction. It must hold mu. false: it is
// as it was (auto-brightness on, the journal saying so).
static bool autoOffNow(void) {
	if (!journal(orig, orig, 1)) return false;
	autoOff = true; // from here on the way back must switch it on
	setAuto(false);
	sleepMS(10);
	if (getAuto() == 0) {
		triedAuto = true;
		return true;
	}
	if (autoOnAgain()) {
		autoOff = false;
		(void)journal(orig, orig, 0);
	}
	return false;
}

// put sets the keyboard to a share of the way from its original level to the peak. The first level that should
// change what the keyboard shows is read back (see the top of this file): when it did not take and auto-brightness
// is on, auto-brightness is switched off and the level is set again; when it still did not take, the flash cannot
// show, and put says so by refusing (refused), which ends it.
static bool put(double amount) {
	pthread_mutex_lock(&mu);
	if (aborting) {
		pthread_mutex_unlock(&mu);
		return false;
	}
	float v = orig + (float)amount * (peak - orig);
	v = v < 0 ? 0 : (v > 1 ? 1 : v);
	bool ok = setLevel(v);
	if (ok && !proven && fabsf(v - orig) >= 0.1f) {
		if (took(v)) {
			proven = true;
		} else {
			if (trace) printf("t=%4.0fms set %.3f, reads %.3f: macOS ignored it (auto-brightness %d, saturated %d)\n", msSince(&startedAt), v, getLevel(), getAuto(), flag("isBacklightSaturatedOnKeyboard:"));
			if (getAuto() == 1 && have("enableAutoBrightness:forKeyboard:") && !autoOff && autoOffNow()) {
				if (trace) printf("t=%4.0fms auto-brightness off for the flash\n", msSince(&startedAt));
				setLevel(v);
				if (took(v)) {
					proven = viaAuto = true;
				}
			}
			if (!proven) {
				refused = true;
				ok = false;
			}
		}
	}
	if (ok) (void)journal(orig, v, autoOff ? 1 : 0); // when it fails the earlier word stays: auto-brightness off was written before it was switched
	if (trace && ok) printf("t=%4.0fms set %.3f, reads %.3f\n", msSince(&startedAt), v, getLevel());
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

// writeResult keeps one line about how this flash went in the --result file (the person's own, a plain file).
static void writeResult(const char *res) {
	if (!resultPath || !resultPath[0]) return;
	int fd = open(resultPath, O_WRONLY | O_CREAT | O_NOFOLLOW, 0600);
	if (fd < 0) return;
	struct stat st;
	if (fstat(fd, &st) == 0 && S_ISREG(st.st_mode) && st.st_uid == getuid()) {
		char buf[160];
		int n = snprintf(buf, sizeof buf, "at=%ld result=%s level=%.3f auto=%d saturated=%d\n", (long)time(NULL), res, orig, autoWas, saturatedAtStart);
		if (n > 0 && pwrite(fd, buf, (size_t)n, 0) == n) (void)ftruncate(fd, n);
	}
	close(fd);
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
			} else if (strcmp(argv[i], "--result") == 0 && i + 1 < argc) {
				resultPath = argv[++i];
			} else if (n < MAX_ITEMS && argv[i][0] != '-' && parseItem(argv[i], &items[n])) {
				total += items[n].holdMS + items[n].rampMS;
				n++;
			} else {
				return die(2, "usage: aivoicebus-kblight (--probe | --check ITEM... | --lock FILE [--result FILE] [--trace] ITEM...), ITEM = AMOUNT,HOLD_MS[,RAMP_MS] (at most 16 items, 3 s in all)");
			}
		}
		if (probe && (n > 0 || check)) return die(2, "--probe takes nothing else");
		if (probe) {
			const char *why;
			int rc = ready(&why);
			if (rc) return die(rc, why);
			printf("keyboard id=%llu builtin=1 level=%.3f auto=%d dimmed=%d suppressed=%d saturated=%d autoctl=%d lid=%s\n", kb, getLevel(), getAuto(),
				   flag("isBacklightDimmedOnKeyboard:"), flag("isBacklightSuppressedOnKeyboard:"), flag("isBacklightSaturatedOnKeyboard:"),
				   have("enableAutoBrightness:forKeyboard:") ? 1 : 0, lidClosed() == 0 ? "open" : "unknown");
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

		// A journal left by a flash that was killed hard (the guard process killed too). When it says auto-brightness
		// was switched off and it still is, it is switched on again, and the keyboard goes back to the level the journal
		// names if it is still at the last level that flash set (nobody has touched it since). Otherwise, when the
		// keyboard is still at the last level that flash set, the level to go back to is the one the journal names.
		// When it is anywhere else the person changed it, and what it is now is theirs.
		orig = getLevel();
		if (!(orig >= 0 && orig <= 1)) return die(6, "cannot read the keyboard's level");
		double jo, jl;
		int joff;
		if (readJournal(lockfd, &jo, &jl, &joff)) {
			bool untouched = fabs(orig - jl) <= 0.01 && fabs(orig - jo) > 0.01;
			if (joff) {
				if (getAuto() == 0) {
					if (untouched) (void)setLevel((float)jo);
					if (!autoOnAgain()) return die(6, "cannot switch auto-brightness on again, which a killed flash switched off");
					if (trace) printf("repaired a killed flash: auto-brightness was left off, switched on again\n");
				}
				orig = getLevel(); // with auto-brightness on again the level is the system's
			} else if (untouched) {
				if (!restoreTo((float)jo)) return die(6, "cannot put back the level a killed flash left");
				orig = (float)jo;
				if (trace) printf("repaired a killed flash: the keyboard was left at %.3f, back to %.3f\n", jl, jo);
			}
		}
		autoWas = getAuto();
		saturatedAtStart = flag("isBacklightSaturatedOnKeyboard:");
		peak = orig < 0.5f ? 1.0f : 0.0f; // from dim up to full, from bright down to dark: always the clearer change
		(void)journal(orig, orig, 0);
		if (trace) printf("keyboard %llu: level %.3f, peak %.1f, auto-brightness %d, dimmed %d, suppressed %d, saturated %d\n", kb, orig, peak, autoWas, flag("isBacklightDimmedOnKeyboard:"), flag("isBacklightSuppressedOnKeyboard:"), saturatedAtStart);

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
		if (refused) {
			writeResult("ignored");
			char msg[320];
			const char *how = autoWas == 1 ? (triedAuto ? " with auto-brightness on and with it switched off for the flash" : " with auto-brightness on, and it could not be switched off for the flash")
										   : (autoWas == 0 ? " with auto-brightness off" : "");
			snprintf(msg, sizeof msg, "the keyboard took no level: macOS held it at %.3f and ignored a level%s; nothing showed", orig, how);
			return die(8, msg);
		}
		if (!played) return die(6, "the keyboard refused a level");
		const char *res = proven ? (viaAuto ? "shown-auto-off" : "shown") : "unchecked";
		writeResult(res);
		printf("flash: %s\n", viaAuto ? "shown, with auto-brightness switched off for it and put back" : (proven ? "shown" : "not checked: no level of it changed what the keyboard shows"));
		return 0;
	}
}
