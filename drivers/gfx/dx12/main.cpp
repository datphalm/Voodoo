// Private stdio protocol for a single process-owned WARP renderer.
#include "renderer.hpp"
#include <d3d12shader.h>

#include <cstdio>
#include <fcntl.h>
#include <io.h>
#include <stdexcept>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace {
using Microsoft::WRL::ComPtr;
using std::runtime_error;
using std::string;
using std::string_view;

constexpr size_t maxSource = 16 * 1024;
constexpr size_t maxDepth = 4096;
constexpr string_view shaderPrefix = "shader ";

void check(HRESULT hr, const char *operation) {
    if (FAILED(hr)) {
        char detail[160];
        std::snprintf(detail, sizeof detail, "%s failed (HRESULT 0x%08lx)",
                      operation, static_cast<unsigned long>(hr));
        throw runtime_error(detail);
    }
}

// A diagnostic may contain quotes, newlines and non-UTF-8 code-page bytes.
void report(const char *message) {
    std::fputs("{\"error\":\"", stdout);
    for (size_t i = 0; i < 1024 && message[i]; ++i) {
        const unsigned char c = message[i];
        if (c == '"' || c == '\\') std::putchar('\\');
        if (c < 32 || c >= 127) std::printf("\\u%04x", unsigned(c));
        else std::putchar(c);
    }
    std::puts("\"}");
}

int nibble(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    throw runtime_error("invalid shader hex");
}

string decode(string_view hex) {
    if (hex.empty() || hex.size() % 2 || hex.size() > 2 * maxSource)
        throw runtime_error("expected 1 to 16384 hex-encoded HLSL bytes");
    string result(hex.size() / 2, '\0');
    for (size_t i = 0; i < result.size(); ++i) {
        const char c = static_cast<char>((nibble(hex[2 * i]) << 4) | nibble(hex[2 * i + 1]));
        if (!c || c == '\\' || c == '#') throw runtime_error("expected self-contained HLSL");
        result[i] = c;
    }
    if (!MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, result.data(),
                             static_cast<int>(result.size()), nullptr, 0))
        throw runtime_error("HLSL must be UTF-8");
    return result;
}

ComPtr<ID3DBlob> compilePixel(string_view source) {
    ComPtr<ID3DBlob> code, diagnostics;
    // No include handler or filesystem lookup.
    const HRESULT hr = D3DCompile(source.data(), source.size(), nullptr, nullptr,
                                  nullptr, "main", "ps_5_0", D3DCOMPILE_ENABLE_STRICTNESS,
                                  0, &code, &diagnostics);
    if (FAILED(hr) && diagnostics) {
        // Retain the compiler code and location without echoing local paths,
        // source identifiers or arbitrary lines of the input shader.
        const string_view text(static_cast<const char *>(diagnostics->GetBufferPointer()),
                               diagnostics->GetBufferSize());
        const auto pos = text.find("error X");
        if (pos != string_view::npos) {
            const auto codeEnd = text.find_first_not_of("0123456789", pos + 7);
            string message = "D3DCompile: ";
            const auto start = text.rfind('(', pos);
            if (start != string_view::npos && text.find_first_not_of("0123456789(),-: ", start) == pos)
                message += text.substr(start, pos - start);
            message += text.substr(pos, codeEnd - pos);
            throw runtime_error(message);
        }
    }
    check(hr, "D3DCompile");
    // The root signature has no descriptor tables. Reject resource access
    // before a shader can be submitted, even with the debug layer disabled.
    ComPtr<ID3D12ShaderReflection> reflection;
    check(D3DReflect(code->GetBufferPointer(), code->GetBufferSize(),
                     IID_PPV_ARGS(reflection.GetAddressOf())), "D3DReflect");
    D3D12_SHADER_DESC desc{};
    check(reflection->GetDesc(&desc), "ID3D12ShaderReflection::GetDesc");
    if (desc.BoundResources) throw runtime_error("DX12 fixture has no shader resource bindings");
    return code;
}

struct Pipeline {
    ComPtr<ID3DBlob> shader;
    ComPtr<ID3D12PipelineState> pso;
    bool wire;
};

class Fixture {
    Renderer renderer;
    // The last entry is active. Keep all original COM objects alive through
    // the successful readback of their successors, including during undo.
    std::vector<Pipeline> stack;
    unsigned long long creates = 0, destroys = 0;
    bool canDraw = true;

    void push(ComPtr<ID3DBlob> shader, bool wire) {
        ComPtr<ID3D12PipelineState> pso;
        check(renderer.createPSO(shader.Get(), wire, pso.GetAddressOf()),
              "CreateGraphicsPipelineState");
        stack.push_back({std::move(shader), std::move(pso), wire});
        ++creates;
    }

    void pop() {
        stack.pop_back();
        ++destroys;
    }

