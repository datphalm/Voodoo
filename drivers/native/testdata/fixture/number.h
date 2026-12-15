#pragma once

#include <errno.h>
#include <stdint.h>
#include <stdlib.h>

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
