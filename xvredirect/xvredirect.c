// xvredirect: sends Dragon Ball Xenoverse (PC) to a private server without
// changing any game file.
//
// The game looks up the name of its server with gethostbyname() and connects
// to it with connect(), both imported from ws2_32.dll by the executable. This
// DLL replaces those two entries of the executable's import table:
//
//   - a look-up of the game's own server name returns the address of the
//     private server ([server] host of xvredirect.ini);
//   - a connection to that address on the game's own port (443) goes to the
//     private server's port ([server] port) instead.
//
// The game's server name is recognised by its hash (game_names below), so the
// name itself is not part of this source. The optional [game] names and port
// replace the built-in values (another release of the game, tests).
//
// Nothing else changes: other names are left alone, connections to other
// ports (the online Hall servers given by the private server, Steam,
// peer-to-peer) keep their port, HTTPS and encryption stay as they are, and
// the game's code is never patched.
//
// The import table is changed only once the game runs (its first window
// exists, or it creates DirectInput): the Steam DRM wrapper of the executable
// checks the image in memory when it starts, so nothing is changed before.
// The game connects to its server much later (title screen).
//
// The settings are read from xvredirect.ini, next to this DLL; with [log]
// debug=1, a few lines (no player data) are written to xvredirect.log.
//
// The DLL goes in the game folder as dinput8.dll, which the game loads at
// start (the DirectInput calls are passed to the system's dinput8.dll). With
// an ASI loader already there, the same file works as xvredirect.asi.
//
// It is built without any C runtime or Windows SDK (see build.sh), so it
// declares the few types and functions it uses itself.

typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
typedef unsigned long long u64;
typedef int BOOL;
typedef void *HANDLE;
typedef void *HMODULE;
typedef long HRESULT;
typedef unsigned int SOCKET;

#define WINAPI __stdcall
#define IMPORT __declspec(dllimport)

typedef struct {
	u16 year, month, weekday, day, hour, minute, second, ms;
} SYSTEMTIME;

typedef BOOL(WINAPI *WNDENUMPROC)(HANDLE, long);
typedef u32(WINAPI *THREADPROC)(void *);

IMPORT BOOL WINAPI CloseHandle(HANDLE);
IMPORT HANDLE WINAPI CreateFileA(const char *, u32, u32, void *, u32, u32, HANDLE);
IMPORT HANDLE WINAPI CreateThread(void *, u32, THREADPROC, void *, u32, u32 *);
IMPORT BOOL WINAPI DisableThreadLibraryCalls(HMODULE);
IMPORT u32 WINAPI GetCurrentProcessId(void);
IMPORT void WINAPI GetLocalTime(SYSTEMTIME *);
IMPORT u32 WINAPI GetModuleFileNameA(HMODULE, char *, u32);
IMPORT HMODULE WINAPI GetModuleHandleA(const char *);
IMPORT u32 WINAPI GetPrivateProfileStringA(const char *, const char *, const char *, char *, u32, const char *);
IMPORT void *WINAPI GetProcAddress(HMODULE, const char *);
IMPORT u32 WINAPI GetSystemDirectoryA(char *, u32);
IMPORT HMODULE WINAPI LoadLibraryA(const char *);
IMPORT void WINAPI Sleep(u32);
IMPORT BOOL WINAPI VirtualProtect(void *, u32, u32, u32 *);
IMPORT BOOL WINAPI WriteFile(HANDLE, const void *, u32, u32 *, void *);

IMPORT BOOL WINAPI EnumWindows(WNDENUMPROC, long);
IMPORT u32 WINAPI GetWindowThreadProcessId(HANDLE, u32 *);

// --- Winsock ---

#define AF_INET 2
#define ORD_CONNECT 4
#define ORD_GETHOSTBYNAME 52

struct hostent {
	char *h_name;
	char **h_aliases;
	short h_addrtype;
	short h_length;
	char **h_addr_list;
};

struct sockaddr_in {
	u16 sin_family;
	u16 sin_port; // network byte order
	u32 sin_addr; // network byte order
	u8 sin_zero[8];
};

