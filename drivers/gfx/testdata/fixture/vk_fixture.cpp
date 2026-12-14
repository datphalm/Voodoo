// One Vulkan 1.0 device and a 32x32 offscreen RGBA8 target. No WSI or
// global loader configuration. All commands and GPU submissions are serial.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <vulkan/vulkan.h>
#include <array>
#include <bit>
#include <cstdint>
#include <cstring>
#include <fstream>
#include <iostream>
#include <memory>
#include <sstream>
#include <stdexcept>
#include <string>
#include <string_view>
#include <vector>
#include "vk_stats.h"

namespace {
constexpr uint32_t side = 32;
constexpr uint32_t image_bytes = side * side * 4;
constexpr VkFormat format = VK_FORMAT_R8G8B8A8_UNORM;
constexpr size_t max_shader = 256 * 1024;
using Words = std::vector<uint32_t>;
using Failure = std::runtime_error;

void check(VkResult result, const char *where) {
    if (result != VK_SUCCESS)
        throw Failure(std::string(where) + " returned VkResult " + std::to_string(result));
}

std::string quote(std::string_view text) {
    std::string result = "\"";
    for (unsigned char c : text) {
        if (c == '\\' || c == '"') result += '\\';
        result += c < 32 ? ' ' : static_cast<char>(c);
    }
    return result + '"';
}

Words read_binary(const char *name) {
    std::ifstream stream(name, std::ios::binary | std::ios::ate);
    auto size = stream.tellg();
    if (!stream || size < 20 || size > std::streamoff(max_shader) || size % 4)
        throw Failure(std::string("Invalid fixture shader ") + name);
    Words words(static_cast<size_t>(size) / 4);
    stream.seekg(0);
    if (!stream.read(reinterpret_cast<char *>(words.data()), size))
        throw Failure(std::string("Failed to read ") + name);
    return words;
}

unsigned nibble(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    throw Failure("Expected hexadecimal shader bytes");
}

// Only the trusted local glslc frontend generates these words. Check the
// envelope and reject descriptor/push-constant requests that the fixture's
// empty pipeline layout cannot satisfy. This is not a SPIR-V validator.
Words decode(std::string_view hex) {
    if (hex.size() < 40 || hex.size() > 2 * max_shader || hex.size() % 8)
        throw Failure("Invalid SPIR-V length");
    Words words(hex.size() / 8);
    auto *bytes = reinterpret_cast<unsigned char *>(words.data());
    for (size_t i = 0; i < hex.size(); i += 2)
        bytes[i / 2] = (nibble(hex[i]) << 4) | nibble(hex[i + 1]);
    if (words[0] != 0x07230203 || words[1] != 0x00010000 || words[4])
        throw Failure("Expected SPIR-V 1.0");
    bool main_found = false;
    for (size_t i = 5; i < words.size();) {
        uint32_t count = words[i] >> 16;
        uint32_t opcode = words[i] & 0xffff;
        if (!count || count > words.size() - i) throw Failure("Invalid SPIR-V instruction");
        if (opcode == 15 && count >= 5 && words[i + 1] == 4 &&
            words[i + 3] == 0x6e69616d && !words[i + 4]) main_found = true;
        if (opcode == 59 && count >= 4) {
            switch (words[i + 3]) {
            case 1: case 3: case 6: case 7: break; // Input, Output, Private, Function
            default: throw Failure("Shader resources are incompatible with the fixture layout");
            }
        }
        i += count;
    }
    if (!main_found) throw Failure("Missing fragment entry point main");
    return words;
}

template<class T> T info(VkStructureType type) {
    T item{};
    item.sType = type;
    return item;
}

struct Shader {
    VkDevice device;
    VkShaderModule handle{};
    Shader(VkDevice d, const Words &code) : device(d) {
        auto ci = info<VkShaderModuleCreateInfo>(VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO);
        ci.codeSize = code.size() * 4;
        ci.pCode = code.data();
        check(vkCreateShaderModule(d, &ci, nullptr, &handle), "vkCreateShaderModule");
    }
    Shader(const Shader &) = delete;
    ~Shader() { vkDestroyShaderModule(device, handle, nullptr); }
};

struct Pipeline {
    VkDevice device;
    std::shared_ptr<Shader> fragment;
    bool wire;
    VkPipeline handle{};
    Pipeline(VkDevice d, std::shared_ptr<Shader> shader, bool w) :
        device(d), fragment(std::move(shader)), wire(w) {}
    Pipeline(const Pipeline &) = delete;
    ~Pipeline() {
        if (handle) vkDestroyPipeline(device, handle, nullptr);
    }
};

struct Frame {
    std::array<unsigned, 4> pixel{};
    unsigned lit{};
    bool uniform = true;
    uint64_t hash = 14695981039346656037ull;
};

class Renderer {
    VkInstance instance{};
    VkPhysicalDevice gpu{};
    VkPhysicalDeviceMemoryProperties memory{};
    uint32_t family{};
    bool lines{};
    std::string gpu_name;
    VkDevice device{};
    VkQueue queue{};
    VkCommandPool pool{};
    VkCommandBuffer commands{};
    VkImage image{};
    VkDeviceMemory image_memory{};
    VkImageView view{};
    VkBuffer staging{};
    VkDeviceMemory staging_memory{};
    VkRenderPass pass{};
    VkFramebuffer framebuffer{};
    VkPipelineLayout layout{};
    std::unique_ptr<Shader> vertex;
    // Retain the exact original handles. Only the last entry is active.
    std::vector<std::unique_ptr<Pipeline>> history;
    uint64_t frames{};
    using StatsFn = int (*)(FixtureStats *, size_t);
    StatsFn layer_stats{};

