#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <vulkan/vulkan.hpp>

#include <array>
#include <cstdint>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <stdexcept>
#include <vector>

namespace {
constexpr uint32_t side = 32;
constexpr auto format = vk::Format::eR8G8B8A8Unorm;
constexpr auto colorTarget = vk::ImageUsageFlagBits::eColorAttachment | vk::ImageUsageFlagBits::eTransferSrc;
using Pixel = std::array<uint8_t, 4>;

std::filesystem::path programDirectory() {
    std::array<wchar_t, 32768> name;
    auto count = GetModuleFileNameW(nullptr, name.data(), name.size());
    if (count == 0 || count >= name.size()) throw std::runtime_error("Cannot locate executable directory");
    return std::filesystem::path(name.data()).parent_path();
}

vk::UniqueShaderModule loadShader(vk::Device device, const std::filesystem::path &file) {
    std::ifstream in(file, std::ios::binary | std::ios::ate);
    auto length = std::streamoff(in.tellg());
    if (length < 20 || length > 256 * 1024 || length % 4 != 0) throw std::runtime_error("Bad shader file");
    std::vector<uint32_t> words(length / 4);
    if (!in.seekg(0).read(reinterpret_cast<char *>(words.data()), length) || words.front() != 0x07230203)
        throw std::runtime_error("Could not read SPIR-V");
    return device.createShaderModuleUnique(vk::ShaderModuleCreateInfo({}, length, words.data()));
}

struct Adapter {
    vk::PhysicalDevice gpu;
    uint32_t family;
};

Adapter selectAdapter(vk::Instance instance) {
    for (auto gpu : instance.enumeratePhysicalDevices()) {
        if (!gpu.getFeatures().fillModeNonSolid ||
            !(gpu.getFormatProperties(format).optimalTilingFeatures & vk::FormatFeatureFlagBits::eColorAttachment))
            continue;
        auto families = gpu.getQueueFamilyProperties();
        for (uint32_t i = 0; i < families.size(); ++i) {
            if (families[i].queueCount && (families[i].queueFlags & vk::QueueFlagBits::eGraphics)) return {gpu, i};
        }
    }
    throw std::runtime_error("No Vulkan graphics queue with non-solid fill support");
}

vk::UniqueDeviceMemory allocate(vk::Device device, vk::PhysicalDevice gpu, vk::MemoryRequirements req,
                                vk::MemoryPropertyFlags flags = {}) {
    auto props = gpu.getMemoryProperties();
    for (uint32_t i = 0; i < props.memoryTypeCount; ++i) {
        if ((req.memoryTypeBits & (1u << i)) && (props.memoryTypes[i].propertyFlags & flags) == flags)
            return device.allocateMemoryUnique(vk::MemoryAllocateInfo(req.size, i));
    }
    throw std::runtime_error("No compatible Vulkan memory type");
}

vk::UniqueRenderPass renderPass(vk::Device device) {
    vk::AttachmentDescription color({}, format, vk::SampleCountFlagBits::e1,
        vk::AttachmentLoadOp::eClear, vk::AttachmentStoreOp::eStore,
        vk::AttachmentLoadOp::eDontCare, vk::AttachmentStoreOp::eDontCare,
        vk::ImageLayout::eUndefined, vk::ImageLayout::eTransferSrcOptimal);
    vk::AttachmentReference ref(0, vk::ImageLayout::eColorAttachmentOptimal);
    vk::SubpassDescription pass({}, vk::PipelineBindPoint::eGraphics, 0, nullptr, 1, &ref);
    vk::SubpassDependency ready(0, VK_SUBPASS_EXTERNAL, vk::PipelineStageFlagBits::eColorAttachmentOutput,
        vk::PipelineStageFlagBits::eTransfer, vk::AccessFlagBits::eColorAttachmentWrite, vk::AccessFlagBits::eTransferRead);
    return device.createRenderPassUnique(vk::RenderPassCreateInfo({}, 1, &color, 1, &pass, 1, &ready));
}

vk::UniquePipeline graphicsPipeline(vk::Device device, vk::RenderPass pass, vk::PipelineLayout layout,
                                    vk::ShaderModule vertex, vk::ShaderModule fragment) {
    const vk::PipelineShaderStageCreateInfo stages[] = {
        {{}, vk::ShaderStageFlagBits::eVertex, vertex, "main"},
        {{}, vk::ShaderStageFlagBits::eFragment, fragment, "main"},
    };
    vk::PipelineVertexInputStateCreateInfo input;
    vk::PipelineInputAssemblyStateCreateInfo assembly({}, vk::PrimitiveTopology::eTriangleList);
    vk::Viewport viewport(0, 0, side, side, 0, 1);
    vk::Rect2D area({0, 0}, {side, side});
    vk::PipelineViewportStateCreateInfo view({}, 1, &viewport, 1, &area);
    vk::PipelineRasterizationStateCreateInfo raster;
    raster.setLineWidth(1.0f);
    vk::PipelineMultisampleStateCreateInfo sampling;
    vk::PipelineColorBlendAttachmentState write;
    write.setColorWriteMask(vk::ColorComponentFlagBits::eR | vk::ColorComponentFlagBits::eG |
                            vk::ColorComponentFlagBits::eB | vk::ColorComponentFlagBits::eA);
    vk::PipelineColorBlendStateCreateInfo blend({}, false, vk::LogicOp::eCopy, 1, &write);
    vk::GraphicsPipelineCreateInfo info({}, 2, stages, &input, &assembly, nullptr, &view, &raster,
                                        &sampling, nullptr, &blend, nullptr, layout, pass);
    auto result = device.createGraphicsPipelineUnique({}, info);
    if (result.result != vk::Result::eSuccess || !result.value) throw std::runtime_error("No graphics pipeline");
    return std::move(result.value);
}

void preview() {
    auto directory = programDirectory();
    vk::ApplicationInfo app("PalettePreview", 1, nullptr, 0, VK_API_VERSION_1_0);
    auto instance = vk::createInstanceUnique(vk::InstanceCreateInfo({}, &app));
    auto [gpu, family] = selectAdapter(*instance);
    float priority = 1.0f;
    vk::DeviceQueueCreateInfo request({}, family, 1, &priority);
    vk::PhysicalDeviceFeatures features;
    features.fillModeNonSolid = true;
    auto device = gpu.createDeviceUnique(vk::DeviceCreateInfo({}, 1, &request, 0, nullptr, 0, nullptr, &features));
    auto queue = device->getQueue(family, 0);
    auto vertex = loadShader(*device, directory / "preview.vert.spv");
    auto fragment = loadShader(*device, directory / "preview.frag.spv");

    // The allocations outlive their bound image and buffer.
    vk::UniqueDeviceMemory colorMemory, readbackMemory;
    auto color = device->createImageUnique(vk::ImageCreateInfo({}, vk::ImageType::e2D, format, {side, side, 1},
        1, 1, vk::SampleCountFlagBits::e1, vk::ImageTiling::eOptimal, colorTarget));
    colorMemory = allocate(*device, gpu, device->getImageMemoryRequirements(*color));
    device->bindImageMemory(*color, *colorMemory, 0);
    vk::ImageSubresourceRange range(vk::ImageAspectFlagBits::eColor, 0, 1, 0, 1);
    auto view = device->createImageViewUnique(vk::ImageViewCreateInfo({}, *color, vk::ImageViewType::e2D, format, {}, range));
    auto readback = device->createBufferUnique(vk::BufferCreateInfo({}, sizeof(Pixel), vk::BufferUsageFlagBits::eTransferDst));
    readbackMemory = allocate(*device, gpu, device->getBufferMemoryRequirements(*readback),
        vk::MemoryPropertyFlagBits::eHostVisible | vk::MemoryPropertyFlagBits::eHostCoherent);
    device->bindBufferMemory(*readback, *readbackMemory, 0);
    auto pass = renderPass(*device);
    auto frame = device->createFramebufferUnique(vk::FramebufferCreateInfo({}, *pass, 1, &*view, side, side, 1));
    auto layout = device->createPipelineLayoutUnique(vk::PipelineLayoutCreateInfo{});
    auto pool = device->createCommandPoolUnique(vk::CommandPoolCreateInfo({}, family));
    auto commands = device->allocateCommandBuffersUnique(
        vk::CommandBufferAllocateInfo(*pool, vk::CommandBufferLevel::ePrimary, 1));
    auto cmd = *commands.front();
    vk::ClearValue black(vk::ClearColorValue(std::array<float, 4>{0, 0, 0, 1}));
    vk::BufferImageCopy center(0, 0, 0, {vk::ImageAspectFlagBits::eColor, 0, 0, 1},
                               {side / 2, side / 2, 0}, {1, 1, 1});
    vk::MemoryBarrier visible(vk::AccessFlagBits::eTransferWrite, vk::AccessFlagBits::eHostRead);
    std::string command;
    while (std::getline(std::cin, command)) {
        if (command != "draw") throw std::runtime_error("Expected draw");
        auto pipeline = graphicsPipeline(*device, *pass, *layout, *vertex, *fragment);
        device->resetCommandPool(*pool);
        cmd.begin(vk::CommandBufferBeginInfo(vk::CommandBufferUsageFlagBits::eOneTimeSubmit));
        cmd.beginRenderPass(vk::RenderPassBeginInfo(*pass, *frame, {{0, 0}, {side, side}}, 1, &black),
                            vk::SubpassContents::eInline);
        cmd.bindPipeline(vk::PipelineBindPoint::eGraphics, *pipeline);
        cmd.draw(3, 1, 0, 0);
        cmd.endRenderPass();
        cmd.copyImageToBuffer(*color, vk::ImageLayout::eTransferSrcOptimal, *readback, center);
        cmd.pipelineBarrier(vk::PipelineStageFlagBits::eTransfer, vk::PipelineStageFlagBits::eHost,
                            {}, visible, {}, {});
        cmd.end();
        queue.submit(vk::SubmitInfo({}, {}, {}, 1, &cmd), {});
        queue.waitIdle();

        Pixel pixel;
        std::memcpy(pixel.data(), device->mapMemory(*readbackMemory, 0, sizeof(pixel)), sizeof(pixel));
        device->unmapMemory(*readbackMemory);
        std::cout << "{\"pixel\":[" << +pixel[0] << ',' << +pixel[1] << ',' << +pixel[2] << ',' << +pixel[3]
                  << "]}" << std::endl;
        if (!std::cout) throw std::runtime_error("Failed to write pixel");
    }
    if (!std::cin.eof()) throw std::runtime_error("Command input failed");
}
} // namespace

int main() {
    try {
        preview();
        return 0;
    } catch (const std::exception &e) {
        std::cerr << e.what() << '\n';
        return 1;
    }
}
