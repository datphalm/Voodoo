// Cooperative scanner for the numeric fields owned by this fixture only.
// The command stream cannot specify addresses, lengths or byte replacements.
#include "scan.h"

#include <errno.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <windows.h>

#define COUNT(a) (sizeof(a) / sizeof(*(a)))

typedef struct {
    unsigned char owner[4];
    uint32_t offset;  // Relative to the beginning of the arena.
    unsigned char field[4];
} Anchor;
_Static_assert(sizeof(Anchor) == 12, "unexpected anchor padding");

typedef struct {
    LONG score;
    LONG energy;
} Player;

typedef struct {
    Anchor directory[3];
    Player players[16];
} Arena;

static struct {
    Arena *arena;
    Player *active;
} world;
static struct {
    LONG level, limit;
} config = {7, 500};

typedef struct {
    const char *name;
    const LONG *value;
    int32_t previous;
    int selected;
} Candidate;
static Candidate fields[4];
static HANDLE data_wal = INVALID_HANDLE_VALUE;

// The score is a naturally aligned Windows LONG on an ordinary RW heap page.
// Use a checked atomic exchange only after the exact preimage reaches disk.
static int set_score(Player *player, LONG next) {
    LONG record[2] = {player->score, next};
    DWORD written;
    if (data_wal == INVALID_HANDLE_VALUE) {
        char name[96];
        snprintf(name, sizeof(name), "native-score-%lu-%llu.wal",
                 GetCurrentProcessId(), GetTickCount64());
        data_wal = CreateFileA(name, GENERIC_WRITE, 0, NULL, CREATE_NEW,
                               FILE_FLAG_DELETE_ON_CLOSE | FILE_FLAG_WRITE_THROUGH, NULL);
    }
    return data_wal != INVALID_HANDLE_VALUE &&
           WriteFile(data_wal, record, sizeof(record), &written, NULL) &&
           written == sizeof(record) && FlushFileBuffers(data_wal) &&
           InterlockedCompareExchange(&player->score, next, record[0]) == record[0];
}

// Resolve the directory entry and cross-check the direct pointer chain.
// Never derive a pointer from unchecked input, even if the directory is bad.
static Player *resolve_score(const Anchor **found) {
    const Anchor *entry = NULL;
    for (size_t i = 0; i < COUNT(world.arena->directory); i++) {
        const Anchor *item = &world.arena->directory[i];
        if (memcmp(item->owner, "VDP1", 4) || memcmp(item->field, "SCOR", 4))
            continue;
        if (entry) return NULL;  // A second hit is ambiguous.
        entry = item;
    }
    if (!entry || entry->offset < offsetof(Arena, players)) return NULL;
    size_t relative = entry->offset - offsetof(Arena, players);
    if (relative >= sizeof(world.arena->players) || relative % sizeof(Player))
        return NULL;
    Player *resolved = &world.arena->players[relative / sizeof(Player)];
    if (resolved != world.active) return NULL;
    if (found) *found = entry;
    return resolved;
}

// Emit only the stable bytes of the anchor. The four masked displacement
// bytes may vary on every launch, even with the exact same executable.
static void signature(const char *expected) {
    const Anchor *entry;
    Player *player = resolve_score(&entry);
    if (!player) {
        puts("{\"error\":\"invalid score chain\"}");
        return;
    }
    char pattern[sizeof(*entry) * 3];
    char *out = pattern;
    const unsigned char *bytes = (const unsigned char *)entry;
    for (size_t i = 0; i < sizeof(*entry); i++) {
        if (i) *out++ = ' ';
        if (i >= offsetof(Anchor, offset) && i < offsetof(Anchor, field)) {
            *out++ = '?';
            *out++ = '?';
        } else {
            static const char digits[] = "0123456789ABCDEF";
            *out++ = digits[bytes[i] >> 4];
            *out++ = digits[bytes[i] & 15];
        }
    }
    *out = '\0';
    if (expected && strcmp(expected, pattern)) {
        puts("{\"error\":\"score signature did not resolve uniquely\"}");
        return;
    }
    printf("{\"matches\":1,\"pattern\":\"%s\",\"verified\":true,"
           "\"score\":%d,\"offset\":%u}\n",
           pattern, (int)player->score, (unsigned)entry->offset);
}