    FixtureStats stats() const {
        FixtureStats sample{};
        if (!layer_stats || !layer_stats(&sample, sizeof(sample)))
            throw Failure("Vulkan layer counters unavailable");
        return sample;
    }

    void choose_gpu() {
        uint32_t n = 0;
        check(vkEnumeratePhysicalDevices(instance, &n, nullptr), "vkEnumeratePhysicalDevices");
        if (!n) throw Failure("Vulkan loader found no physical devices");
        std::vector<VkPhysicalDevice> gpus(n);
        check(vkEnumeratePhysicalDevices(instance, &n, gpus.data()), "vkEnumeratePhysicalDevices");
        for (VkPhysicalDevice candidate : gpus) {
            VkFormatProperties properties{};
            vkGetPhysicalDeviceFormatProperties(candidate, format, &properties);
            if (!(properties.optimalTilingFeatures & VK_FORMAT_FEATURE_COLOR_ATTACHMENT_BIT)) continue;
            VkImageFormatProperties formats{};
            if (vkGetPhysicalDeviceImageFormatProperties(candidate, format, VK_IMAGE_TYPE_2D,
                    VK_IMAGE_TILING_OPTIMAL, VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT |
                    VK_IMAGE_USAGE_TRANSFER_SRC_BIT, 0, &formats) != VK_SUCCESS) continue;
            VkPhysicalDeviceFeatures features{};
            vkGetPhysicalDeviceFeatures(candidate, &features);
            uint32_t count = 0;
            vkGetPhysicalDeviceQueueFamilyProperties(candidate, &count, nullptr);
            std::vector<VkQueueFamilyProperties> queues(count);
            vkGetPhysicalDeviceQueueFamilyProperties(candidate, &count, queues.data());
            for (uint32_t i = 0; i < count; ++i) {
                if (!queues[i].queueCount || !(queues[i].queueFlags & VK_QUEUE_GRAPHICS_BIT)) continue;
                if (!gpu || (!lines && features.fillModeNonSolid)) {
                    gpu = candidate;
                    family = i;
                    lines = features.fillModeNonSolid;
                }
                break;
            }
        }
        if (!gpu) throw Failure("No compatible Vulkan RGBA8 graphics queue");
        VkPhysicalDeviceProperties props{};
        vkGetPhysicalDeviceProperties(gpu, &props);
        gpu_name = props.deviceName;
        vkGetPhysicalDeviceMemoryProperties(gpu, &memory);
    }

