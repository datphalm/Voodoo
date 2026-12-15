// This fixture or extension owns the only device, HWND, pipeline and draw calls.
// The driver can provide shader source, but no addresses, window IDs or PIDs.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <d3d11.h>
#include <d3dcompiler.h>
#include <wrl/client.h>

#include <array>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

namespace {
using Microsoft::WRL::ComPtr;
using std::runtime_error;
using std::string;
constexpr UINT side = 32;
constexpr size_t maxSource = 65536;
constexpr size_t maxDepth = 4096;

void check(HRESULT result, const char *operation) {
    if (FAILED(result)) {
        char detail[160];
        std::snprintf(detail, sizeof detail, "%s failed (HRESULT 0x%08lx)",
                      operation, static_cast<unsigned long>(result));
        throw runtime_error(detail);
    }
}

// Compiler diagnostics can include arbitrary source text. Escape them for a
// bounded single-line private protocol, including Windows code-page bytes.
void report(const char *message) {
    std::fputs("{\"error\":\"", stdout);
    for (size_t i = 0; i < 1024 && message[i]; ++i) {
        unsigned char c = message[i];
        if (c == '"' || c == '\\') std::putchar('\\');
        if (c < 32 || c >= 127) std::printf("\\u%04x", unsigned(c));
        else std::putchar(c);
    }
    std::puts("\"}");
}

int nibble(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return 10 + c - 'a';
    if (c >= 'A' && c <= 'F') return 10 + c - 'A';
    throw runtime_error("invalid shader hex");
}

string decode(const string &command) {
    const size_t bytes = command.size() - 7;
    if (!bytes || (bytes & 1) || bytes > maxSource * 2)
        throw runtime_error("expected 1 to 65536 hex-encoded HLSL bytes");
    string result;
    result.reserve(bytes / 2);
    for (size_t i = 7; i < command.size(); i += 2) {
        char c = static_cast<char>((nibble(command[i]) << 4) | nibble(command[i + 1]));
        if (!c) throw runtime_error("NUL in shader");
        result.push_back(c);
    }
    if (!MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, result.data(),
                             static_cast<int>(result.size()), nullptr, 0))
        throw runtime_error("HLSL must be UTF-8");
    return result;
}

ComPtr<ID3DBlob> compile(const string &source, const char *profile) {
    ComPtr<ID3DBlob> code, diagnostics;
    // Null include handler prevents reads from the filesystem.
    HRESULT hr = D3DCompile(source.data(), source.size(), "fixture.hlsl", nullptr,
                            nullptr, "main", profile, D3DCOMPILE_ENABLE_STRICTNESS,
                            0, &code, &diagnostics);
    if (FAILED(hr) && diagnostics) {
        string message(static_cast<char *>(diagnostics->GetBufferPointer()),
                       diagnostics->GetBufferSize());
        throw runtime_error("D3DCompile: " + message);
    }
    check(hr, "D3DCompile");
    return code;
}

struct HiddenWindow {
    HWND handle = CreateWindowExW(0, L"STATIC", L"VDP WARP fixture", WS_POPUP,
                                  0, 0, side, side, nullptr, nullptr,
                                  GetModuleHandleW(nullptr), nullptr);
    HiddenWindow() {
        if (!handle)
            throw runtime_error("CreateWindowExW failed: " + std::to_string(GetLastError()));
    }
    HiddenWindow(const HiddenWindow &) = delete;
    ~HiddenWindow() { DestroyWindow(handle); }
};

struct Pipeline {
    ComPtr<ID3D11PixelShader> ps;
    ComPtr<ID3D11RasterizerState> rs;

    bool same(const Pipeline &other) const {
        return ps.Get() == other.ps.Get() && rs.Get() == other.rs.Get();
    }
};

struct Frame {
    std::array<BYTE,4> pixel{};
    unsigned colored = 0;
    uint64_t hash = 14695981039346656037ull;
    HRESULT present = S_OK;
    DWORD handles = 0;
};