    void reply(const unsigned char pixel[4], DWORD handles) const {
        const Pipeline &active = stack.back();
        std::printf("{\"pid\":%lu,\"backend\":\"dx12\",\"renderer\":\"WARP\","
                    "\"pixel\":[%u,%u,%u,%u],\"wireframe\":%s,\"depth\":%zu,"
                    "\"frames\":%llu,\"draw\":%llu,\"shaderId\":\"%p\",\"pipelineId\":\"%p\","
                    "\"handles\":%lu,\"coloredPixels\":%u,\"totalPixels\":%u,"
                    "\"frameHash\":\"%016llx\",\"completedFence\":%llu,"
                    "\"pipelineCreates\":%llu,\"pipelineDestroys\":%llu,"
                    "\"livePipelines\":%zu,\"deviceRemoved\":false}\n",
                    GetCurrentProcessId(), unsigned(pixel[0]), unsigned(pixel[1]),
                    unsigned(pixel[2]), unsigned(pixel[3]), active.wire ? "true" : "false",
                    stack.size() - 1, renderer.drawCount(), renderer.drawCount(),
                    static_cast<void *>(active.shader.Get()),
                    static_cast<void *>(active.pso.Get()), handles, renderer.coloredPixels(),
                    renderer.totalPixels(), static_cast<unsigned long long>(renderer.frameHash()),
                    static_cast<unsigned long long>(renderer.completedFence()),
                    creates, destroys, stack.size());
    }

public:
    Fixture() {
        check(renderer.init(), "DX12 WARP initialization");
        push(compilePixel("float4 main() : SV_Target { return float4(1,0,0,1); }"), false);
    }

    bool healthy() const { return canDraw; }

    void command(string_view line) {
        const bool undo = line == "undo";
        const bool change = !undo && line != "status";
        if (undo && stack.size() == 1) throw runtime_error("no pending DX12 receipt");
        if (change) {
            if (stack.size() > maxDepth) throw runtime_error("DX12 journal full");
            const Pipeline &active = stack.back();
            if (line.substr(0, shaderPrefix.size()) == shaderPrefix) {
                push(compilePixel(decode(line.substr(shaderPrefix.size()))), active.wire);
            } else if (line == "wire 0" || line == "wire 1") {
                push(active.shader, line.back() == '1');
            } else {
                throw runtime_error("invalid DX12 command");
            }
        }

        // Draw the retained PSO directly on undo. The synchronous readback
        // fences every submission before we release the displaced PSO.
        const Pipeline &next = stack[stack.size() - (undo ? 2 : 1)];
        unsigned char pixel[4]{};
        DWORD handles = 0;
        try {
            check(renderer.draw(next.pso.Get(), pixel), "DX12 draw/readback");
            if (!GetProcessHandleCount(GetCurrentProcess(), &handles))
                throw runtime_error("GetProcessHandleCount failed");
        } catch (...) {
            // A submission may have failed after ExecuteCommandLists.
            const HRESULT drain = renderer.waitIdle();
            canDraw = SUCCEEDED(drain);
            check(drain, "DX12 drain after failed draw");
            if (change) pop();
            throw;
        }
        if (undo) pop();
        reply(pixel, handles);
    }

    bool close() {
        // EOF or a broken pipe may leave unclaimed receipts. Restore the
        // original pipeline once, then release the entire stack in order.
        unsigned char pixel[4]{};
        const HRESULT restored = canDraw && stack.size() > 1
            ? renderer.draw(stack.front().pso.Get(), pixel) : S_OK;
        const HRESULT drain = renderer.waitIdle();
        while (!stack.empty()) pop();
        const HRESULT closed = renderer.shutdown();
        check(restored, "DX12 restore at close");
        check(drain, "DX12 drain at close");
        check(closed, "DX12 shutdown");
        return creates == destroys;
    }
};

bool serve(Fixture &fixture) {
    string line;
    bool rejected = false;
    for (;;) {
        const int ch = std::getchar();
        if (ch == EOF) return line.empty() && !rejected && !std::ferror(stdin);
        if (ch != '\n') {
            if (!ch || line.size() >= shaderPrefix.size() + 2 * maxSource + 1) rejected = true;
            else line.push_back(static_cast<char>(ch));
            continue;
        }
        if (!line.empty() && line.back() == '\r') line.pop_back();
        try {
            if (rejected) throw runtime_error("invalid or overlong DX12 command");
            fixture.command(line);
        } catch (const std::exception &e) {
            report(e.what());
        }
        if (std::fflush(stdout) || std::ferror(stdout) || !fixture.healthy()) return false;
        line.clear();
        rejected = false;
    }
}
} // namespace

int main(int argc, char **) {
    if (argc != 1 || _setmode(_fileno(stdin), _O_BINARY) == -1) return 2;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
    try {
        Fixture fixture;
        const bool ok = serve(fixture);
        return fixture.close() && ok ? 0 : 1;
    } catch (const std::exception &e) {
        report(e.what());
        std::fprintf(stderr, "DX12 fixture: %s\n", e.what());
        return 1;
    }
}