typedef struct hostent *(WINAPI *gethostbyname_fn)(const char *);
typedef int(WINAPI *connect_fn)(SOCKET, const struct sockaddr_in *, int);

// --- small helpers (no C runtime) ---

static char lower(char c) { return c >= 'A' && c <= 'Z' ? (char)(c + 32) : c; }

static int streq(const char *a, const char *b) {
	while (*a && *a == *b) a++, b++;
	return *a == *b;
}

static int ieq(const char *a, const char *b) {
	while (*a && lower(*a) == lower(*b)) a++, b++;
	return lower(*a) == lower(*b);
}

// name_hash is the FNV-1a hash (64-bit) of the first n characters of s (all
// of them with n = -1), ignoring case.
static u64 name_hash(const char *s, u32 n) {
	u64 h = 0xcbf29ce484222325ull;
	for (u32 i = 0; i < n && s[i]; i++) h = (h ^ (u8)lower(s[i])) * 0x100000001b3ull;
	return h;
}

static char *put(char *p, char *end, const char *s) {
	while (s && *s && p < end) *p++ = *s++;
	return p;
}

static char *put_num(char *p, char *end, u32 v, int width) {
	char d[10];
	int n = 0;
	do d[n++] = (char)('0' + v % 10), v /= 10;
	while (v && n < 10);
	while (width-- > n && p < end) *p++ = '0';
	while (n && p < end) *p++ = d[--n];
	return p;
}

static u16 swap16(u16 v) { return (u16)(v << 8 | v >> 8); }

static int parse_port(const char *s, u16 *out) {
	u32 v = 0;
	if (!*s) return 0;
	for (; *s; s++) {
		if (*s < '0' || *s > '9' || (v = v * 10 + (u32)(*s - '0')) > 65535) return 0;
	}
	if (!v) return 0;
	*out = (u16)v;
	return 1;
}

// parse_ipv4 reads a dotted IPv4 address, in network byte order.
static int parse_ipv4(const char *s, u32 *out) {
	u32 ip = 0;
	for (int i = 0; i < 4; i++) {
		u32 v = 0;
		int digits = 0;
		for (; *s >= '0' && *s <= '9'; s++) {
			if (++digits > 3 || (v = v * 10 + (u32)(*s - '0')) > 255) return 0;
		}
		if (!digits || *s != (i < 3 ? '.' : 0)) return 0;
		ip |= v << (8 * i);
		if (i < 3) s++;
	}
	*out = ip;
	return 1;
}

// --- settings ---

static char ini_path[600];
static char log_path[600];
static char server_host[256];
static u16 server_port; // host byte order
// The game's own server name(s), by hash, and port.
static u64 game_names[8] = {0xbc83cb2b60f6bc4dull};
static u32 game_name_count = 1;
static u16 game_port; // host byte order
static int debug;
static int configured;

static void log_line(const char *a, const char *b, const char *c) {
	if (!debug) return;
	char line[512], *p = line, *end = line + sizeof line - 2;
	SYSTEMTIME t;
	GetLocalTime(&t);
	p = put_num(p, end, t.year, 4), p = put(p, end, "-"), p = put_num(p, end, t.month, 2);
	p = put(p, end, "-"), p = put_num(p, end, t.day, 2), p = put(p, end, " ");
	p = put_num(p, end, t.hour, 2), p = put(p, end, ":"), p = put_num(p, end, t.minute, 2);
	p = put(p, end, ":"), p = put_num(p, end, t.second, 2), p = put(p, end, " ");
	p = put(p, end, a), p = put(p, end, b), p = put(p, end, c);
	*p++ = '\r', *p++ = '\n';
	// FILE_APPEND_DATA, shared read/write, OPEN_ALWAYS, FILE_ATTRIBUTE_NORMAL
	HANDLE h = CreateFileA(log_path, 4, 3, 0, 4, 0x80, 0);
	if (h == (HANDLE)-1) return;
	u32 written;
	WriteFile(h, line, (u32)(p - line), &written, 0);
	CloseHandle(h);
}