class Renderer {
    HiddenWindow window;
    ComPtr<ID3D11Device> device;
    ComPtr<ID3D11DeviceContext> context;
    ComPtr<IDXGISwapChain> chain;
    ComPtr<ID3D11Texture2D> back, staging;
    ComPtr<ID3D11RenderTargetView> target;
    ComPtr<ID3D11VertexShader> vertex;
    ComPtr<ID3D11Buffer> indices;
    Pipeline active;
    std::vector<Pipeline> history;
    unsigned long long draws = 0, indexed = 0, presents = 0, frames = 0;
    unsigned long long psBinds = 0, rsBinds = 0;

    ComPtr<ID3D11PixelShader> makeShader(const string &source) {
        auto blob = compile(source, "ps_5_0");
        ComPtr<ID3D11PixelShader> shader;
        check(device->CreatePixelShader(blob->GetBufferPointer(), blob->GetBufferSize(),
                                        nullptr, &shader), "CreatePixelShader");
        return shader;
    }

    ComPtr<ID3D11RasterizerState> makeRaster(bool wireframe) {
        D3D11_RASTERIZER_DESC desc{};
        desc.FillMode = wireframe ? D3D11_FILL_WIREFRAME : D3D11_FILL_SOLID;
        desc.CullMode = D3D11_CULL_NONE;
        desc.DepthClipEnable = TRUE;
        ComPtr<ID3D11RasterizerState> raster;
        check(device->CreateRasterizerState(&desc, &raster), "CreateRasterizerState");
        return raster;
    }

    // Both getters transfer an owned COM reference. The stack holds these
    // references across subsequent bindings until the restoration succeeds.
    Pipeline capture() const {
        Pipeline state;
        context->PSGetShader(&state.ps, nullptr, nullptr);
        context->RSGetState(&state.rs);
        return state;
    }

    void bind(const Pipeline &state) {
        context->PSSetShader(state.ps.Get(), nullptr, 0);
        ++psBinds;
        context->RSSetState(state.rs.Get());
        ++rsBinds;
        active = state;
    }

    Frame render() {
        if (!capture().same(active)) throw runtime_error("unexpected bound pipeline");
        Frame result;
        constexpr float clear[4] = {0,0,0,1};
        context->OMSetRenderTargets(1, target.GetAddressOf(), nullptr);
        context->ClearRenderTargetView(target.Get(), clear);
        // Two real triangles cover the target. Sample off the shared diagonal
        // so a wireframe visibly exposes the black clear color.
        context->Draw(3, 0);
        ++draws;
        context->DrawIndexed(3, 0, 0);
        ++indexed;
        context->OMSetRenderTargets(0, nullptr, nullptr);
        context->CopyResource(staging.Get(), back.Get());
        D3D11_MAPPED_SUBRESOURCE mapped{};
        check(context->Map(staging.Get(), 0, D3D11_MAP_READ, 0, &mapped), "Map staging");
        for (UINT y = 0; y < side; ++y) {
            const BYTE *row = static_cast<const BYTE *>(mapped.pData) + y * mapped.RowPitch;
            if (y == side / 2)
                std::memcpy(result.pixel.data(), row + (side / 2 + 4) * 4, 4);
            for (UINT x = 0; x < side; ++x) {
                const BYTE *rgba = row + 4 * x;
                if (rgba[0] || rgba[1] || rgba[2]) ++result.colored;
                for (int channel = 0; channel < 4; ++channel) {
                    result.hash ^= rgba[channel];
                    result.hash *= 1099511628211ull;
                }
            }
        }
        context->Unmap(staging.Get(), 0);
        result.present = chain->Present(0, 0);
        ++presents;
        // DXGI_STATUS_OCCLUDED is expected for a never-shown HWND. The
        // readback is from the actual back buffer before Present discards it.
        check(result.present, "Present");
        check(device->GetDeviceRemovedReason(), "GetDeviceRemovedReason");
        if (!GetProcessHandleCount(GetCurrentProcess(), &result.handles))
            throw runtime_error("GetProcessHandleCount failed");
        ++frames;
        return result;
    }

