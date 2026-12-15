#pragma once
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>
#include <d3d12.h>
#include <dxgi1_4.h>
#include <d3dcompiler.h>
#include <wrl/client.h>

#include <cstdint>
#include <cstdio>
#include <cstring>

// One synchronous, offscreen WARP context per fixture. Keep the submitted PSO
// alive even if signaling or waiting fails after ExecuteCommandLists returns.
class Renderer final {
    template<class T> using Ptr = Microsoft::WRL::ComPtr<T>;
    static constexpr UINT side = 32;
    static constexpr DXGI_FORMAT format = DXGI_FORMAT_R8G8B8A8_UNORM;
    static constexpr float clear[4] = {0, 0, 0, 1};

    Ptr<ID3D12Device> device;
    Ptr<ID3D12CommandQueue> queue;
    Ptr<ID3D12CommandAllocator> allocator;
    Ptr<ID3D12GraphicsCommandList> list;
    Ptr<ID3D12Fence> fence;
    Ptr<ID3D12PipelineState> pending;
    Ptr<ID3D12RootSignature> root;
    Ptr<ID3DBlob> vertex;
    Ptr<ID3D12DescriptorHeap> heap;
    Ptr<ID3D12Resource> target, readback;
    D3D12_CPU_DESCRIPTOR_HANDLE rtv{};
    D3D12_PLACED_SUBRESOURCE_FOOTPRINT layout{};
    UINT64 byteCount = 0;
    HANDLE event = nullptr;
    UINT64 submitted = 0, completed = 0, draws = 0;
    unsigned colored = 0;
    UINT64 hash = 0;

    HRESULT createTarget() {
        D3D12_DESCRIPTOR_HEAP_DESC descriptors{};
        descriptors.Type = D3D12_DESCRIPTOR_HEAP_TYPE_RTV;
        descriptors.NumDescriptors = 1;
        HRESULT hr = device->CreateDescriptorHeap(&descriptors, IID_PPV_ARGS(heap.GetAddressOf()));
        if (FAILED(hr)) return hr;
        rtv = heap->GetCPUDescriptorHandleForHeapStart();

        D3D12_HEAP_PROPERTIES props{};
        props.Type = D3D12_HEAP_TYPE_DEFAULT;
        props.CreationNodeMask = props.VisibleNodeMask = 1;
        D3D12_RESOURCE_DESC texture{};
        texture.Dimension = D3D12_RESOURCE_DIMENSION_TEXTURE2D;
        texture.Width = texture.Height = side;
        texture.DepthOrArraySize = texture.MipLevels = 1;
        texture.Format = format;
        texture.SampleDesc.Count = 1;
        texture.Flags = D3D12_RESOURCE_FLAG_ALLOW_RENDER_TARGET;
        D3D12_CLEAR_VALUE initial{};
        initial.Format = format;
        std::memcpy(initial.Color, clear, sizeof clear);
        hr = device->CreateCommittedResource(&props, D3D12_HEAP_FLAG_NONE, &texture,
                 D3D12_RESOURCE_STATE_COPY_SOURCE, &initial, IID_PPV_ARGS(target.GetAddressOf()));
        if (FAILED(hr)) return hr;
        device->CreateRenderTargetView(target.Get(), nullptr, rtv);

        // Pitch is aligned to D3D12_TEXTURE_DATA_PITCH_ALIGNMENT, even though
        // only 128 bytes of each row contain pixels.
        device->GetCopyableFootprints(&texture, 0, 1, 0, &layout, nullptr, nullptr, &byteCount);
        if (!byteCount || byteCount == UINT64_MAX) return E_INVALIDARG;
        props.Type = D3D12_HEAP_TYPE_READBACK;
        D3D12_RESOURCE_DESC buffer{};
        buffer.Dimension = D3D12_RESOURCE_DIMENSION_BUFFER;
        buffer.Width = byteCount;
        buffer.Height = buffer.DepthOrArraySize = buffer.MipLevels = 1;
        buffer.SampleDesc.Count = 1;
        buffer.Layout = D3D12_TEXTURE_LAYOUT_ROW_MAJOR;
        return device->CreateCommittedResource(&props, D3D12_HEAP_FLAG_NONE, &buffer,
                 D3D12_RESOURCE_STATE_COPY_DEST, nullptr, IID_PPV_ARGS(readback.GetAddressOf()));
    }