static const char *num(u32 v) {
	static char buf[12];
	*put_num(buf, buf + 11, v, 1) = 0;
	return buf;
}

static void load_config(HMODULE self) {
	u32 n = GetModuleFileNameA(self, ini_path, sizeof ini_path - 32);
	if (!n || n >= sizeof ini_path - 32) return;
	while (n && ini_path[n - 1] != '\\' && ini_path[n - 1] != '/') n--;
	for (u32 i = 0; i < n; i++) log_path[i] = ini_path[i];
	*put(log_path + n, log_path + sizeof log_path - 1, "xvredirect.log") = 0;
	*put(ini_path + n, ini_path + sizeof ini_path - 1, "xvredirect.ini") = 0;

	char buf[16];
	GetPrivateProfileStringA("log", "debug", "0", buf, sizeof buf, ini_path);
	debug = buf[0] == '1';
	GetPrivateProfileStringA("server", "host", "", server_host, sizeof server_host, ini_path);
	GetPrivateProfileStringA("server", "port", "", buf, sizeof buf, ini_path);
	int ok = parse_port(buf, &server_port);
	char names[512];
	GetPrivateProfileStringA("game", "names", "", names, sizeof names, ini_path);
	if (names[0]) {
		game_name_count = 0;
		for (const char *p = names; *p && game_name_count < 8;) {
			while (*p == ' ' || *p == ',' || *p == '\t') p++;
			const char *q = p;
			while (*q && *q != ' ' && *q != ',' && *q != '\t') q++;
			if (q > p) game_names[game_name_count++] = name_hash(p, (u32)(q - p));
			p = q;
		}
	}
	GetPrivateProfileStringA("game", "port", "443", buf, sizeof buf, ini_path);
	ok = ok && parse_port(buf, &game_port);
	configured = ok && server_host[0] && game_name_count;
	if (configured)
		log_line("loaded: server ", server_host, "");
	else
		log_line("not active: xvredirect.ini is missing or incomplete", "", "");
}

// is_game_name reports whether name is one of the game's own server names.
static int is_game_name(const char *name) {
	u64 h = name_hash(name, (u32)-1);
	for (u32 i = 0; i < game_name_count; i++)
		if (game_names[i] == h) return 1;
	return 0;
}

// Addresses given for the game's server names: connections to them on the
// game's port are moved to the private server's port.
static volatile u32 known_addr[8];
static volatile u32 known_count;

static void remember(u32 ip) {
	u32 n = known_count < 8 ? known_count : 8;
	for (u32 i = 0; i < n; i++)
		if (known_addr[i] == ip) return;
	known_addr[known_count % 8] = ip;
	known_count++;
}

static int is_known(u32 ip) {
	u32 n = known_count < 8 ? known_count : 8;
	for (u32 i = 0; i < n; i++)
		if (known_addr[i] == ip) return 1;
	return 0;
}

// --- hooks ---

static gethostbyname_fn real_gethostbyname;
static connect_fn real_connect;

static struct hostent fixed_host; // answer when the server is an IPv4 address
static char *fixed_aliases[1];
static char *fixed_list[2];
static u32 fixed_addr;

static struct hostent *WINAPI hook_gethostbyname(const char *name) {
	if (!name || !is_game_name(name)) return real_gethostbyname(name);
	u32 ip;
	if (parse_ipv4(server_host, &ip)) {
		fixed_addr = ip;
		fixed_list[0] = (char *)&fixed_addr;
		fixed_list[1] = 0;
		fixed_aliases[0] = 0;
		fixed_host.h_name = server_host;
		fixed_host.h_aliases = fixed_aliases;
		fixed_host.h_addrtype = AF_INET;
		fixed_host.h_length = 4;
		fixed_host.h_addr_list = fixed_list;
		remember(ip);
		log_line("server name looked up: answered ", server_host, "");
		return &fixed_host;
	}
	struct hostent *h = real_gethostbyname(server_host);
	if (h && h->h_addrtype == AF_INET && h->h_length == 4) {
		for (char **a = h->h_addr_list; *a; a++) {
			const u8 *b = (const u8 *)*a;
			remember((u32)b[0] | (u32)b[1] << 8 | (u32)b[2] << 16 | (u32)b[3] << 24);
		}
	}
	log_line(h ? "server name looked up: resolved " : "server name looked up: cannot resolve ", server_host, "");
	return h;
}