    void allocate(const VkMemoryRequirements &requirements, VkMemoryPropertyFlags flags,
            VkDeviceMemory &allocation) {
        auto ci = info<VkMemoryAllocateInfo>(VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO);
        ci.allocationSize = requirements.size;
        for (uint32_t i = 0; i < memory.memoryTypeCount; ++i) {
            if ((requirements.memoryTypeBits & (1u << i)) &&
                (memory.memoryTypes[i].propertyFlags & flags) == flags) {
                ci.memoryTypeIndex = i;
                check(vkAllocateMemory(device, &ci, nullptr, &allocation), "vkAllocateMemory");
                return;
            }
        }
        throw Failure("No compatible memory type");
    }

    void targets() {
        auto image_ci = info<VkImageCreateInfo>(VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO);
        image_ci.imageType = VK_IMAGE_TYPE_2D;
        image_ci.format = format;
        image_ci.extent = {side, side, 1};
        image_ci.mipLevels = image_ci.arrayLayers = 1;
        image_ci.samples = VK_SAMPLE_COUNT_1_BIT;
        image_ci.tiling = VK_IMAGE_TILING_OPTIMAL;
        image_ci.usage = VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT | VK_IMAGE_USAGE_TRANSFER_SRC_BIT;
        check(vkCreateImage(device, &image_ci, nullptr, &image), "vkCreateImage");
        VkMemoryRequirements requirements{};
        vkGetImageMemoryRequirements(device, image, &requirements);
        allocate(requirements, 0, image_memory);
        check(vkBindImageMemory(device, image, image_memory, 0), "vkBindImageMemory");

        auto view_ci = info<VkImageViewCreateInfo>(VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO);
        view_ci.image = image;
        view_ci.viewType = VK_IMAGE_VIEW_TYPE_2D;
        view_ci.format = format;
        view_ci.subresourceRange = {VK_IMAGE_ASPECT_COLOR_BIT, 0, 1, 0, 1};
        check(vkCreateImageView(device, &view_ci, nullptr, &view), "vkCreateImageView");

        auto buffer_ci = info<VkBufferCreateInfo>(VK_STRUCTURE_TYPE_BUFFER_CREATE_INFO);
        buffer_ci.size = image_bytes;
        buffer_ci.usage = VK_BUFFER_USAGE_TRANSFER_DST_BIT;
        check(vkCreateBuffer(device, &buffer_ci, nullptr, &staging), "vkCreateBuffer");
        vkGetBufferMemoryRequirements(device, staging, &requirements);
        allocate(requirements, VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT, staging_memory);
        check(vkBindBufferMemory(device, staging, staging_memory, 0), "vkBindBufferMemory");

        VkAttachmentDescription attachment{};
        attachment.format = format;
        attachment.samples = VK_SAMPLE_COUNT_1_BIT;
        attachment.loadOp = VK_ATTACHMENT_LOAD_OP_CLEAR;
        attachment.storeOp = VK_ATTACHMENT_STORE_OP_STORE;
        attachment.stencilLoadOp = VK_ATTACHMENT_LOAD_OP_DONT_CARE;
        attachment.stencilStoreOp = VK_ATTACHMENT_STORE_OP_DONT_CARE;
        attachment.initialLayout = VK_IMAGE_LAYOUT_UNDEFINED;
        attachment.finalLayout = VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL;
        VkAttachmentReference ref{0, VK_IMAGE_LAYOUT_COLOR_ATTACHMENT_OPTIMAL};
        VkSubpassDescription subpass{};
        subpass.pipelineBindPoint = VK_PIPELINE_BIND_POINT_GRAPHICS;
        subpass.colorAttachmentCount = 1;
        subpass.pColorAttachments = &ref;
        VkSubpassDependency copy_ready{};
        copy_ready.srcSubpass = 0;
        copy_ready.dstSubpass = VK_SUBPASS_EXTERNAL;
        copy_ready.srcStageMask = VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
        copy_ready.dstStageMask = VK_PIPELINE_STAGE_TRANSFER_BIT;
        copy_ready.srcAccessMask = VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT;
        copy_ready.dstAccessMask = VK_ACCESS_TRANSFER_READ_BIT;
        auto pass_ci = info<VkRenderPassCreateInfo>(VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO);
        pass_ci.attachmentCount = 1;
        pass_ci.pAttachments = &attachment;
        pass_ci.subpassCount = 1;
        pass_ci.pSubpasses = &subpass;
        pass_ci.dependencyCount = 1;
        pass_ci.pDependencies = &copy_ready;
        check(vkCreateRenderPass(device, &pass_ci, nullptr, &pass), "vkCreateRenderPass");
        auto fb = info<VkFramebufferCreateInfo>(VK_STRUCTURE_TYPE_FRAMEBUFFER_CREATE_INFO);
        fb.renderPass = pass;
        fb.attachmentCount = 1;
        fb.pAttachments = &view;
        fb.width = fb.height = side;
        fb.layers = 1;
        check(vkCreateFramebuffer(device, &fb, nullptr, &framebuffer), "vkCreateFramebuffer");
    }