    HRESULT createShaders() {
        D3D12_ROOT_SIGNATURE_DESC signature{};
        Ptr<ID3DBlob> serialized;
        HRESULT hr = D3D12SerializeRootSignature(&signature, D3D_ROOT_SIGNATURE_VERSION_1,
                                                 &serialized, nullptr);
        if (FAILED(hr)) return hr;
        hr = device->CreateRootSignature(0, serialized->GetBufferPointer(),
                serialized->GetBufferSize(), IID_PPV_ARGS(root.GetAddressOf()));
        if (FAILED(hr)) return hr;
        // Triangle strip spans all four corners without vertex buffers.
        static constexpr char source[] =
            "float4 main(uint i : SV_VertexID) : SV_Position {"
            "return float4((i & 1) ? 1.0 : -1.0, (i & 2) ? -1.0 : 1.0, 0, 1);"
            "}";
        return D3DCompile(source, sizeof source - 1, "dx12.vs", nullptr, nullptr, "main",
                          "vs_5_0", D3DCOMPILE_ENABLE_STRICTNESS, 0, &vertex, nullptr);
    }

    void transition(D3D12_RESOURCE_STATES before, D3D12_RESOURCE_STATES after) {
        D3D12_RESOURCE_BARRIER barrier{};
        barrier.Type = D3D12_RESOURCE_BARRIER_TYPE_TRANSITION;
        barrier.Transition.pResource = target.Get();
        barrier.Transition.StateBefore = before;
        barrier.Transition.StateAfter = after;
        barrier.Transition.Subresource = D3D12_RESOURCE_BARRIER_ALL_SUBRESOURCES;
        list->ResourceBarrier(1, &barrier);
    }

    HRESULT sample(BYTE rgba[4]) {
        void *data = nullptr;
        const D3D12_RANGE range{0, static_cast<SIZE_T>(byteCount)};
        HRESULT hr = readback->Map(0, &range, &data);
        if (FAILED(hr)) return hr;
        const auto *pixels = static_cast<const BYTE *>(data) + layout.Offset;
        colored = 0;
        hash = 14695981039346656037ull;
        for (UINT y = 0; y < side; ++y) {
            const BYTE *row = pixels + y * layout.Footprint.RowPitch;
            // Stay clear of the strip's shared diagonal in wireframe mode.
            if (y == side / 2) std::memcpy(rgba, row + (side / 2 + 4) * 4, 4);
            for (UINT x = 0; x < side; ++x) {
                const BYTE *pixel = row + x * 4;
                if (pixel[0] || pixel[1] || pixel[2]) ++colored;
                for (int channel = 0; channel < 4; ++channel) {
                    hash ^= pixel[channel];
                    hash *= 1099511628211ull;
                }
            }
        }
        const D3D12_RANGE noWrites{0, 0};
        readback->Unmap(0, &noWrites);
        return S_OK;
    }

public:
    Renderer() = default;
    Renderer(const Renderer &) = delete;
    Renderer &operator=(const Renderer &) = delete;
    ~Renderer() { shutdown(); }

