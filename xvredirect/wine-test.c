// Test program for xvredirect (see wine-test.sh). Like the game, it imports
// gethostbyname and connect from ws2_32.dll by ordinal. With -DMODE_DLL it
// imports DirectInput8Create from dinput8.dll (xvredirect installed as
// dinput8.dll); otherwise it loads xvredirect.asi itself, as an ASI loader
// does, then opens a (hidden) window. The exit code is the number of failed
// checks.

typedef unsigned int u32;
typedef unsigned short u16;
typedef void *HANDLE;
#define WINAPI __stdcall
#define IMPORT __declspec(dllimport)

IMPORT HANDLE WINAPI GetStdHandle(u32);
IMPORT int WINAPI WriteFile(HANDLE, const void *, u32, u32 *, void *);
IMPORT void WINAPI ExitProcess(u32);
IMPORT void *WINAPI LoadLibraryA(const char *);
IMPORT void *WINAPI GetModuleHandleA(const char *);
IMPORT void WINAPI Sleep(u32);
IMPORT void *WINAPI CreateWindowExA(u32, const char *, const char *, u32, int, int, int, int, void *, void *, void *, void *);

struct hostent {
	char *h_name;
	char **h_aliases;
	short h_addrtype, h_length;
	char **h_addr_list;
};
struct sockaddr_in {
	u16 family, port;
	u32 addr;
	char zero[8];
};
IMPORT int WINAPI WSAStartup(u16, void *);
IMPORT struct hostent *WINAPI gethostbyname(const char *);
IMPORT int WINAPI connect(u32, const struct sockaddr_in *, int);
IMPORT int WINAPI bind(u32, const struct sockaddr_in *, int);
IMPORT int WINAPI listen(u32, int);
IMPORT int WINAPI getpeername(u32, struct sockaddr_in *, int *);
IMPORT u32 WINAPI socket(int, int, int);
IMPORT int WINAPI closesocket(u32);

#ifdef MODE_DLL
IMPORT long WINAPI DirectInput8Create(void *, u32, const void *, void **, void *);
static const u32 IID_IDirectInput8A[4] = {0xBF798030, 0x4DA2483A, 0x645D99AA, 0x009736ED};
#endif

#define LOCALHOST 0x0100007F // 127.0.0.1, network byte order

static u32 failed;

static void out(const char *s) {
	u32 n = 0, w;
	while (s[n]) n++;
	WriteFile(GetStdHandle((u32)-11), s, n, &w, 0);
}

static void check(int ok, const char *what) {
	out(ok ? "ok   " : "FAIL ");
	out(what);
	out("\n");
	if (!ok) failed++;
}

static u16 be16(u16 v) { return (u16)(v << 8 | v >> 8); }

static int answers_localhost(const char *name) {
	struct hostent *h = gethostbyname(name);
	return h && h->h_length == 4 && *(u32 *)h->h_addr_list[0] == LOCALHOST;
}

void WINAPI start(void) {
	static char wsa[512];
	WSAStartup(0x202, wsa);
	// Nothing changes before the program runs (has a window or DirectInput).
#ifdef MODE_DLL
	check(!answers_localhost("game-a.example"), "dinput8.dll: nothing redirected at start");
	void *di = 0;
	check(DirectInput8Create(GetModuleHandleA(0), 0x0800, IID_IDirectInput8A, &di, 0) == 0 && di,
	      "dinput8.dll: DirectInput8Create passed to the system's dinput8.dll");
#else
	check(LoadLibraryA("xvredirect.asi") != 0, "asi: plugin loaded");
	Sleep(300);
	check(!answers_localhost("game-a.example"), "asi: nothing redirected before a window exists");
	check(CreateWindowExA(0, "STATIC", "xvredirect test", 0, 0, 0, 16, 16, 0, 0, 0, 0) != 0, "asi: hidden window created");
	for (int i = 0; i < 50 && !answers_localhost("game-a.example"); i++) Sleep(100);
#endif
	check(answers_localhost("game-a.example"), "first game name redirected");
	check(answers_localhost("GAME-B.example"), "second game name redirected (any case)");
	check(!gethostbyname("other.invalid"), "other names untouched");

	// A connection to the game's port goes to the server's port.
	u32 l = socket(2, 1, 6), c = socket(2, 1, 6);
	struct sockaddr_in a = {2, be16(SERVER_PORT), LOCALHOST, {0}};
	check(bind(l, &a, sizeof a) == 0 && listen(l, 4) == 0, "listening on the server port");
	struct sockaddr_in g = {2, be16(GAME_PORT), LOCALHOST, {0}}, peer;
	int len = sizeof peer;
	check(connect(c, &g, sizeof g) == 0 && getpeername(c, &peer, &len) == 0 && peer.port == be16(SERVER_PORT),
	      "connection to the game port moved to the server port");
	closesocket(c);
	closesocket(l);
	ExitProcess(failed);
}