    std::unique_ptr<Pipeline> pipeline(std::shared_ptr<Shader> frag, bool wire) {
        if (wire && !lines) throw Failure("Vulkan fillModeNonSolid is unsupported");
        auto candidate = std::make_unique<Pipeline>(device, std::move(frag), wire);
        VkPipelineShaderStageCreateInfo stages[2]{};
        for (auto &stage : stages) {
            stage.sType = VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO;
            stage.pName = "main";
        }
        stages[0].stage = VK_SHADER_STAGE_VERTEX_BIT;
        stages[0].module = vertex->handle;
        stages[1].stage = VK_SHADER_STAGE_FRAGMENT_BIT;
        stages[1].module = candidate->fragment->handle;
        auto vertices = info<VkPipelineVertexInputStateCreateInfo>(
            VK_STRUCTURE_TYPE_PIPELINE_VERTEX_INPUT_STATE_CREATE_INFO);
        auto assembly = info<VkPipelineInputAssemblyStateCreateInfo>(
            VK_STRUCTURE_TYPE_PIPELINE_INPUT_ASSEMBLY_STATE_CREATE_INFO);
        assembly.topology = VK_PRIMITIVE_TOPOLOGY_TRIANGLE_LIST;
        VkViewport viewport{0, 0, side, side, 0, 1};
        VkRect2D rect{{0, 0}, {side, side}};
        auto viewport_state = info<VkPipelineViewportStateCreateInfo>(
            VK_STRUCTURE_TYPE_PIPELINE_VIEWPORT_STATE_CREATE_INFO);
        viewport_state.viewportCount = viewport_state.scissorCount = 1;
        viewport_state.pViewports = &viewport;
        viewport_state.pScissors = &rect;
        auto raster = info<VkPipelineRasterizationStateCreateInfo>(
            VK_STRUCTURE_TYPE_PIPELINE_RASTERIZATION_STATE_CREATE_INFO);
        raster.polygonMode = wire ? VK_POLYGON_MODE_LINE : VK_POLYGON_MODE_FILL;
        raster.lineWidth = 1.0f;
        auto multisample = info<VkPipelineMultisampleStateCreateInfo>(
            VK_STRUCTURE_TYPE_PIPELINE_MULTISAMPLE_STATE_CREATE_INFO);
        multisample.rasterizationSamples = VK_SAMPLE_COUNT_1_BIT;
        VkPipelineColorBlendAttachmentState destination{};
        destination.colorWriteMask = VK_COLOR_COMPONENT_R_BIT | VK_COLOR_COMPONENT_G_BIT |
            VK_COLOR_COMPONENT_B_BIT | VK_COLOR_COMPONENT_A_BIT;
        auto blend = info<VkPipelineColorBlendStateCreateInfo>(
            VK_STRUCTURE_TYPE_PIPELINE_COLOR_BLEND_STATE_CREATE_INFO);
        blend.attachmentCount = 1;
        blend.pAttachments = &destination;
        auto ci = info<VkGraphicsPipelineCreateInfo>(VK_STRUCTURE_TYPE_GRAPHICS_PIPELINE_CREATE_INFO);
        ci.stageCount = 2;
        ci.pStages = stages;
        ci.pVertexInputState = &vertices;
        ci.pInputAssemblyState = &assembly;
        ci.pViewportState = &viewport_state;
        ci.pRasterizationState = &raster;
        ci.pMultisampleState = &multisample;
        ci.pColorBlendState = &blend;
        ci.layout = layout;
        ci.renderPass = pass;
        check(vkCreateGraphicsPipelines(device, VK_NULL_HANDLE, 1, &ci, nullptr, &candidate->handle),
              "vkCreateGraphicsPipelines");
        return candidate;
    }

