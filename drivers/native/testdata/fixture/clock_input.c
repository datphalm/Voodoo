#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <errno.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "clock_input.h"

/* Only this child uses the scaled clock. Kernel waits and the host's own
 * timeout budget always use real time. Integrate both clocks before any
 * rate change, carrying fractional milliseconds across transitions. */
typedef struct {
    LARGE_INTEGER frequency, origin, last;
    ULONGLONG last_tick;
    long double virtual_ms, tick_ms;
    double scale;
    int paused;
    unsigned long long samples;
} FixtureClock;

static FixtureClock timer;
static SRWLOCK timer_lock = SRWLOCK_INIT;
static HANDLE stop_event, sampler;

static void advance_locked(void)
{
    LARGE_INTEGER now;
    QueryPerformanceCounter(&now);
    ULONGLONG tick = GetTickCount64();
    if (!timer.paused) {
        timer.virtual_ms += (now.QuadPart - timer.last.QuadPart) * 1000.0L
                            * timer.scale / timer.frequency.QuadPart;
        timer.tick_ms += (tick - timer.last_tick) * timer.scale;
    }
    timer.last = now;
    timer.last_tick = tick;
}

static DWORD WINAPI sample_loop(void *unused)
{
    (void)unused;
    DWORD rc;
    while ((rc = WaitForSingleObject(stop_event, 8)) == WAIT_TIMEOUT) {
        AcquireSRWLockExclusive(&timer_lock);
        advance_locked();
        timer.samples++;
        ReleaseSRWLockExclusive(&timer_lock);
    }
    return rc == WAIT_OBJECT_0 ? 0 : 1;
}

static FixtureClock sample(void)
{
    AcquireSRWLockExclusive(&timer_lock);
    advance_locked();
    FixtureClock copy = timer;
    ReleaseSRWLockExclusive(&timer_lock);
    return copy;
}

static void print_time(void)
{
    FixtureClock c = sample();
    double real_ms = (c.last.QuadPart - c.origin.QuadPart) * 1000.0
                     / c.frequency.QuadPart;
    printf("{\"scale\":%.17g,\"paused\":%s,\"virtualMs\":%.6f,"
           "\"realMs\":%.6f,\"tickMs\":%llu,\"samples\":%llu}\n",
           c.scale, c.paused ? "true" : "false", (double)c.virtual_ms,
           real_ms, (unsigned long long)c.tick_ms, c.samples);
}

/* Sleep can wake early on tick boundaries. Re-check the virtual deadline
 * after each wait. Only the command thread can change the rate or pause. */
static void sleep_virtual(FixtureClock start, unsigned long ms)
{
    long double deadline = start.virtual_ms + ms;
    FixtureClock c = start;
    while (c.virtual_ms < deadline) {
        long double remaining = (deadline - c.virtual_ms) / c.scale;
        Sleep((DWORD)ceill(remaining));
        c = sample();
    }
}

static const WCHAR window_class[] = L"VoodooFixtureInput";
static HWND window;
static ATOM class_atom;
static struct {
    unsigned long long keys, clicks;
    int down, left;
} input;

static LRESULT CALLBACK input_proc(HWND hwnd, UINT message, WPARAM wp, LPARAM lp)
{
    switch (message) {
    case WM_KEYDOWN:
        if (wp == 'A') {
            input.keys++;
            input.down = 1;
        }
        return 0;
    case WM_KEYUP:
        if (wp == 'A')
            input.down = 0;
        return 0;
    case WM_LBUTTONDOWN:
        input.left = 1;
        return 0;
    case WM_LBUTTONUP:
        if (input.left)
            input.clicks++;
        input.left = 0;
        return 0;
    default:
        return DefWindowProcW(hwnd, message, wp, lp);
    }
}

static void cursor_error(void)
{
    printf("{\"error\":\"GetCursorPos failed (Win32 %lu)\"}\n", GetLastError());
}

/* Same-thread SendMessage dispatches synchronously, even for HWND_MESSAGE.
 * No focus, mouse capture, system input, or user-supplied HWND is involved. */
static void dispatch_input(const char *line)
{
    POINT before, after;
    if (!GetCursorPos(&before)) {
        cursor_error();
        return;
    }
    if (strcmp(line, "input keydown") == 0)
        SendMessageW(window, WM_KEYDOWN, 'A', input.down ? 0x401e0001 : 0x001e0001);
    else if (strcmp(line, "input keyup") == 0)
        SendMessageW(window, WM_KEYUP, 'A', 0xc01e0001);
    else if (strcmp(line, "input click") == 0) {
        SendMessageW(window, WM_LBUTTONDOWN, MK_LBUTTON, MAKELPARAM(13, 21));
        SendMessageW(window, WM_LBUTTONUP, 0, MAKELPARAM(13, 21));
    } else if (strcmp(line, "input reset") == 0)
        memset(&input, 0, sizeof(input));
    else if (strcmp(line, "input") != 0) {
        puts("{\"error\":\"invalid input event\"}");
        return;
    }
    if (!GetCursorPos(&after)) {
        cursor_error();
        return;
    }
    printf("{\"keys\":%llu,\"clicks\":%llu,\"down\":%s,"
           "\"cursorBefore\":[%ld,%ld],\"cursorAfter\":[%ld,%ld]}\n",
           input.keys, input.clicks, input.down ? "true" : "false",
           before.x, before.y, after.x, after.y);
}

