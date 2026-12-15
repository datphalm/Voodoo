// Opt-in, process-local Vulkan layer for the single-device test fixture.
// Keep the downstream dispatch table, never call back through vulkan-1.dll.
#define VK_NO_PROTOTYPES
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <vulkan/vk_layer.h>
#include <string.h>
#include <stdio.h>
#include <stdlib.h>
#include "vk_stats.h"

static struct {
    VkInstance instance;
    VkDevice device;
    PFN_vkGetInstanceProcAddr gipa;
    PFN_vkGetDeviceProcAddr gdpa;
    PFN_GetPhysicalDeviceProcAddr phys;
    PFN_vkDestroyInstance destroy_instance;
    PFN_vkDestroyDevice destroy_device;
    PFN_vkCreateShaderModule create_shader;
    PFN_vkDestroyShaderModule destroy_shader;
    PFN_vkCreateGraphicsPipelines create_pipelines;
    PFN_vkDestroyPipeline destroy_pipeline;
    PFN_vkCmdBindPipeline bind_pipeline;
    FixtureStats stats;
    HANDLE request, response;
    uint32_t frame;
    VkPipeline awaiting_bind;
} chain;

// PalettePreview is a plain, single-threaded offscreen program that creates
// one pipeline per draw. Both pipe ends are inherited from the launcher.
static int preview_init(void) {
    char text[64], extra;
    unsigned long long input, output;
    DWORD n = GetEnvironmentVariableA("VOODOO_VK_PIPES", text, sizeof text);
    if (!n || n >= sizeof text || sscanf(text, "%llu %llu%c", &input, &output, &extra) != 2)
        return 0;
    HANDLE in = (HANDLE)(uintptr_t)input, out = (HANDLE)(uintptr_t)output;
    if (!in || !out || in == out || GetFileType(in) != FILE_TYPE_PIPE ||
        GetFileType(out) != FILE_TYPE_PIPE)
        return 0;
    chain.request = in;
    chain.response = out;
    return 1;
}

static int read_packet(void *buffer, DWORD length) {
    unsigned char *dst = buffer;
    while (length != 0) {
        DWORD got;
        if (!ReadFile(chain.request, dst, length, &got, NULL) || !got) return 0;
        length -= got;
        dst += got;
    }
    return 1;
}

__declspec(dllexport) int fixtureLayerStats(FixtureStats *out, size_t size) {
    if (!out || size != sizeof(*out) || !chain.device)
        return 0;
    *out = chain.stats;
    return 1;
}

static void reset_chain(void) {
    if (chain.request) CloseHandle(chain.request);
    if (chain.response) CloseHandle(chain.response);
    memset(&chain, 0, sizeof(chain));
}

static VkResult VKAPI_CALL create_instance(const VkInstanceCreateInfo *info,
        const VkAllocationCallbacks *allocator, VkInstance *out) {
    if (chain.instance || !info->pApplicationInfo ||
        !info->pApplicationInfo->pApplicationName ||
        (strcmp(info->pApplicationInfo->pApplicationName, FIXTURE_APP) &&
         (strcmp(info->pApplicationInfo->pApplicationName, "PalettePreview") || !preview_init())))
        return VK_ERROR_INITIALIZATION_FAILED;
    // Once preview_init accepts the pipes, the layer owns them even if
    // creation fails and the loader never calls destroy_instance.
    VkResult result = VK_ERROR_INITIALIZATION_FAILED;
    VkLayerInstanceCreateInfo *link = (VkLayerInstanceCreateInfo *)info->pNext;
    while (link && (link->sType != VK_STRUCTURE_TYPE_LOADER_INSTANCE_CREATE_INFO ||
                    link->function != VK_LAYER_LINK_INFO))
        link = (VkLayerInstanceCreateInfo *)link->pNext;
    if (!link || !link->u.pLayerInfo || !link->u.pLayerInfo->pfnNextGetInstanceProcAddr)
        goto failed;
    VkLayerInstanceLink *next = link->u.pLayerInfo;
    chain.gipa = next->pfnNextGetInstanceProcAddr;
    chain.phys = next->pfnNextGetPhysicalDeviceProcAddr;
    link->u.pLayerInfo = next->pNext;
    PFN_vkCreateInstance create = (PFN_vkCreateInstance)
        chain.gipa(VK_NULL_HANDLE, "vkCreateInstance");
    if (!create) goto failed;
    result = create(info, allocator, out);
    if (result != VK_SUCCESS) goto failed;
    chain.instance = *out;
    chain.destroy_instance = (PFN_vkDestroyInstance)
        chain.gipa(*out, "vkDestroyInstance");
    return result;
failed:
    reset_chain();
    return result;
}

static void VKAPI_CALL destroy_instance(VkInstance instance,
        const VkAllocationCallbacks *allocator) {
    chain.destroy_instance(instance, allocator);
    reset_chain();
}