    Frame render(const Pipeline &active) {
        check(vkResetCommandPool(device, pool, 0), "vkResetCommandPool");
        auto begin = info<VkCommandBufferBeginInfo>(VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO);
        begin.flags = VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT;
        check(vkBeginCommandBuffer(commands, &begin), "vkBeginCommandBuffer");
        VkClearValue black{};
        black.color.float32[3] = 1;
        auto render_pass = info<VkRenderPassBeginInfo>(VK_STRUCTURE_TYPE_RENDER_PASS_BEGIN_INFO);
        render_pass.renderPass = pass;
        render_pass.framebuffer = framebuffer;
        render_pass.renderArea.extent = {side, side};
        render_pass.clearValueCount = 1;
        render_pass.pClearValues = &black;
        vkCmdBeginRenderPass(commands, &render_pass, VK_SUBPASS_CONTENTS_INLINE);
        vkCmdBindPipeline(commands, VK_PIPELINE_BIND_POINT_GRAPHICS, active.handle);
        vkCmdDraw(commands, 6, 1, 0, 0);
        vkCmdEndRenderPass(commands);
        VkBufferImageCopy copy{};
        copy.imageSubresource = {VK_IMAGE_ASPECT_COLOR_BIT, 0, 0, 1};
        copy.imageExtent = {side, side, 1};
        vkCmdCopyImageToBuffer(commands, image, VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL, staging, 1, &copy);
        auto visible = info<VkMemoryBarrier>(VK_STRUCTURE_TYPE_MEMORY_BARRIER);
        visible.srcAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
        visible.dstAccessMask = VK_ACCESS_HOST_READ_BIT;
        vkCmdPipelineBarrier(commands, VK_PIPELINE_STAGE_TRANSFER_BIT, VK_PIPELINE_STAGE_HOST_BIT,
                             0, 1, &visible, 0, nullptr, 0, nullptr);
        check(vkEndCommandBuffer(commands), "vkEndCommandBuffer");
        auto submit = info<VkSubmitInfo>(VK_STRUCTURE_TYPE_SUBMIT_INFO);
        submit.commandBufferCount = 1;
        submit.pCommandBuffers = &commands;
        check(vkQueueSubmit(queue, 1, &submit, VK_NULL_HANDLE), "vkQueueSubmit");
        check(vkQueueWaitIdle(queue), "vkQueueWaitIdle");

        Frame result;
        void *mapped = nullptr;
        check(vkMapMemory(device, staging_memory, 0, VK_WHOLE_SIZE, 0, &mapped), "vkMapMemory");
        auto range = info<VkMappedMemoryRange>(VK_STRUCTURE_TYPE_MAPPED_MEMORY_RANGE);
        range.memory = staging_memory;
        range.size = VK_WHOLE_SIZE;
        VkResult invalidation = vkInvalidateMappedMemoryRanges(device, 1, &range);
        if (invalidation == VK_SUCCESS) {
            const auto *pixels = static_cast<const uint8_t *>(mapped);
            constexpr unsigned sample = 4 * (side * (side / 2) + side / 4);
            for (unsigned i = 0; i < 4; ++i) result.pixel[i] = pixels[sample + i];
            for (unsigned i = 0; i < image_bytes; i += 4) {
                if (pixels[i] || pixels[i + 1] || pixels[i + 2]) ++result.lit;
                if (std::memcmp(pixels + i, pixels + sample, 4) != 0) result.uniform = false;
                for (unsigned j = 0; j < 4; ++j)
                    result.hash = (result.hash ^ pixels[i + j]) * 1099511628211ull;
            }
        }
        vkUnmapMemory(device, staging_memory);
        check(invalidation, "vkInvalidateMappedMemoryRanges");
        ++frames;
        auto counters = stats();
        if (!counters.shader_creates || !counters.pipeline_creates ||
            counters.pipeline_binds != frames ||
            counters.bound_pipeline != reinterpret_cast<uintptr_t>(active.handle))
            throw Failure("Vulkan layer did not observe the active pipeline");
        return result;
    }

