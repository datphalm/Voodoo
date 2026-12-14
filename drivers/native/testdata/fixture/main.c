// Private line protocol between this disposable child and the authenticated Go driver.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <fcntl.h>
#include <io.h>
#include <stdio.h>
#include <string.h>

#include "clock_input.h"
#include "patch.h"
#include "scan.h"

static void dispatch(const char *line) {
    if (strcmp(line, "ping") == 0) {
        DWORD count;
        if (GetProcessHandleCount(GetCurrentProcess(), &count))
            printf("{\"pid\":%lu,\"handles\":%lu}\n", GetCurrentProcessId(), count);
        else
            puts("{\"error\":\"GetProcessHandleCount failed\"}");
    } else if (!patch_command(line) && !clock_input_command(line) && !scan_command(line)) {
        puts("{\"error\":\"unknown fixture command\"}");
    }
}

static int serve(void) {
    // Drop malformed or oversized commands in full, never execute a valid prefix.
    char line[4096];
    size_t n = 0;
    int invalid = 0;
    for (;;) {
        int ch = getchar();
        if (ch == EOF)
            return !ferror(stdin) && !invalid && n == 0;
        if (ch != '\n') {
            if (!ch || n == sizeof(line) - 1)
                invalid = 1;
            else
                line[n++] = (char)ch;
            continue;
        }
        if (n && line[n - 1] == '\r')
            --n;
        line[n] = '\0';
        if (invalid || !n || strchr(line, '\r'))
            puts("{\"error\":\"invalid fixture command\"}");
        else
            dispatch(line);
        if (fflush(stdout) || ferror(stdout))
            return 0;
        n = 0;
        invalid = 0;
    }
}

int main(int argc, char **argv) {
    (void)argv;
    if (argc != 1 || _setmode(_fileno(stdin), _O_BINARY) == -1 ||
        _setmode(_fileno(stdout), _O_BINARY) == -1)
        return 1;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
    int patch = patch_init();
    int clock_input = patch && clock_input_init();
    int scan = clock_input && scan_init();
    if (!scan)
        fprintf(stderr, "native fixture failed to initialize %s (win32=%lu)\n",
                !patch ? "patch" : !clock_input ? "clock/input" : "scan", GetLastError());
    int ok = scan && serve();
    if (scan && !scan_close())
        ok = 0;
    if (clock_input && !clock_input_close())
        ok = 0;
    if (patch && !patch_close())
        ok = 0;
    return ok ? 0 : 1;
}
