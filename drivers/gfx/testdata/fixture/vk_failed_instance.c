// Exercise a failed creation in the actual layer. With no downstream loader
// link, the loader cannot subsequently destroy an instance on our behalf.
#define WIN32_LEAN_AND_MEAN
#define VK_NO_PROTOTYPES
#include <windows.h>
#include <vulkan/vk_layer.h>
#include <stdio.h>
#include <string.h>

static int is_open(HANDLE h) {
    DWORD flags;
    return h && GetHandleInformation(h, &flags);
}

static int check_rejected_preview(PFN_vkCreateInstance create) {
    SECURITY_ATTRIBUTES inherit = {sizeof inherit, NULL, TRUE};
    HANDLE request = NULL, writer = NULL, reader = NULL, response = NULL;
    int ok = 0;
    if (!CreatePipe(&request, &writer, &inherit, 0) ||
        !CreatePipe(&reader, &response, &inherit, 0)) goto cleanup;
    char handles[64];
    snprintf(handles, sizeof handles, "%llu %llu",
             (unsigned long long)(uintptr_t)request, (unsigned long long)(uintptr_t)response);
    if (!SetEnvironmentVariableA("VOODOO_VK_PIPES", handles)) goto cleanup;

    VkApplicationInfo app = {
        .sType = VK_STRUCTURE_TYPE_APPLICATION_INFO,
        .pApplicationName = "PalettePreview",
        .apiVersion = VK_API_VERSION_1_0
    };
    VkInstanceCreateInfo info = {
        .sType = VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO, .pApplicationInfo = &app
    };
    VkInstance instance = VK_NULL_HANDLE;
    VkResult status = create(&info, NULL, &instance);
    int layer = is_open(request) + is_open(response);
    int caller = is_open(writer) + is_open(reader);
    ok = status == VK_ERROR_INITIALIZATION_FAILED && !instance && layer == 0 && caller == 2;
    printf("vkCreateInstance=%d, open layer ends=%d, open caller ends=%d\n",
           (int)status, layer, caller);
cleanup:
    if (is_open(request)) CloseHandle(request);
    if (is_open(writer)) CloseHandle(writer);
    if (is_open(reader)) CloseHandle(reader);
    if (is_open(response)) CloseHandle(response);
    return ok;
}

int wmain(int argc, wchar_t **argv) {
    if (argc != 2) return 2;
    HMODULE layer = LoadLibraryW(argv[1]);
    if (!layer) return 3;
    VkNegotiateLayerInterface loader = {
        .sType = LAYER_NEGOTIATE_INTERFACE_STRUCT, .loaderLayerInterfaceVersion = 2
    };
    FARPROC address = GetProcAddress(layer, "vkNegotiateLoaderLayerInterfaceVersion");
    PFN_vkNegotiateLoaderLayerInterfaceVersion negotiate;
    memcpy(&negotiate, &address, sizeof address);
    int result = 4;
    if (negotiate && negotiate(&loader) == VK_SUCCESS && loader.pfnGetInstanceProcAddr) {
        PFN_vkCreateInstance create = (PFN_vkCreateInstance)
            loader.pfnGetInstanceProcAddr(VK_NULL_HANDLE, "vkCreateInstance");
        if (create) {
            result = 0;
            for (unsigned i = 0; i < 4; i++) {
                if (!check_rejected_preview(create)) result = 1;
            }
        }
    }
    FreeLibrary(layer);
    return result;
}
