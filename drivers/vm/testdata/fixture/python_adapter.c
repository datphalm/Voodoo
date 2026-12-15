// The fixture loads this via ctypes.CDLL. Its call arrives without the GIL.
// Resolve only the CPython 3.14 runtime already hosting this exact module.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <Python.h>
#include <stdint.h>
#include <string.h>

#if PY_MAJOR_VERSION != 3 || PY_MINOR_VERSION != 14 || defined(Py_GIL_DISABLED)
#error "Build with the standard GIL-enabled CPython 3.14 headers"
#endif

#define API_LIST(X) \
    X(PyGILState_Ensure) X(PyGILState_Release) X(PyGILState_Check) \
    X(PyImport_AddModule) X(PyObject_GetAttrString) X(PyObject_SetAttrString) \
    X(PyLong_AsLong) X(PyLong_FromLong) X(Py_DecRef) \
    X(PyErr_Occurred) X(PyErr_Clear)

typedef struct {
#define FIELD(f) __typeof__(&f) call_##f;
    API_LIST(FIELD)
#undef FIELD
} PythonAPI;

static int resolve(PythonAPI *api) {
    HMODULE runtime = GetModuleHandleW(L"python314.dll");
    if (!runtime) return 0;
#define LOOKUP(f) do { \
    FARPROC addr = GetProcAddress(runtime, #f); \
    if (!addr) return 0; \
    memcpy(&api->call_##f, &addr, sizeof(addr)); \
} while (0);
    API_LIST(LOOKUP)
#undef LOOKUP
    return 1;
}

static int read_number(PythonAPI *api, PyObject *owner, const char *name, int32_t *out) {
    PyObject *value = api->call_PyObject_GetAttrString(owner, name);
    if (!value) return 0;
    long result = api->call_PyLong_AsLong(value);
    api->call_Py_DecRef(value);
    if (api->call_PyErr_Occurred()) return 0;
    *out = (int32_t)result;
    return 1;
}

typedef struct {
    int32_t level, score;
    int gil_before, gil_during, gil_after;
} Observation;

// Bit 0 writes module.level, bit 1 writes player.score. Keep the GIL for the
// entire change, readback and any necessary reverse-order compensation.
// No path, module name, object address or target process comes from the driver.
__declspec(dllexport) int fixture_state(int mask, int32_t level, int32_t score, Observation *out) {
    PythonAPI api;
    if (mask < 0 || mask > 3 || !out || !resolve(&api)) return -1;
    out->gil_before = api.call_PyGILState_Check();
    PyGILState_STATE state = api.call_PyGILState_Ensure();
    out->gil_during = api.call_PyGILState_Check();
    int status = -2;
    PyObject *player = NULL, *prior[2] = {NULL, NULL}, *value[2] = {NULL, NULL};
    if (!out->gil_during) goto done;
    PyObject *module = api.call_PyImport_AddModule("__main__"); // borrowed
    if (!module) goto done;
    player = api.call_PyObject_GetAttrString(module, "player");
    if (!player) goto done;
    PyObject *owners[] = {module, player};
    const char *names[] = {"level", "score"};
    const int32_t requested[] = {level, score};
    for (int i = 0; i < 2; ++i) {
        if (!(mask & (1 << i))) continue;
        prior[i] = api.call_PyObject_GetAttrString(owners[i], names[i]);
        if (!prior[i]) goto done;
        value[i] = api.call_PyLong_FromLong(requested[i]);
        if (!value[i]) goto done;
    }
    int attempted = 0;
    for (int i = 0; i < 2; ++i) {
        if (!value[i]) continue;
        attempted = i + 1;
        if (api.call_PyObject_SetAttrString(owners[i], names[i], value[i])) goto undo;
    }
    if (read_number(&api, module, "level", &out->level) &&
        read_number(&api, player, "score", &out->score) &&
        (!(mask & 1) || out->level == level) && (!(mask & 2) || out->score == score)) {
        status = 0;
        goto done;
    }
undo:
    for (int i = attempted - 1; i >= 0; --i) {
        if (!prior[i]) continue;
        api.call_PyErr_Clear();
        if (api.call_PyObject_SetAttrString(owners[i], names[i], prior[i])) status = -3;
    }
done:
    for (int i = 0; i < 2; ++i) {
        if (value[i]) api.call_Py_DecRef(value[i]);
        if (prior[i]) api.call_Py_DecRef(prior[i]);
    }
    if (player) api.call_Py_DecRef(player);
    if (api.call_PyErr_Occurred()) api.call_PyErr_Clear();
    api.call_PyGILState_Release(state);
    out->gil_after = api.call_PyGILState_Check();
    return status;
}