    HRESULT init() {
        Ptr<IDXGIFactory4> factory;
        Ptr<IDXGIAdapter> warp;
        HRESULT hr = CreateDXGIFactory1(IID_PPV_ARGS(factory.GetAddressOf()));
        if (FAILED(hr)) return hr;
        hr = factory->EnumWarpAdapter(IID_PPV_ARGS(warp.GetAddressOf()));
        if (FAILED(hr)) return hr;
        hr = D3D12CreateDevice(warp.Get(), D3D_FEATURE_LEVEL_11_0, IID_PPV_ARGS(device.GetAddressOf()));
        if (FAILED(hr)) return hr;

        D3D12_COMMAND_QUEUE_DESC desc{};
        desc.Type = D3D12_COMMAND_LIST_TYPE_DIRECT;
        hr = device->CreateCommandQueue(&desc, IID_PPV_ARGS(queue.GetAddressOf()));
        if (FAILED(hr)) return hr;
        hr = device->CreateCommandAllocator(desc.Type, IID_PPV_ARGS(allocator.GetAddressOf()));
        if (FAILED(hr)) return hr;
        hr = device->CreateCommandList(0, desc.Type, allocator.Get(), nullptr,
                                       IID_PPV_ARGS(list.GetAddressOf()));
        if (FAILED(hr)) return hr;
        hr = list->Close();
        if (FAILED(hr)) return hr;
        hr = device->CreateFence(0, D3D12_FENCE_FLAG_NONE, IID_PPV_ARGS(fence.GetAddressOf()));
        if (FAILED(hr)) return hr;
        event = CreateEventW(nullptr, FALSE, FALSE, nullptr);
        if (!event) return HRESULT_FROM_WIN32(GetLastError());
        hr = createTarget();
        if (FAILED(hr)) return hr;
        return createShaders();
    }

    HRESULT createPSO(ID3DBlob *pixelShader, bool wireframe, ID3D12PipelineState **out) {
        if (!pixelShader || !out) return E_POINTER;
        D3D12_GRAPHICS_PIPELINE_STATE_DESC pso{};
        pso.pRootSignature = root.Get();
        pso.VS = {vertex->GetBufferPointer(), vertex->GetBufferSize()};
        pso.PS = {pixelShader->GetBufferPointer(), pixelShader->GetBufferSize()};
        auto &blend = pso.BlendState.RenderTarget[0];
        blend.SrcBlend = blend.SrcBlendAlpha = D3D12_BLEND_ONE;
        blend.DestBlend = blend.DestBlendAlpha = D3D12_BLEND_ZERO;
        blend.BlendOp = blend.BlendOpAlpha = D3D12_BLEND_OP_ADD;
        blend.LogicOp = D3D12_LOGIC_OP_NOOP;
        blend.RenderTargetWriteMask = D3D12_COLOR_WRITE_ENABLE_ALL;
        pso.SampleMask = UINT_MAX;
        pso.RasterizerState.FillMode = wireframe ? D3D12_FILL_MODE_WIREFRAME : D3D12_FILL_MODE_SOLID;
        pso.RasterizerState.CullMode = D3D12_CULL_MODE_NONE;
        pso.RasterizerState.DepthClipEnable = TRUE;
        pso.DepthStencilState.DepthFunc = D3D12_COMPARISON_FUNC_ALWAYS;
        pso.DepthStencilState.FrontFace = pso.DepthStencilState.BackFace = {
            D3D12_STENCIL_OP_KEEP, D3D12_STENCIL_OP_KEEP, D3D12_STENCIL_OP_KEEP,
            D3D12_COMPARISON_FUNC_ALWAYS};
        pso.PrimitiveTopologyType = D3D12_PRIMITIVE_TOPOLOGY_TYPE_TRIANGLE;
        pso.NumRenderTargets = 1;
        pso.RTVFormats[0] = format;
        pso.SampleDesc.Count = 1;
        return device->CreateGraphicsPipelineState(&pso, IID_PPV_ARGS(out));
    }

