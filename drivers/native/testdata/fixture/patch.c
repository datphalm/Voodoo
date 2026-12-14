#include "patch.h"

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

#if !defined(_WIN64) || !defined(__x86_64__)
#error "The native fixture's leaf function is specific to Windows x86-64"
#endif

/*
 * The linker gives the fixture's single leaf function a private RX section.
 * Its four compile-time variants occupy one aligned word each. None change
 * the stack or nonvolatile registers, so retrying at entry is safe in this
 * particular fixture. Only the command thread ever calls the leaf.
 */
enum variant { BASE, ALT, ILLEGAL, ACCESS };
extern int fixture_leaf(void);
extern volatile LONG64 fixture_slot;
extern const LONG64 fixture_images[4];
/* Explicit padding keeps the RX and read-only representations identical. */
#define LEAF_BASE "movl $7, %eax\nret\n.fill 2, 1, 0x90\n"
__asm__ (
    ".section .vdpfx,\"xr\"\n"
    ".balign 16\nfixture_leaf:\nfixture_slot:\n"
    LEAF_BASE
    ".section .rdata,\"dr\"\n"
    ".balign 8\nfixture_images:\n"
    LEAF_BASE
    "movl $42, %eax\nret\n.balign 8, 0x90\n"
    "ud2\nret\n.balign 8, 0x90\n"
    "xorl %eax, %eax\nmovl (%rax), %eax\nret\n.balign 8, 0x90\n"
    ".text\n"
);

typedef struct {
    LONG64 before, after;
} snapshot;

static HANDLE wal = INVALID_HANDLE_VALUE;
static unsigned long long records;
static DWORD owner;
static PVOID guard;
static enum variant mode;
static volatile snapshot pending;
static volatile DWORD armed, observed;
static volatile int executable;

/* A flushed record covers the forward exchange and its exact inverse.
 * Read it back before arming the fault. No file or stdio work in the VEH.
 * Delete-on-close also handles an abrupt end of the disposable process. */
static int persist(enum variant next) {
    snapshot entry = {fixture_slot, fixture_images[next]};
    snapshot check;
    LARGE_INTEGER offset;
    DWORD n;
    offset.QuadPart = -(LONGLONG)sizeof(entry);
    if (entry.before != fixture_images[mode] ||
        !WriteFile(wal, &entry, sizeof(entry), &n, NULL) || n != sizeof(entry) ||
        !FlushFileBuffers(wal) ||
        !SetFilePointerEx(wal, offset, NULL, FILE_CURRENT) ||
        !ReadFile(wal, &check, sizeof(check), &n, NULL) || n != sizeof(check) ||
        entry.before != check.before || entry.after != check.after) {
        return 0;
    }
    pending = check;
    ++records;
    return 1;
}

/* W^X throughout. Only the fixed slot and the verified journal entry are
 * eligible. A changed preimage is an error, never a reason to overwrite it. */
static int exchange_slot(int undo) {
    DWORD prior, ignored;
    void *slot = (void *)&fixture_slot;
    LONG64 from = undo ? pending.after : pending.before;
    LONG64 to = undo ? pending.before : pending.after;
    if (!VirtualProtect(slot, sizeof(fixture_slot), PAGE_READWRITE, &prior)) {
        return 0;
    }
    executable = 0;
    LONG64 old = InterlockedCompareExchange64(&fixture_slot, to, from);
    int flushed = FlushInstructionCache(GetCurrentProcess(), slot, sizeof(fixture_slot));
    /* Always reestablish the original RX permissions, including on a retry
     * following a failed protection change. */
    int restored = VirtualProtect(slot, sizeof(fixture_slot), PAGE_EXECUTE_READ, &ignored);
    executable = flushed && restored;
    return old == from && executable && fixture_slot == to;
}

/* This is an ordinary leaf with the same signature. If Windows rejects a
 * rollback, fail the command without retrying a faulting or non-RX page. */
static int failed_leaf(void) { return -1; }

static LONG CALLBACK recover_leaf(EXCEPTION_POINTERS *info) {
    const EXCEPTION_RECORD *e = info->ExceptionRecord;
    uintptr_t entry = (uintptr_t)&fixture_slot;
    if (GetCurrentThreadId() != owner || !armed || e->ExceptionCode != armed ||
        e->ExceptionFlags != 0) {
        return EXCEPTION_CONTINUE_SEARCH;
    }
    /* The two-byte xor precedes the deliberate null read. The other
     * variant faults on its first instruction. Ignore all unrelated faults. */
    if (armed == EXCEPTION_ACCESS_VIOLATION &&
        (e->NumberParameters < 2 || e->ExceptionInformation[0] != 0 ||
         e->ExceptionInformation[1] != 0)) {
        return EXCEPTION_CONTINUE_SEARCH;
    }
    uintptr_t site = entry + (armed == EXCEPTION_ACCESS_VIOLATION ? 2 : 0);
    if ((uintptr_t)e->ExceptionAddress != site || info->ContextRecord->Rip != site) {
        return EXCEPTION_CONTINUE_SEARCH;
    }
    armed = 0;
    if (!exchange_slot(1)) {
        info->ContextRecord->Rip = (uintptr_t)failed_leaf;
        return EXCEPTION_CONTINUE_EXECUTION;
    }
    observed = e->ExceptionCode;
    info->ContextRecord->Rip = entry;
    return EXCEPTION_CONTINUE_EXECUTION;
}