    std::string snapshot(const Frame &frame) const {
        DWORD handles{};
        if (!GetProcessHandleCount(GetCurrentProcess(), &handles))
            throw Failure("GetProcessHandleCount failed");
        const auto &active = *history.back();
        auto counters = stats();
        const auto &p = frame.pixel;
        std::ostringstream out;
        out << std::boolalpha << "{\"pid\":" << GetCurrentProcessId()
            << ",\"pixel\":[" << p[0] << ',' << p[1] << ',' << p[2] << ',' << p[3] << ']'
            << ",\"wireframe\":" << active.wire << ",\"depth\":" << history.size() - 1
            << ",\"frames\":" << frames << ",\"handles\":" << handles
            << ",\"shaderId\":\"" << active.fragment->handle << "\""
            << ",\"pipelineId\":\"" << active.handle << "\""
            << ",\"device\":" << quote(gpu_name) << ",\"supportsWireframe\":" << lines
            << ",\"litPixels\":" << frame.lit << ",\"totalPixels\":" << side * side
            << ",\"frameHash\":\"" << frame.hash << "\""
            << ",\"uniform\":" << frame.uniform << ",\"layer\":\"" FIXTURE_LAYER "\""
            << ",\"shaderCreates\":" << counters.shader_creates
            << ",\"pipelineCreates\":" << counters.pipeline_creates
            << ",\"pipelineBinds\":" << counters.pipeline_binds
            << ",\"shaderDestroys\":" << counters.shader_destroys
            << ",\"pipelineDestroys\":" << counters.pipeline_destroys
            << ",\"liveShaders\":" << counters.shader_creates - counters.shader_destroys
            << ",\"livePipelines\":" << counters.pipeline_creates - counters.pipeline_destroys << '}';
        return out.str();
    }

public:
    Renderer() = default;
    Renderer(const Renderer &) = delete;
    ~Renderer() { close(); }
    void open() {
        auto app = info<VkApplicationInfo>(VK_STRUCTURE_TYPE_APPLICATION_INFO);
        app.pApplicationName = FIXTURE_APP;
        app.apiVersion = VK_API_VERSION_1_0;
        auto instance_ci = info<VkInstanceCreateInfo>(VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO);
        instance_ci.pApplicationInfo = &app;
        check(vkCreateInstance(&instance_ci, nullptr, &instance), "vkCreateInstance");
        HMODULE layer = GetModuleHandleW(L"VK_LAYER_VOODOO_live.dll");
        if (!layer) throw Failure("Missing VK_LAYER_VOODOO_live in this process");
        layer_stats = std::bit_cast<StatsFn>(GetProcAddress(layer, "fixtureLayerStats"));
        if (!layer_stats) throw Failure("Layer stats export missing");
        choose_gpu();

        const float priority = 1;
        auto queue_ci = info<VkDeviceQueueCreateInfo>(VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO);
        queue_ci.queueFamilyIndex = family;
        queue_ci.queueCount = 1;
        queue_ci.pQueuePriorities = &priority;
        auto device_ci = info<VkDeviceCreateInfo>(VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO);
        VkPhysicalDeviceFeatures enabled{};
        enabled.fillModeNonSolid = lines;
        device_ci.pEnabledFeatures = &enabled;
        device_ci.queueCreateInfoCount = 1;
        device_ci.pQueueCreateInfos = &queue_ci;
        check(vkCreateDevice(gpu, &device_ci, nullptr, &device), "vkCreateDevice");
        vkGetDeviceQueue(device, family, 0, &queue);
        auto pool_ci = info<VkCommandPoolCreateInfo>(VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO);
        pool_ci.queueFamilyIndex = family;
        check(vkCreateCommandPool(device, &pool_ci, nullptr, &pool), "vkCreateCommandPool");
        auto command_ci = info<VkCommandBufferAllocateInfo>(VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO);
        command_ci.commandPool = pool;
        command_ci.commandBufferCount = 1;
        check(vkAllocateCommandBuffers(device, &command_ci, &commands), "vkAllocateCommandBuffers");
        targets();
        auto layout_ci = info<VkPipelineLayoutCreateInfo>(VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO);
        check(vkCreatePipelineLayout(device, &layout_ci, nullptr, &layout), "vkCreatePipelineLayout");
        vertex = std::make_unique<Shader>(device, read_binary("vk.vert.spv"));
        auto fragment = std::make_shared<Shader>(device, read_binary("vk.frag.spv"));
        history.push_back(pipeline(fragment, false));
    }

