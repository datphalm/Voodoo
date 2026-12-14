// Opt-in, process-local Vulkan layer for the single-device test fixture.
// Keep the downstream dispatch table, never call back through vulkan-1.dll.
#define VK_NO_PROTOTYPES
#include <vulkan/vk_layer.h>
#include <string.h>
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
} chain;

__declspec(dllexport) int fixtureLayerStats(FixtureStats *out, size_t size) {
    if (!out || size != sizeof(*out) || !chain.device)
        return 0;
    *out = chain.stats;
    return 1;
}

static VkResult VKAPI_CALL create_instance(const VkInstanceCreateInfo *info,
        const VkAllocationCallbacks *allocator, VkInstance *out) {
    if (chain.instance || !info->pApplicationInfo ||
        !info->pApplicationInfo->pApplicationName ||
        strcmp(info->pApplicationInfo->pApplicationName, FIXTURE_APP))
        return VK_ERROR_INITIALIZATION_FAILED;
    VkLayerInstanceCreateInfo *link = (VkLayerInstanceCreateInfo *)info->pNext;
    while (link && (link->sType != VK_STRUCTURE_TYPE_LOADER_INSTANCE_CREATE_INFO ||
                    link->function != VK_LAYER_LINK_INFO))
        link = (VkLayerInstanceCreateInfo *)link->pNext;
    if (!link || !link->u.pLayerInfo)
        return VK_ERROR_INITIALIZATION_FAILED;
    VkLayerInstanceLink *next = link->u.pLayerInfo;
    chain.gipa = next->pfnNextGetInstanceProcAddr;
    chain.phys = next->pfnNextGetPhysicalDeviceProcAddr;
    link->u.pLayerInfo = next->pNext;
    PFN_vkCreateInstance create = (PFN_vkCreateInstance)
        chain.gipa(VK_NULL_HANDLE, "vkCreateInstance");
    if (!create) return VK_ERROR_INITIALIZATION_FAILED;
    VkResult result = create(info, allocator, out);
    if (result == VK_SUCCESS) {
        chain.instance = *out;
        chain.destroy_instance = (PFN_vkDestroyInstance)
            chain.gipa(*out, "vkDestroyInstance");
    }
    return result;
}

static void VKAPI_CALL destroy_instance(VkInstance instance,
        const VkAllocationCallbacks *allocator) {
    chain.destroy_instance(instance, allocator);
    memset(&chain, 0, sizeof(chain));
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

static VkResult VKAPI_CALL create_pipelines(VkDevice device, VkPipelineCache cache,
        uint32_t count, const VkGraphicsPipelineCreateInfo *infos,
        const VkAllocationCallbacks *allocator, VkPipeline *out) {
    VkResult result = chain.create_pipelines(device, cache, count, infos, allocator, out);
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