static int unguard(void) {
    if (guard && !RemoveVectoredExceptionHandler(guard)) {
        return 0;
    }
    guard = NULL;
    return 1;
}

int patch_mode(void) { return mode; }
int patch_guarded(void) { return guard != NULL; }
int patch_value(void) {
    return executable && fixture_slot == fixture_images[mode] ? fixture_leaf() : -1;
}

int patch_init(void) {
    MEMORY_BASIC_INFORMATION page;
    if (wal != INVALID_HANDLE_VALUE || ((uintptr_t)&fixture_slot & 7) ||
        !VirtualQuery((void *)&fixture_slot, &page, sizeof(page)) ||
        page.Protect != PAGE_EXECUTE_READ ||
        fixture_slot != fixture_images[BASE] || fixture_leaf() != 7) {
        return 0;
    }
    char name[96];
    owner = GetCurrentThreadId();
    executable = 1;
    records = 0;
    snprintf(name, sizeof(name), "native-patch-%lu-%llu.wal",
             GetCurrentProcessId(), GetTickCount64());
    wal = CreateFileA(name, GENERIC_WRITE | GENERIC_READ, 0, NULL, CREATE_NEW,
                      FILE_FLAG_DELETE_ON_CLOSE | FILE_FLAG_WRITE_THROUGH, NULL);
    return wal != INVALID_HANDLE_VALUE;
}

static int apply(enum variant next) {
    observed = 0;
    if (GetCurrentThreadId() != owner || !persist(next)) {
        return 0;
    }
    if (next != BASE && !guard) {
        guard = AddVectoredExceptionHandler(1, recover_leaf);
        if (!guard) {
            return 0;
        }
    }
    if (!exchange_slot(0)) {
        if (fixture_slot == pending.after) {
            (void)exchange_slot(1);
        }
        if (mode == BASE) {
            (void)unguard();
        }
        return 0;
    }
    enum variant expected = next == ILLEGAL || next == ACCESS ? mode : next;
    DWORD fault = next == ILLEGAL ? EXCEPTION_ILLEGAL_INSTRUCTION :
                  next == ACCESS ? EXCEPTION_ACCESS_VIOLATION : 0;
    armed = fault;
    int value = fixture_leaf();
    armed = 0;
    if (observed != fault || value != (expected == BASE ? 7 : 42) ||
        fixture_slot != fixture_images[expected]) {
        if (fixture_slot == pending.after) {
            (void)exchange_slot(1);
        }
        if (mode == BASE) {
            (void)unguard();
        }
        return 0;
    }
    mode = expected;
    return mode != BASE || unguard();
}

int patch_command(const char *line) {
    enum variant next;
    int read_only = !strcmp(line, "patch");
    if (read_only || !strcmp(line, "patch 0")) {
        next = BASE;
    } else if (!strcmp(line, "patch 1")) {
        next = ALT;
    } else if (!strcmp(line, "fault illegal")) {
        next = ILLEGAL;
    } else if (!strcmp(line, "fault access")) {
        next = ACCESS;
    } else {
        return 0;
    }
    if ((!read_only && !apply(next)) || !executable || fixture_slot != fixture_images[mode]) {
        puts("{\"error\":\"fixture patch transaction failed\"}");
        return 1;
    }
    DWORD code = read_only ? 0 : observed;
    printf("{\"mode\":%d,\"value\":%d,\"guarded\":%s,\"recovered\":%s,"
           "\"walRecords\":%llu,\"bytesRestored\":%s",
           patch_mode(), patch_value(), patch_guarded() ? "true" : "false",
           code ? "true" : "false", records,
           fixture_slot == fixture_images[mode] ? "true" : "false");
    if (code) {
        printf(",\"topic\":\"native.patch.rollback\",\"fault\":\"%s\","
               "\"exception\":\"%s\",\"exceptionCode\":%lu",
               next == ACCESS ? "access" : "illegal",
               next == ACCESS ? "EXCEPTION_ACCESS_VIOLATION" : "EXCEPTION_ILLEGAL_INSTRUCTION",
               code);
    }
    puts("}");
    return 1;
}

int patch_close(void) {
    int ok = 1;
    if (wal != INVALID_HANDLE_VALUE) {
        if (mode != BASE) {
            ok = apply(BASE);
        }
        if (!unguard() || !executable || fixture_slot != fixture_images[BASE]) {
            ok = 0;
        }
        if (!CloseHandle(wal)) {
            ok = 0;
        }
        wal = INVALID_HANDLE_VALUE;
    }
    return ok;
}