static int WINAPI hook_connect(SOCKET s, const struct sockaddr_in *a, int len) {
	if (a && len >= (int)sizeof *a && a->sin_family == AF_INET && server_port != game_port &&
	    swap16(a->sin_port) == game_port && is_known(a->sin_addr)) {
		struct sockaddr_in to;
		to.sin_family = AF_INET;
		to.sin_port = swap16(server_port);
		to.sin_addr = a->sin_addr;
		for (int i = 0; i < 8; i++) to.sin_zero[i] = 0;
		log_line("connection to the server moved to port ", num(server_port), "");
		return real_connect(s, &to, (int)sizeof to);
	}
	return real_connect(s, a, len);
}

// patch_slot points one import entry to a hook; real receives the function
// the entry pointed to.
static int patch_slot(u32 *slot, void *hook, void **real) {
	u32 cur = *slot, old;
	if (cur == (u32)hook) return 0;
	if (!VirtualProtect(slot, 4, 0x04 /* PAGE_READWRITE */, &old)) return 0;
	*real = (void *)cur; // before the entry, so that the hook never sees NULL
	*slot = (u32)hook;
	VirtualProtect(slot, 4, old, &old);
	return 1;
}

// hook_module hooks gethostbyname and connect in the import table of a
// module (PE32). Entries the loader has not filled yet are skipped.
static int hook_module(u8 *base) {
	if (!base || *(u16 *)base != 0x5A4D) return 0;
	u8 *nt = base + *(u32 *)(base + 0x3C);
	u8 *opt = nt + 24;
	if (*(u32 *)nt != 0x4550 || *(u16 *)opt != 0x10B || *(u32 *)(opt + 92) < 2) return 0;
	u32 rva = *(u32 *)(opt + 104);
	if (!rva) return 0;
	void *ws_gethostbyname = 0, *ws_connect = 0;
	int n = 0;
	for (u8 *d = base + rva;; d += 20) {
		u32 names = *(u32 *)d, dll = *(u32 *)(d + 12), first = *(u32 *)(d + 16);
		if (!dll && !first) break;
		const char *dllname = (const char *)base + dll;
		if (!ieq(dllname, "ws2_32.dll") && !ieq(dllname, "wsock32.dll")) continue;
		u32 *iat = (u32 *)(base + first);
		u32 *thunks = names ? (u32 *)(base + names) : 0;
		if (!thunks) {
			HMODULE ws = GetModuleHandleA(dllname);
			ws_gethostbyname = ws ? GetProcAddress(ws, "gethostbyname") : 0;
			ws_connect = ws ? GetProcAddress(ws, "connect") : 0;
		}
		for (u32 i = 0; thunks ? thunks[i] : iat[i]; i++) {
			int which = 0;
			if (thunks) {
				u32 t = thunks[i];
				if (iat[i] == t) continue; // not filled by the loader yet
				if (t & 0x80000000) {
					u32 ord = t & 0xFFFF;
					which = ord == ORD_GETHOSTBYNAME ? 1 : ord == ORD_CONNECT ? 2 : 0;
				} else {
					const char *fn = (const char *)base + t + 2;
					which = streq(fn, "gethostbyname") ? 1 : streq(fn, "connect") ? 2 : 0;
				}
			} else if (iat[i]) {
				which = (void *)iat[i] == ws_gethostbyname ? 1 : (void *)iat[i] == ws_connect ? 2 : 0;
			}
			if (which == 1) n += patch_slot(&iat[i], (void *)hook_gethostbyname, (void **)&real_gethostbyname);
			if (which == 2) n += patch_slot(&iat[i], (void *)hook_connect, (void **)&real_connect);
		}
	}
	return n;
}

