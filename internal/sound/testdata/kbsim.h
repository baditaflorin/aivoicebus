// A pretend keyboard for the tests of helper/kblight.m. The helper includes this in place of its CoreBrightness calls
// when it is built with -DKBLIGHT_BACKEND='"kbsim.h"' (the Go tests do; the helper that is shipped never is), so the
// journal, the guard, the signals and the way auto-brightness is put back run for real, as processes, without a keyboard.
//
// The keyboard is the file $KBLIGHT_SIM, "LEVEL AUTO REFUSE AUTOLEVEL\n":
//   LEVEL      what it shows now
//   AUTO       1 when auto-brightness is on
//   REFUSE     0 takes every level; 1 ignores a level while auto-brightness is on (what macOS does when it holds the
//              keyboard at 0: the call says yes and the level reads back unchanged); 2 ignores every level
//   AUTOLEVEL  the level auto-brightness puts the keyboard at whenever it is switched on
// Every call that changes it is appended to $KBLIGHT_SIM.log ("set 1.000", "auto 0", "auto 1").
//
// Knobs for what goes wrong, all in the environment:
//   KBLIGHT_SIM_NOAUTO=1       this "macOS" has no call to switch auto-brightness
//   KBLIGHT_SIM_KILL=autooff   the helper is killed (SIGKILL) right after it switched auto-brightness off; =autooff-all
//                              kills its guard process first, so nothing is left to put it back but the next flash
//   KBLIGHT_SIM_HANG=autooff   the helper hangs right after it switched auto-brightness off (holding its lock on the level)
//   KBLIGHT_SIM_LID=1          the lid is closed

#include <stdarg.h>

static void simLog(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
static void simLog(const char *fmt, ...) {
	const char *base = getenv("KBLIGHT_SIM");
	if (!base) return;
	char path[PATH_MAX], line[128];
	snprintf(path, sizeof path, "%s.log", base);
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(line, sizeof line - 1, fmt, ap);
	va_end(ap);
	if (n <= 0) return;
	line[n++] = '\n';
	int fd = open(path, O_WRONLY | O_CREAT | O_APPEND, 0600);
	if (fd >= 0) {
		(void)write(fd, line, (size_t)n);
		close(fd);
	}
}

typedef struct {
	double level, autoLevel;
	int autoOn, refuse;
} SimKeyboard;

// simOpen opens the keyboard's file and holds its lock; -1 when there is none.
static int simOpen(SimKeyboard *k) {
	const char *path = getenv("KBLIGHT_SIM");
	if (!path) return -1;
	int fd = open(path, O_RDWR);
	if (fd < 0) return -1;
	flock(fd, LOCK_EX);
	char b[128] = {0};
	if (pread(fd, b, sizeof b - 1, 0) <= 0 || sscanf(b, "%lf %d %d %lf", &k->level, &k->autoOn, &k->refuse, &k->autoLevel) != 4) {
		close(fd);
		return -1;
	}
	return fd;
}

static void simClose(int fd, const SimKeyboard *k, bool save) {
	if (save) {
		char b[128];
		int n = snprintf(b, sizeof b, "%.6f %d %d %.6f\n", k->level, k->autoOn, k->refuse, k->autoLevel);
		(void)pwrite(fd, b, (size_t)n, 0);
		(void)ftruncate(fd, n);
	}
	close(fd);
}

static bool have(const char *sel) {
	if (strcmp(sel, "enableAutoBrightness:forKeyboard:") == 0 && getenv("KBLIGHT_SIM_NOAUTO")) return false;
	for (size_t i = 0; i < sizeof api / sizeof api[0]; i++) // a selector the helper asks for must be one it declares
		if (strcmp(api[i].sel, sel) == 0) return true;
	return false;
}

static int openClient(const char **why) {
	client = nil; // the helper's handle on CoreBrightness's client: there is none here
	if (!getenv("KBLIGHT_SIM")) {
		*why = "no simulated keyboard (KBLIGHT_SIM)";
		return 3;
	}
	return 0;
}

static bool findKeyboard(void) {
	kb = 1;
	return true;
}

static int lidClosed(void) { return getenv("KBLIGHT_SIM_LID") ? 1 : 0; }

static float getLevel(void) {
	SimKeyboard k;
	int fd = simOpen(&k);
	if (fd < 0) return -1;
	simClose(fd, &k, false);
	return (float)k.level;
}

static bool setLevel(float v) {
	SimKeyboard k;
	int fd = simOpen(&k);
	if (fd < 0) return false;
	simLog("set %.3f", v);
	if (k.refuse == 0 || (k.refuse == 1 && !k.autoOn)) k.level = v; // else: ignored, and the call still says yes
	simClose(fd, &k, true);
	return true;
}

static int flag(const char *sel) {
	if (!have(sel)) return -1;
	SimKeyboard k;
	int fd = simOpen(&k);
	if (fd < 0) return -1;
	simClose(fd, &k, false);
	if (strcmp(sel, "isAutoBrightnessEnabledForKeyboard:") == 0) return k.autoOn;
	if (strcmp(sel, "isBacklightSuppressedOnKeyboard:") == 0) return k.level <= 0.0005 ? 1 : 0;
	if (strcmp(sel, "isBacklightSaturatedOnKeyboard:") == 0) return k.autoOn && k.refuse == 1 ? 1 : 0;
	return 0;
}

static bool setAuto(bool on) {
	if (!have("enableAutoBrightness:forKeyboard:")) return false;
	SimKeyboard k;
	int fd = simOpen(&k);
	if (fd < 0) return false;
	simLog("auto %d", on ? 1 : 0);
	k.autoOn = on ? 1 : 0;
	if (on) k.level = k.autoLevel; // the system takes the keyboard back
	simClose(fd, &k, true);
	const char *die = getenv("KBLIGHT_SIM_KILL"), *hang = getenv("KBLIGHT_SIM_HANG");
	if (!on && die && strncmp(die, "autooff", 7) == 0) {
		if (strcmp(die, "autooff-all") == 0) {
			char cmd[64];
			snprintf(cmd, sizeof cmd, "pkill -9 -P %d", (int)getpid()); // the guard process is this one's child
			(void)system(cmd);
			sleepMS(100);
		}
		kill(getpid(), SIGKILL);
	}
	if (!on && hang && strcmp(hang, "autooff") == 0) sleepMS(30000);
	return true;
}