static VkResult VKAPI_CALL create_device(VkPhysicalDevice gpu,
        const VkDeviceCreateInfo *info, const VkAllocationCallbacks *allocator, VkDevice *out) {
    if (!chain.instance || chain.device) return VK_ERROR_INITIALIZATION_FAILED;
    VkLayerDeviceCreateInfo *link = (VkLayerDeviceCreateInfo *)info->pNext;
    while (link && (link->sType != VK_STRUCTURE_TYPE_LOADER_DEVICE_CREATE_INFO ||
                    link->function != VK_LAYER_LINK_INFO))
        link = (VkLayerDeviceCreateInfo *)link->pNext;
    if (!link || !link->u.pLayerInfo) return VK_ERROR_INITIALIZATION_FAILED;
    VkLayerDeviceLink *next = link->u.pLayerInfo;
    chain.gdpa = next->pfnNextGetDeviceProcAddr;
    PFN_vkCreateDevice create = (PFN_vkCreateDevice)
        next->pfnNextGetInstanceProcAddr(chain.instance, "vkCreateDevice");
    link->u.pLayerInfo = next->pNext;
    if (!create) return VK_ERROR_INITIALIZATION_FAILED;
    VkResult result = create(gpu, info, allocator, out);
    if (result != VK_SUCCESS) return result;
    chain.device = *out;
    chain.destroy_device = (PFN_vkDestroyDevice)chain.gdpa(*out, "vkDestroyDevice");
    chain.create_shader = (PFN_vkCreateShaderModule)chain.gdpa(*out, "vkCreateShaderModule");
    chain.destroy_shader = (PFN_vkDestroyShaderModule)chain.gdpa(*out, "vkDestroyShaderModule");
    chain.create_pipelines = (PFN_vkCreateGraphicsPipelines)chain.gdpa(*out, "vkCreateGraphicsPipelines");
    chain.destroy_pipeline = (PFN_vkDestroyPipeline)chain.gdpa(*out, "vkDestroyPipeline");
    chain.bind_pipeline = (PFN_vkCmdBindPipeline)chain.gdpa(*out, "vkCmdBindPipeline");
    return result;
}

static void VKAPI_CALL destroy_device(VkDevice device, const VkAllocationCallbacks *allocator) {
    chain.destroy_device(device, allocator);
    chain.device = VK_NULL_HANDLE;
}

static VkResult VKAPI_CALL create_shader(VkDevice device,
        const VkShaderModuleCreateInfo *info, const VkAllocationCallbacks *allocator,
        VkShaderModule *out) {
    VkResult result = chain.create_shader(device, info, allocator, out);
    if (result == VK_SUCCESS) chain.stats.shader_creates++;
    return result;
}

static void VKAPI_CALL destroy_shader(VkDevice device, VkShaderModule shader,
        const VkAllocationCallbacks *allocator) {
    chain.destroy_shader(device, shader, allocator);
    if (shader) chain.stats.shader_destroys++;
}

static VkResult preview_pipeline(VkDevice device, VkPipelineCache cache,
        const VkGraphicsPipelineCreateInfo *info, const VkAllocationCallbacks *allocator,
        VkPipeline *out) {
    uint32_t header[3];
    if (chain.awaiting_bind || info->stageCount != 2 || !info->pRasterizationState ||
        !read_packet(header, sizeof header) || header[0] != chain.frame + 1 ||
        header[1] > (128u << 10) || header[1] % 4 || header[2] > 1)
        return VK_ERROR_INITIALIZATION_FAILED;
    VkGraphicsPipelineCreateInfo copy = *info;
    VkPipelineRasterizationStateCreateInfo raster = *info->pRasterizationState;
    if (header[2]) raster.polygonMode = VK_POLYGON_MODE_LINE;
    copy.pRasterizationState = &raster;
    VkPipelineShaderStageCreateInfo stages[2] = {info->pStages[0], info->pStages[1]};
    copy.pStages = stages;
    VkShaderModule replacement = VK_NULL_HANDLE;
    if (header[1]) {
        unsigned i = stages[0].stage == VK_SHADER_STAGE_FRAGMENT_BIT ? 0 : 1;
        if (stages[i].stage != VK_SHADER_STAGE_FRAGMENT_BIT || header[1] < 20)
            return VK_ERROR_INITIALIZATION_FAILED;
        uint32_t *code = malloc(header[1]);
        if (!code) return VK_ERROR_OUT_OF_HOST_MEMORY;
        if (!read_packet(code, header[1]) || code[0] != 0x07230203u) {
            free(code);
            return VK_ERROR_INITIALIZATION_FAILED;
        }
        VkShaderModuleCreateInfo module = {
            .sType = VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO,
            .codeSize = header[1], .pCode = code
        };
        VkResult r = create_shader(device, &module, allocator, &replacement);
        free(code);
        if (r != VK_SUCCESS) return r;
        stages[i].module = replacement;
    }
    VkResult result = chain.create_pipelines(device, cache, 1, &copy, allocator, out);
    if (replacement) destroy_shader(device, replacement, allocator);
    if (result == VK_SUCCESS) {
        chain.frame = header[0];
        chain.awaiting_bind = *out;
    }
    return result;
}