    std::string command(std::string_view line) {
        if (line == "status") return snapshot(render(*history.back()));
        if (line == "undo") {
            if (history.size() < 2) throw Failure("No pending pipeline");
            Frame frame = render(*history[history.size() - 2]);
            history.pop_back();
            return snapshot(frame);
        }
        if (history.size() >= 4097) throw Failure("Pipeline journal full");
        auto fragment = history.back()->fragment;
        bool wire = history.back()->wire;
        if (line.starts_with("shader "))
            fragment = std::make_shared<Shader>(device, decode(line.substr(7)));
        else if (line == "wire 1" || line == "wire 0") wire = line.back() == '1';
        else throw Failure("Invalid Vulkan command");
        // Pipeline creation has no effect on command bindings. Reserve the
        // history entry before the first bind and unwind it if rendering fails.
        history.push_back(pipeline(fragment, wire));
        try {
            return snapshot(render(*history.back()));
        } catch (...) {
            history.pop_back();
            throw;
        }
    }

    bool close() noexcept {
        bool good = true;
        if (device) {
            good = vkDeviceWaitIdle(device) == VK_SUCCESS;
            vkDestroyCommandPool(device, pool, nullptr);
            history.clear();
            vertex.reset();
            vkDestroyPipelineLayout(device, layout, nullptr);
            vkDestroyFramebuffer(device, framebuffer, nullptr);
            vkDestroyRenderPass(device, pass, nullptr);
            vkDestroyImageView(device, view, nullptr);
            vkDestroyImage(device, image, nullptr);
            vkDestroyBuffer(device, staging, nullptr);
            vkFreeMemory(device, image_memory, nullptr);
            vkFreeMemory(device, staging_memory, nullptr);
            FixtureStats counters{};
            good = good && layer_stats && layer_stats(&counters, sizeof(counters)) &&
                counters.shader_creates == counters.shader_destroys &&
                counters.pipeline_creates == counters.pipeline_destroys;
            vkDestroyDevice(device, nullptr);
            device = VK_NULL_HANDLE;
        }
        if (instance) {
            vkDestroyInstance(instance, nullptr);
            instance = VK_NULL_HANDLE;
        }
        return good;
    }
};
} // namespace

int main(int argc, char **) {
    if (argc != 1) return 2;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
    Renderer renderer;
    std::string startup_error;
    try {
        renderer.open();
    } catch (const std::exception &error) {
        startup_error = error.what();
        std::cerr << startup_error << '\n';
    }
    std::string line;
    while (std::getline(std::cin, line)) {
        if (std::cin.eof()) return 1; // Reject a truncated command at EOF.
        try {
            if (!startup_error.empty()) throw Failure(startup_error);
            std::cout << renderer.command(line) << std::endl;
        } catch (const std::exception &error) {
            std::cout << "{\"error\":" << quote(error.what()) << "}" << std::endl;
        }
        if (!std::cout) return 1;
    }
    if (!renderer.close()) {
        std::cerr << "Vulkan shutdown failed or layer observed unbalanced destruction\n";
        return 1;
    }
    return std::cin.bad() || !startup_error.empty() ? 1 : 0;
}