static int milliseconds(const char *s, unsigned long limit, unsigned long *out)
{
    char *end;
    if (*s < '0' || *s > '9')
        return 0;
    errno = 0;
    *out = strtoul(s, &end, 10);
    return !errno && !*end && *out > 0 && *out <= limit;
}

int clock_input_command(const char *line)
{
    if (strcmp(line, "input") == 0 || strncmp(line, "input ", 6) == 0) {
        dispatch_input(line);
        return 1;
    }
    if (strncmp(line, "scale ", 6) == 0) {
        char *end;
        double scale = strtod(line + 6, &end);
        if (*end || !isfinite(scale) || scale < 0.25 || scale > 4.0) {
            puts("{\"error\":\"scale must be between 0.25 and 4\"}");
            return 1;
        }
        AcquireSRWLockExclusive(&timer_lock);
        advance_locked();
        timer.scale = scale;
        ReleaseSRWLockExclusive(&timer_lock);
    } else if (strncmp(line, "pause ", 6) == 0) {
        if (strcmp(line + 6, "0") && strcmp(line + 6, "1")) {
            puts("{\"error\":\"pause must be 0 or 1\"}");
            return 1;
        }
        AcquireSRWLockExclusive(&timer_lock);
        advance_locked();
        timer.paused = line[6] == '1';
        ReleaseSRWLockExclusive(&timer_lock);
    } else if (strncmp(line, "step ", 5) == 0) {
        unsigned long ms;
        if (!milliseconds(line + 5, 3600000, &ms) || !sample().paused) {
            puts("{\"error\":\"step requires pause and 1..3600000 ms\"}");
            return 1;
        }
        AcquireSRWLockExclusive(&timer_lock);
        timer.virtual_ms += ms;
        timer.tick_ms += ms;
        ReleaseSRWLockExclusive(&timer_lock);
    } else if (strncmp(line, "sleep ", 6) == 0) {
        unsigned long ms;
        FixtureClock start = sample();
        if (!milliseconds(line + 6, 1000, &ms) || start.paused) {
            puts("{\"error\":\"sleep requires a running clock and 1..1000 ms\"}");
            return 1;
        }
        sleep_virtual(start, ms);
    } else if (strcmp(line, "time") != 0)
        return 0;
    print_time();
    return 1;
}

int clock_input_init(void)
{
    timer = (FixtureClock){.scale = 1.0};
    if (!QueryPerformanceFrequency(&timer.frequency) ||
        !QueryPerformanceCounter(&timer.origin))
        goto failed;
    timer.last = timer.origin;
    timer.last_tick = GetTickCount64();
    WNDCLASSW cls = {
        .lpfnWndProc = input_proc,
        .hInstance = GetModuleHandleW(NULL),
        .lpszClassName = window_class
    };
    class_atom = RegisterClassW(&cls);
    if (!class_atom)
        goto failed;
    window = CreateWindowExW(0, window_class, L"", 0, 0, 0, 0, 0,
                             HWND_MESSAGE, NULL, cls.hInstance, NULL);
    if (!window)
        goto failed;
    stop_event = CreateEventW(NULL, TRUE, FALSE, NULL);
    if (!stop_event)
        goto failed;
    sampler = CreateThread(NULL, 0, sample_loop, NULL, 0, NULL);
    if (sampler)
        return 1;
failed:
    fprintf(stderr, "clock/input startup failed (Win32 %lu)\n", GetLastError());
    clock_input_close();
    return 0;
}

int clock_input_close(void)
{
    int ok = 1;
    if (sampler) {
        DWORD status;
        if (!SetEvent(stop_event) ||
            WaitForSingleObject(sampler, 1000) != WAIT_OBJECT_0)
            return 0;
        ok &= GetExitCodeThread(sampler, &status) && status == 0;
        ok &= !!CloseHandle(sampler);
        sampler = NULL;
    }
    if (stop_event) {
        ok &= !!CloseHandle(stop_event);
        stop_event = NULL;
    }
    if (window) {
        ok &= !!DestroyWindow(window);
        window = NULL;
    }
    if (class_atom) {
        ok &= !!UnregisterClassW(window_class, GetModuleHandleW(NULL));
        class_atom = 0;
    }
    memset(&input, 0, sizeof(input));
    return ok;
}