    void reply(const Frame &f) const {
        D3D11_RASTERIZER_DESC desc{};
        active.rs->GetDesc(&desc);
        std::printf("{\"pid\":%lu,\"backend\":\"dx11\",\"renderer\":\"WARP\","
                    "\"pixel\":[%u,%u,%u,%u],\"wireframe\":%s,\"depth\":%zu,"
                    "\"frames\":%llu,\"shaderId\":\"%p\",\"rasterizerId\":\"%p\","
                    "\"handles\":%lu,\"coloredPixels\":%u,\"totalPixels\":%u,"
                    "\"frameHash\":\"%016llx\",\"draw\":%llu,\"drawIndexed\":%llu,"
                    "\"present\":%llu,\"presentHR\":%lu,\"psSetShader\":%llu,"
                    "\"rsSetState\":%llu,\"deviceRemoved\":false}\n",
                    GetCurrentProcessId(), unsigned(f.pixel[0]), unsigned(f.pixel[1]),
                    unsigned(f.pixel[2]), unsigned(f.pixel[3]),
                    desc.FillMode == D3D11_FILL_WIREFRAME ? "true" : "false",
                    history.size(), frames, static_cast<void *>(active.ps.Get()),
                    static_cast<void *>(active.rs.Get()), f.handles, f.colored, side * side,
                    static_cast<unsigned long long>(f.hash), draws, indexed, presents,
                    static_cast<unsigned long>(f.present), psBinds, rsBinds);
    }

public:
    Renderer() {
        DXGI_SWAP_CHAIN_DESC desc{};
        desc.BufferDesc.Width = side;
        desc.BufferDesc.Height = side;
        desc.BufferDesc.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
        desc.SampleDesc.Count = 1;
        desc.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
        desc.BufferCount = 1;
        desc.OutputWindow = window.handle;
        desc.Windowed = TRUE;
        desc.SwapEffect = DXGI_SWAP_EFFECT_DISCARD;
        const D3D_FEATURE_LEVEL level = D3D_FEATURE_LEVEL_11_0;
        check(D3D11CreateDeviceAndSwapChain(nullptr, D3D_DRIVER_TYPE_WARP, nullptr, 0,
              &level, 1, D3D11_SDK_VERSION, &desc, &chain, &device, nullptr, &context),
              "D3D11CreateDeviceAndSwapChain WARP");
        check(chain->GetBuffer(0, IID_PPV_ARGS(&back)), "GetBuffer");
        check(device->CreateRenderTargetView(back.Get(), nullptr, &target),
              "CreateRenderTargetView");

        D3D11_TEXTURE2D_DESC copy{};
        back->GetDesc(&copy);
        copy.Usage = D3D11_USAGE_STAGING;
        copy.BindFlags = copy.MiscFlags = 0;
        copy.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        check(device->CreateTexture2D(&copy, nullptr, &staging), "CreateTexture2D staging");

        auto vs = compile(
            "float4 main(uint i : SV_VertexID) : SV_Position {"
            "return float4((i & 1) ? 1.0 : -1.0, (i & 2) ? -1.0 : 1.0, 0, 1);"
            "}", "vs_5_0");
        check(device->CreateVertexShader(vs->GetBufferPointer(), vs->GetBufferSize(),
                                         nullptr, &vertex), "CreateVertexShader");
        constexpr uint16_t tri[] = {2,1,3};
        D3D11_BUFFER_DESC ib{};
        ib.ByteWidth = sizeof tri;
        ib.Usage = D3D11_USAGE_IMMUTABLE;
        ib.BindFlags = D3D11_BIND_INDEX_BUFFER;
        D3D11_SUBRESOURCE_DATA data{};
        data.pSysMem = tri;
        check(device->CreateBuffer(&ib, &data, &indices), "CreateBuffer indices");
        context->IASetIndexBuffer(indices.Get(), DXGI_FORMAT_R16_UINT, 0);
        context->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        context->VSSetShader(vertex.Get(), nullptr, 0);
        D3D11_VIEWPORT viewport{0, 0, float(side), float(side), 0, 1};
        context->RSSetViewports(1, &viewport);
        bind({makeShader("float4 main() : SV_Target { return float4(1,0,0,1); }"),
              makeRaster(false)});
    }