int scan_init(void) {
    if (world.arena) return 0;
    Arena *arena = calloc(1, sizeof(*arena));
    if (!arena) return 0;
    size_t slot = ((GetCurrentProcessId() >> 2) ^ ((uintptr_t)arena >> 8))
                  % COUNT(arena->players);
    uint32_t offset = (uint32_t)(offsetof(Arena, players) + slot * sizeof(Player));
    size_t n = COUNT(arena->directory);
    arena->directory[slot % n] = (Anchor){{'V','D','P','1'}, offset, {'S','C','O','R'}};
    arena->directory[(slot + 1) % n] = (Anchor){{'V','D','P','1'}, offset, {'N','R','G','Y'}};
    arena->directory[(slot + 2) % n] = (Anchor){{'V','D','P','2'}, offset, {'S','C','O','R'}};
    world.arena = arena;
    world.active = &arena->players[slot];
    *world.active = (Player){100, 25};

    fields[0] = (Candidate){"heap.score", &world.active->score, 0, 1};
    fields[1] = (Candidate){"heap.energy", &world.active->energy, 0, 1};
    fields[2] = (Candidate){"data.level", &config.level, 0, 1};
    fields[3] = (Candidate){"data.limit", &config.limit, 0, 1};
    for (size_t i = 0; i < COUNT(fields); i++)
        fields[i].previous = *fields[i].value;
    return 1;
}

static int number(const char *text, int32_t *out) {
    const char *digits = text + (*text == '-');
    if (*digits < '0' || *digits > '9') return 0;
    errno = 0;
    char *end;
    long long value = strtoll(text, &end, 10);
    if (errno || *end || value < INT32_MIN || value > INT32_MAX) return 0;
    *out = (int32_t)value;
    return 1;
}

static void scan(const char *args) {
    enum { EXACT, CHANGED, UNCHANGED, INCREASED, DECREASED } mode;
    int32_t wanted = 0;
    if (!strncmp(args, "exact ", 6) && number(args + 6, &wanted)) mode = EXACT;
    else if (!strcmp(args, "changed")) mode = CHANGED;
    else if (!strcmp(args, "unchanged")) mode = UNCHANGED;
    else if (!strcmp(args, "increased")) mode = INCREASED;
    else if (!strcmp(args, "decreased")) mode = DECREASED;
    else {
        puts("{\"error\":\"invalid scan request\"}");
        return;
    }

    // Exact search starts over. Differential searches refine only retained
    // fields, comparing with the last scan, not the last score assignment.
    int matches = 0;
    fputs("{\"fields\":[", stdout);
    for (size_t i = 0; i < COUNT(fields); i++) {
        Candidate *c = &fields[i];
        int32_t value = *c->value;
        switch (mode) {
        case EXACT:     c->selected = value == wanted; break;
        case CHANGED:   c->selected &= value != c->previous; break;
        case UNCHANGED: c->selected &= value == c->previous; break;
        case INCREASED: c->selected &= value > c->previous; break;
        case DECREASED: c->selected &= value < c->previous; break;
        }
        c->previous = value;
        if (c->selected) {
            printf("%s\"%s\"", matches ? "," : "", c->name);
            matches++;
        }
    }
    printf("],\"matches\":%d}\n", matches);
}

int scan_command(const char *line) {
    if (!strcmp(line, "state") || !strncmp(line, "state ", 6)) {
        Player *player = resolve_score(NULL);
        int32_t next;
        if (!player) {
            puts("{\"error\":\"invalid score chain\"}");
        } else if (line[5] && !number(line + 6, &next)) {
            puts("{\"error\":\"expected signed 32-bit score\"}");
        } else if (line[5] && !set_score(player, next)) {
            puts("{\"error\":\"score transaction failed\"}");
        } else {
            printf("{\"score\":%d,\"address\":\"0x%llx\"}\n", (int)player->score,
                   (unsigned long long)(uintptr_t)&player->score);
        }
    } else if (!strncmp(line, "scan ", 5)) {
        scan(line + 5);
    } else if (!strcmp(line, "signature")) {
        signature(NULL);
    } else if (!strncmp(line, "verify ", 7)) {
        signature(line + 7);
    } else {
        return 0;
    }
    return 1;
}

int scan_close(void) {
    int ok = 1;
    if (data_wal != INVALID_HANDLE_VALUE) {
        if (world.active->score != 100) ok = set_score(world.active, 100);
        if (!CloseHandle(data_wal)) ok = 0;
        data_wal = INVALID_HANDLE_VALUE;
    }
    memset(fields, 0, sizeof(fields));
    free(world.arena);
    world.arena = NULL;
    world.active = NULL;
    return ok;
}