static volatile long hook_lock;

static void hook_game(void) {
	if (!configured) return;
	while (__sync_lock_test_and_set(&hook_lock, 1)) Sleep(0);
	int n = hook_module((u8 *)GetModuleHandleA(0));
	__sync_lock_release(&hook_lock);
	if (n) log_line("hooked ", num((u32)n), " import entries of the game");
}

static BOOL WINAPI is_own_window(HANDLE hwnd, long found) {
	u32 pid = 0;
	GetWindowThreadProcessId(hwnd, &pid);
	if (pid != GetCurrentProcessId()) return 1;
	*(int *)found = 1;
	return 0;
}

// wait_for_window hooks the game once it has a window (after its start).
static u32 WINAPI wait_for_window(void *arg) {
	(void)arg;
	for (int i = 0; i < 36000; i++) { // one hour at most
		int found = 0;
		EnumWindows(is_own_window, (long)&found);
		if (found) break;
		Sleep(100);
	}
	hook_game();
	return 0;
}

BOOL WINAPI DllMain(HMODULE self, u32 reason, void *reserved) {
	(void)reserved;
	if (reason == 1 /* DLL_PROCESS_ATTACH */) {
		DisableThreadLibraryCalls(self);
		load_config(self);
		if (configured) {
			HANDLE t = CreateThread(0, 0, wait_for_window, 0, 0, 0);
			if (t) CloseHandle(t);
		}
	}
	return 1;
}

// --- dinput8.dll exports, passed to the system's dinput8.dll ---

static HMODULE system_dinput8;

static void *system_fn(const char *name) {
	if (!system_dinput8) {
		char path[300];
		u32 n = GetSystemDirectoryA(path, 260);
		if (!n || n >= 260) return 0;
		*put(path + n, path + sizeof path - 1, "\\dinput8.dll") = 0;
		system_dinput8 = LoadLibraryA(path);
		if (!system_dinput8) return 0;
	}
	return GetProcAddress(system_dinput8, name);
}

#define E_FAIL ((HRESULT)0x80004005)

HRESULT WINAPI DirectInput8Create(HMODULE inst, u32 version, const void *iid, void **out, void *outer) {
	typedef HRESULT(WINAPI * fn_t)(HMODULE, u32, const void *, void **, void *);
	hook_game(); // the game runs: its start-up check is over
	fn_t f = (fn_t)system_fn("DirectInput8Create");
	if (!f) {
		if (out) *out = 0;
		return E_FAIL;
	}
	return f(inst, version, iid, out, outer);
}

HRESULT WINAPI DllCanUnloadNow(void) {
	typedef HRESULT(WINAPI * fn_t)(void);
	fn_t f = (fn_t)system_fn("DllCanUnloadNow");
	return f ? f() : 1 /* S_FALSE */;
}

HRESULT WINAPI DllGetClassObject(const void *clsid, const void *iid, void **out) {
	typedef HRESULT(WINAPI * fn_t)(const void *, const void *, void **);
	fn_t f = (fn_t)system_fn("DllGetClassObject");
	if (!f) {
		if (out) *out = 0;
		return (HRESULT)0x80040111; // CLASS_E_CLASSNOTAVAILABLE
	}
	return f(clsid, iid, out);
}

HRESULT WINAPI DllRegisterServer(void) {
	typedef HRESULT(WINAPI * fn_t)(void);
	fn_t f = (fn_t)system_fn("DllRegisterServer");
	return f ? f() : E_FAIL;
}

HRESULT WINAPI DllUnregisterServer(void) {
	typedef HRESULT(WINAPI * fn_t)(void);
	fn_t f = (fn_t)system_fn("DllUnregisterServer");
	return f ? f() : E_FAIL;
}

const void *WINAPI GetdfDIJoystick(void) {
	typedef const void *(WINAPI * fn_t)(void);
	fn_t f = (fn_t)system_fn("GetdfDIJoystick");
	return f ? f() : 0;
}