    void command(const string &line) {
        if (line == "status") {
            reply(render());
            return;
        }
        Pipeline before = capture();
        if (!active.same(before)) throw runtime_error("bound objects changed");
        const bool undo = line == "undo";
        Pipeline next = before;
        if (undo) {
            if (history.empty()) throw runtime_error("no pending DX11 receipt");
            next = history.back();
        } else {
            if (history.size() >= maxDepth) throw runtime_error("DX11 journal full");
            if (line.starts_with("shader ")) next.ps = makeShader(decode(line));
            else if (line == "wire 0" || line == "wire 1") next.rs = makeRaster(line.back() == '1');
            else throw runtime_error("invalid DX11 command");
            history.push_back(before);
        }
        bind(next);
        Frame result;
        try {
            result = render();
        } catch (...) {
            bind(before);
            if (!undo) history.pop_back();
            throw;
        }
        if (undo) history.pop_back();
        reply(result);
    }

    // Run even if the private pipe breaks with effects outstanding. Release
    // observers before the device and check its final external ref count.
    bool close() {
        while (!history.empty()) {
            bind(history.back());
            history.pop_back();
        }
        bool clean = capture().same(active) && SUCCEEDED(device->GetDeviceRemovedReason());
        context->ClearState();
        active = {};
        target.Reset();
        indices.Reset();
        vertex.Reset();
        back.Reset();
        staging.Reset();
        context->Flush();
        chain.Reset();
        context.Reset();
        const ULONG refs = device.Reset();
        if (refs) std::fprintf(stderr, "DX11 device retained %lu references\n", refs);
        return clean && refs == 0;
    }
};

bool serve(Renderer &renderer) {
    string line;
    bool rejected = false;
    for (;;) {
        int c = std::getchar();
        if (c == EOF) return line.empty() && !rejected && !std::ferror(stdin);
        if (c != '\n') {
            if (!c || line.size() >= maxSource * 2 + 8) rejected = true;
            else line.push_back(static_cast<char>(c));
            continue;
        }
        if (!line.empty() && line.back() == '\r') line.pop_back();
        try {
            if (rejected) throw runtime_error("invalid or overlong DX11 command");
            renderer.command(line);
        } catch (const std::exception &e) {
            report(e.what());
        }
        if (std::fflush(stdout) || std::ferror(stdout)) return false;
        line.clear();
        rejected = false;
    }
}
} // namespace

#ifdef DX11_EXTENSION
extern "C" __declspec(dllexport) int run(int argc, char **, int *) {
    if (argc || GetFileType(GetStdHandle(STD_INPUT_HANDLE)) != FILE_TYPE_PIPE ||
        GetFileType(GetStdHandle(STD_OUTPUT_HANDLE)) != FILE_TYPE_PIPE) return 2;
#else
int main(int argc, char **) {
    if (argc != 1) return 2;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
#endif
    try {
        Renderer renderer;
        bool ok = serve(renderer);
        return renderer.close() && ok ? 0 : 1;
    } catch (const std::exception &e) {
        report(e.what());
        std::fprintf(stderr, "DX11 startup: %s\n", e.what());
        return 1;
    } catch (...) {
        return 1;
    }
}