static VkResult VKAPI_CALL create_pipelines(VkDevice device, VkPipelineCache cache,
        uint32_t count, const VkGraphicsPipelineCreateInfo *infos,
        const VkAllocationCallbacks *allocator, VkPipeline *out) {
    if (chain.request && count != 1) return VK_ERROR_INITIALIZATION_FAILED;
    if (chain.request) *out = VK_NULL_HANDLE;
    VkResult result = chain.request ? preview_pipeline(device, cache, infos, allocator, out)
                                    : chain.create_pipelines(device, cache, count, infos, allocator, out);
    // Partial batches can return handles even on failure.
    for (uint32_t i = 0; i < count; ++i) {
        if (out[i]) chain.stats.pipeline_creates++;
    }
    return result;
}

static void VKAPI_CALL destroy_pipeline(VkDevice device, VkPipeline pipeline,
        const VkAllocationCallbacks *allocator) {
    chain.destroy_pipeline(device, pipeline, allocator);
    if (pipeline) chain.stats.pipeline_destroys++;
}

static void VKAPI_CALL bind_pipeline(VkCommandBuffer commands, VkPipelineBindPoint where,
        VkPipeline pipeline) {
    chain.bind_pipeline(commands, where, pipeline);
    if (where == VK_PIPELINE_BIND_POINT_GRAPHICS) {
        chain.stats.pipeline_binds++;
        chain.stats.bound_pipeline = (uint64_t)(uintptr_t)pipeline;
        if (chain.request && pipeline && pipeline == chain.awaiting_bind) {
            uint32_t ack[2] = {chain.frame, 1};
            DWORD written;
            if (!WriteFile(chain.response, ack, sizeof ack, &written, NULL) || written != sizeof ack) {
                CloseHandle(chain.response);
                chain.response = NULL;
            }
            chain.awaiting_bind = VK_NULL_HANDLE;
        }
    }
}

static PFN_vkVoidFunction device_hook(const char *name) {
    if (!strcmp(name, "vkCreateShaderModule")) return (PFN_vkVoidFunction)create_shader;
    if (!strcmp(name, "vkDestroyShaderModule")) return (PFN_vkVoidFunction)destroy_shader;
    if (!strcmp(name, "vkCreateGraphicsPipelines")) return (PFN_vkVoidFunction)create_pipelines;
    if (!strcmp(name, "vkDestroyPipeline")) return (PFN_vkVoidFunction)destroy_pipeline;
    if (!strcmp(name, "vkCmdBindPipeline")) return (PFN_vkVoidFunction)bind_pipeline;
    if (!strcmp(name, "vkDestroyDevice")) return (PFN_vkVoidFunction)destroy_device;
    return NULL;
}

static PFN_vkVoidFunction VKAPI_CALL device_proc(VkDevice device, const char *name) {
    if (!strcmp(name, "vkGetDeviceProcAddr")) return (PFN_vkVoidFunction)device_proc;
    PFN_vkVoidFunction hook = device_hook(name);
    if (hook) return hook;
    return chain.gdpa ? chain.gdpa(device, name) : NULL;
}

static PFN_vkVoidFunction VKAPI_CALL instance_proc(VkInstance instance, const char *name) {
    if (!strcmp(name, "vkGetInstanceProcAddr")) return (PFN_vkVoidFunction)instance_proc;
    if (!strcmp(name, "vkGetDeviceProcAddr")) return (PFN_vkVoidFunction)device_proc;
    if (!strcmp(name, "vkCreateInstance")) return (PFN_vkVoidFunction)create_instance;
    if (!strcmp(name, "vkDestroyInstance")) return (PFN_vkVoidFunction)destroy_instance;
    if (!strcmp(name, "vkCreateDevice")) return (PFN_vkVoidFunction)create_device;
    PFN_vkVoidFunction hook = device_hook(name);
    if (hook) return hook;
    return chain.gipa ? chain.gipa(instance, name) : NULL;
}

static PFN_vkVoidFunction VKAPI_CALL physical_proc(VkInstance instance, const char *name) {
    return chain.phys ? chain.phys(instance, name) : NULL;
}

__declspec(dllexport) VkResult VKAPI_CALL vkNegotiateLoaderLayerInterfaceVersion(
        VkNegotiateLayerInterface *loader) {
    if (!loader || loader->sType != LAYER_NEGOTIATE_INTERFACE_STRUCT ||
        loader->loaderLayerInterfaceVersion < 2) return VK_ERROR_INITIALIZATION_FAILED;
    loader->loaderLayerInterfaceVersion = 2;
    loader->pfnGetInstanceProcAddr = instance_proc;
    loader->pfnGetDeviceProcAddr = device_proc;
    loader->pfnGetPhysicalDeviceProcAddr = physical_proc;
    return VK_SUCCESS;
}