    HRESULT waitIdle() {
        if (!pending) return device ? device->GetDeviceRemovedReason() : S_OK;
        // A failed Signal can be retried without losing the outstanding PSO.
        if (submitted == completed) {
            HRESULT hr = queue->Signal(fence.Get(), submitted + 1);
            if (FAILED(hr)) return hr;
            ++submitted;
        }
        if (fence->GetCompletedValue() < submitted) {
            HRESULT hr = fence->SetEventOnCompletion(submitted, event);
            if (FAILED(hr)) return hr;
            DWORD result = WaitForSingleObject(event, 2000);
            if (result == WAIT_FAILED) return HRESULT_FROM_WIN32(GetLastError());
            if (result != WAIT_OBJECT_0) return HRESULT_FROM_WIN32(ERROR_TIMEOUT);
        }
        const UINT64 value = fence->GetCompletedValue();
        HRESULT hr = device->GetDeviceRemovedReason();
        if (FAILED(hr)) return hr;
        if (value == UINT64_MAX || value < submitted) return E_FAIL;
        completed = value;
        pending.Reset();
        return S_OK;
    }

    HRESULT draw(ID3D12PipelineState *pso, BYTE rgba[4]) {
        if (!pso || !rgba) return E_POINTER;
        HRESULT hr = waitIdle();
        if (FAILED(hr)) return hr;
        hr = allocator->Reset();
        if (FAILED(hr)) return hr;
        hr = list->Reset(allocator.Get(), pso);
        if (FAILED(hr)) return hr;
        transition(D3D12_RESOURCE_STATE_COPY_SOURCE, D3D12_RESOURCE_STATE_RENDER_TARGET);
        list->SetGraphicsRootSignature(root.Get());
        const D3D12_VIEWPORT viewport{0, 0, float(side), float(side), 0, 1};
        const D3D12_RECT scissor{0, 0, side, side};
        list->RSSetViewports(1, &viewport);
        list->RSSetScissorRects(1, &scissor);
        list->OMSetRenderTargets(1, &rtv, FALSE, nullptr);
        list->ClearRenderTargetView(rtv, clear, 0, nullptr);
        list->IASetPrimitiveTopology(D3D_PRIMITIVE_TOPOLOGY_TRIANGLESTRIP);
        list->DrawInstanced(4, 1, 0, 0);
        transition(D3D12_RESOURCE_STATE_RENDER_TARGET, D3D12_RESOURCE_STATE_COPY_SOURCE);

        D3D12_TEXTURE_COPY_LOCATION src{}, dst{};
        src.pResource = target.Get();
        src.Type = D3D12_TEXTURE_COPY_TYPE_SUBRESOURCE_INDEX;
        dst.pResource = readback.Get();
        dst.Type = D3D12_TEXTURE_COPY_TYPE_PLACED_FOOTPRINT;
        dst.PlacedFootprint = layout;
        list->CopyTextureRegion(&dst, 0, 0, 0, &src, nullptr);
        hr = list->Close();
        if (FAILED(hr)) return hr;
        pending = pso;
        ID3D12CommandList *commands[] = {list.Get()};
        queue->ExecuteCommandLists(1, commands);
        ++draws;
        hr = waitIdle();
        if (FAILED(hr)) return hr;
        return sample(rgba);
    }

    unsigned coloredPixels() const { return colored; }
    static constexpr unsigned totalPixels() { return side * side; }
    unsigned long long frameHash() const { return hash; }
    unsigned long long completedFence() const { return completed; }
    unsigned long long drawCount() const { return draws; }

    HRESULT shutdown() {
        HRESULT hr = waitIdle();
        list.Reset();
        allocator.Reset();
        queue.Reset();
        pending.Reset();
        readback.Reset();
        target.Reset();
        heap.Reset();
        root.Reset();
        vertex.Reset();
        fence.Reset();
        if (event && !CloseHandle(event) && SUCCEEDED(hr)) hr = HRESULT_FROM_WIN32(GetLastError());
        event = nullptr;
        const ULONG refs = device.Reset();
        if (refs) {
            std::fprintf(stderr, "DX12 device retained %lu references\n", refs);
            if (SUCCEEDED(hr)) hr = E_FAIL;
        }
        return hr;
    }
};
