// Single-owner WGL fixture. All mutations run on the context thread.
// Neither window handles nor program IDs are accepted from the command pipe.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <GL/gl.h>
#include <GL/glext.h>
#include <GL/wglext.h>
#include <array>
#include <bit>
#include <cstdint>
#include <cstdio>
#include <fcntl.h>
#include <io.h>
#include <iostream>
#include <memory>
#include <sstream>
#include <stdexcept>
#include <string>
#include <string_view>
#include <vector>

namespace {
using Error = std::runtime_error;
constexpr int side = 64;
constexpr size_t maxSource = 128 * 1024;
constexpr size_t maxDepth = 4096;

std::string quote(std::string_view text) {
    std::string out = "\"";
    for (unsigned char ch : text) {
        if (ch == '"' || ch == '\\') out += '\\';
        out += (ch < 32 || ch > 126) ? ' ' : static_cast<char>(ch);
    }
    return out + '"';
}

void winCheck(bool ok, const char *what) {
    if (!ok) {
        DWORD code = GetLastError();
        throw Error(std::string(what) + " failed (Win32 " + std::to_string(code) + ")");
    }
}

void glCheck(const char *what) {
    GLenum code = glGetError();
    if (code != GL_NO_ERROR) {
        while (glGetError() != GL_NO_ERROR) {}
        std::ostringstream msg;
        msg << what << " failed (OpenGL 0x" << std::hex << code << ")";
        throw Error(msg.str());
    }
}

std::string info(GLenum property) {
    auto value = glGetString(property);
    if (!value) throw Error("glGetString failed for " + std::to_string(property));
    return reinterpret_cast<const char *>(value);
}

// Some Windows ICDs return sentinel addresses for unsupported functions.
template <class F> F proc(const char *name, bool required = true) {
    PROC p = wglGetProcAddress(name);
    auto address = std::bit_cast<intptr_t>(p);
    if (address == -1 || (address >= 0 && address <= 3)) {
        if (!required) return nullptr;
        throw Error(std::string("wglGetProcAddress unavailable: ") + name);
    }
    return std::bit_cast<F>(p);
}

class Context {
    HINSTANCE module = GetModuleHandleW(nullptr);
    HWND window = nullptr;
    HDC dc = nullptr;
    HGLRC current = nullptr;
    ATOM klass = 0;
    static constexpr const wchar_t *name = L"VoodooOffscreenGL";
public:
    void open() {
        WNDCLASSW wc{};
        wc.style = CS_OWNDC;
        wc.lpfnWndProc = DefWindowProcW;
        wc.hInstance = module;
        wc.lpszClassName = name;
        klass = RegisterClassW(&wc);
        winCheck(klass, "RegisterClassW");
        window = CreateWindowExW(0, name, L"", WS_POPUP, 0, 0, side, side,
                                 nullptr, nullptr, module, nullptr);
        winCheck(window, "CreateWindowExW");
        dc = GetDC(window);
        winCheck(dc, "GetDC");
        PIXELFORMATDESCRIPTOR fmt{};
        fmt.nSize = sizeof(fmt);
        fmt.nVersion = 1;
        fmt.dwFlags = PFD_DRAW_TO_WINDOW | PFD_SUPPORT_OPENGL | PFD_DOUBLEBUFFER;
        fmt.iPixelType = PFD_TYPE_RGBA;
        fmt.cColorBits = 32;
        fmt.cAlphaBits = 8;
        int format = ChoosePixelFormat(dc, &fmt);
        winCheck(format, "ChoosePixelFormat");
        winCheck(SetPixelFormat(dc, format, &fmt), "SetPixelFormat");
        current = wglCreateContext(dc);
        winCheck(current, "wglCreateContext");
        winCheck(wglMakeCurrent(dc, current), "wglMakeCurrent");
        auto create = proc<PFNWGLCREATECONTEXTATTRIBSARBPROC>(
            "wglCreateContextAttribsARB", false);
        if (create) {
            const int attrs[] = {
                WGL_CONTEXT_MAJOR_VERSION_ARB, 3, WGL_CONTEXT_MINOR_VERSION_ARB, 3,
                WGL_CONTEXT_PROFILE_MASK_ARB, WGL_CONTEXT_CORE_PROFILE_BIT_ARB, 0};
            HGLRC core = create(dc, nullptr, attrs);
            if (core) {
                if (!wglMakeCurrent(dc, core)) {
                    DWORD code = GetLastError();
                    wglDeleteContext(core);
                    throw Error("wglMakeCurrent(core) failed (Win32 " + std::to_string(code) + ")");
                }
                HGLRC bootstrap = current;
                current = core;
                winCheck(wglDeleteContext(bootstrap), "wglDeleteContext(bootstrap)");
            }
        }
        std::string version = info(GL_VERSION);
        int major = 0, minor = 0;
        if (std::sscanf(version.c_str(), "%d.%d", &major, &minor) != 2 ||
            major < 3 || (major == 3 && minor < 3)) {
            throw Error("WGL requires OpenGL 3.3, got " + version + " (" +
                        info(GL_RENDERER) + ", " + info(GL_VENDOR) + ")");
        }
    }

    ~Context() {
        if (current) {
            wglMakeCurrent(nullptr, nullptr);
            wglDeleteContext(current);
        }
        if (dc) ReleaseDC(window, dc);
        if (window) DestroyWindow(window);
        if (klass) UnregisterClassW(name, module);
    }
};

struct GL {
#define GL_PROC(type, name) PFNGL##type##PROC name = proc<PFNGL##type##PROC>("gl" #name)
    GL_PROC(CREATESHADER, CreateShader);
    GL_PROC(SHADERSOURCE, ShaderSource);
    GL_PROC(COMPILESHADER, CompileShader);
    GL_PROC(GETSHADERIV, GetShaderiv);
    GL_PROC(GETSHADERINFOLOG, GetShaderInfoLog);
    GL_PROC(DELETESHADER, DeleteShader);
    GL_PROC(ISSHADER, IsShader);
    GL_PROC(CREATEPROGRAM, CreateProgram);
    GL_PROC(ATTACHSHADER, AttachShader);
    GL_PROC(DETACHSHADER, DetachShader);
    GL_PROC(LINKPROGRAM, LinkProgram);
    GL_PROC(GETPROGRAMIV, GetProgramiv);
    GL_PROC(GETPROGRAMINFOLOG, GetProgramInfoLog);
    GL_PROC(DELETEPROGRAM, DeleteProgram);
    GL_PROC(ISPROGRAM, IsProgram);
    GL_PROC(USEPROGRAM, UseProgram);
    GL_PROC(GENFRAMEBUFFERS, GenFramebuffers);
    GL_PROC(BINDFRAMEBUFFER, BindFramebuffer);
    GL_PROC(FRAMEBUFFERTEXTURE2D, FramebufferTexture2D);
    GL_PROC(CHECKFRAMEBUFFERSTATUS, CheckFramebufferStatus);
    GL_PROC(DELETEFRAMEBUFFERS, DeleteFramebuffers);
    GL_PROC(ISFRAMEBUFFER, IsFramebuffer);
    GL_PROC(GENVERTEXARRAYS, GenVertexArrays);
    GL_PROC(BINDVERTEXARRAY, BindVertexArray);
    GL_PROC(DELETEVERTEXARRAYS, DeleteVertexArrays);
    GL_PROC(ISVERTEXARRAY, IsVertexArray);
#undef GL_PROC
    // Hardware drivers may keep worker handles open. Check the API's actual
    // object lifetimes independently of process handle counts.
    bool retained = false;
    unsigned long long releasedPrograms = 0;
    unsigned long long releasedShaders = 0;
};

struct Shader {
    GL &gl;
    GLuint id;
    Shader(GL &api, GLenum stage) : gl(api), id(gl.CreateShader(stage)) {
        if (!id) throw Error("glCreateShader returned 0");
    }
    Shader(const Shader &) = delete;
    ~Shader() { release(); }
    void release() {
        if (!id) return;
        gl.DeleteShader(id);
        if (gl.IsShader(id)) gl.retained = true;
        else ++gl.releasedShaders;
        id = 0;
    }
    void build(const std::string &source) {
        auto text = source.c_str();
        gl.ShaderSource(id, 1, &text, nullptr);
        gl.CompileShader(id);
        GLint ok = 0;
        gl.GetShaderiv(id, GL_COMPILE_STATUS, &ok);
        if (!ok) {
            char log[2048]{};
            gl.GetShaderInfoLog(id, sizeof(log), nullptr, log);
            throw Error(std::string("GLSL compile failed: ") + log);
        }
    }
};

struct Program {
    GL &gl;
    GLuint id;
    explicit Program(GL &api) : gl(api), id(gl.CreateProgram()) {
        if (!id) throw Error("glCreateProgram returned 0");
    }
    Program(const Program &) = delete;
    ~Program() {
        gl.DeleteProgram(id);
        if (gl.IsProgram(id)) gl.retained = true;
        else ++gl.releasedPrograms;
    }
    void link(const Shader &vs, const Shader &fs) {
        gl.AttachShader(id, vs.id);
        gl.AttachShader(id, fs.id);
        gl.LinkProgram(id);
        gl.DetachShader(id, fs.id);
        gl.DetachShader(id, vs.id);
        GLint ok = 0;
        gl.GetProgramiv(id, GL_LINK_STATUS, &ok);
        if (!ok) {
            char log[2048]{};
            gl.GetProgramInfoLog(id, sizeof(log), nullptr, log);
            throw Error(std::string("GLSL link failed: ") + log);
        }
    }
};

std::string decode(std::string_view hex) {
    if (hex.empty() || hex.size() > maxSource * 2 || hex.size() % 2)
        throw Error("expected 1..131072 hex-encoded shader bytes");
    auto digit = [](char c) {
        if (c >= '0' && c <= '9') return c - '0';
        if (c >= 'a' && c <= 'f') return c - 'a' + 10;
        if (c >= 'A' && c <= 'F') return c - 'A' + 10;
        throw Error("bad shader hex digit");
    };
    std::string source;
    source.reserve(hex.size() / 2);
    for (size_t i = 0; i < hex.size(); i += 2) {
        char value = static_cast<char>(digit(hex[i]) * 16 + digit(hex[i + 1]));
        if (!value) throw Error("embedded NUL in shader");
        source += value;
    }
    if (!MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, source.data(),
                             static_cast<int>(source.size()), nullptr, 0))
        throw Error("invalid UTF-8 shader");
    return source;
}

struct State {
    std::shared_ptr<Program> program;
    bool wire = false;
};

class Renderer {
    GL gl;
    GLuint vao = 0, target = 0, texture = 0;
    Shader vertex{gl, GL_VERTEX_SHADER};
    std::string version = info(GL_VERSION);
    std::string renderer = info(GL_RENDERER);
    std::string language = info(GL_SHADING_LANGUAGE_VERSION);
    unsigned long long frames = 0;
    // Each entry owns the previous program even when several wireframe
    // toggles reference it. Undo never recompiles an approximation.
    std::vector<State> history;
    State active;

    std::shared_ptr<Program> compile(const std::string &source) {
        Shader fragment(gl, GL_FRAGMENT_SHADER);
        fragment.build(source);
        auto result = std::make_shared<Program>(gl);
        result->link(vertex, fragment);
        glCheck("link program");
        return result;
    }

    void verify(const State &s) {
        GLint id = 0;
        GLint modes[2]{};
        glGetIntegerv(GL_CURRENT_PROGRAM, &id);
        glGetIntegerv(GL_POLYGON_MODE, modes);
        glCheck("inspect pipeline");
        if (GLuint(id) != s.program->id || modes[0] != (s.wire ? GL_LINE : GL_FILL) ||
            modes[0] != modes[1])
            throw Error("OpenGL pipeline changed unexpectedly");
    }

    void bind(const State &s) {
        gl.UseProgram(s.program->id);
        glPolygonMode(GL_FRONT_AND_BACK, s.wire ? GL_LINE : GL_FILL);
        verify(s);
    }

    std::string render(const State &s, size_t depth) {
        bind(s);
        glClearColor(0, 0, 0, 1);
        glClear(GL_COLOR_BUFFER_BIT);
        glDrawArrays(GL_TRIANGLES, 0, 6);
        std::array<std::array<GLubyte, 4>, side * side> pixels;
        glReadPixels(0, 0, side, side, GL_RGBA, GL_UNSIGNED_BYTE, pixels.data());
        glCheck("draw/readback");
        DWORD handles;
        winCheck(GetProcessHandleCount(GetCurrentProcess(), &handles), "GetProcessHandleCount");
        // Sample away from the diagonal shared by the two triangles.
        auto sample = pixels[(side / 2 - 3) * side + side / 2];
        size_t colored = 0;
        bool uniform = true;
        unsigned long long frameHash = 14695981039346656037ull;
        for (const auto &p : pixels) {
            for (auto channel : p) frameHash = (frameHash ^ channel) * 1099511628211ull;
            if (p[0] || p[1] || p[2]) ++colored;
            if (p != sample) uniform = false;
        }
        std::ostringstream out;
        out << "{\"pid\":" << GetCurrentProcessId()
            << ",\"pixel\":[" << +sample[0] << "," << +sample[1] << ","
            << +sample[2] << "," << +sample[3] << "]"
            << ",\"wireframe\":" << (s.wire ? "true" : "false")
            << ",\"depth\":" << depth << ",\"frames\":" << ++frames
            << ",\"shaderId\":\"" << s.program->id << "\""
            << ",\"handles\":" << handles << ",\"coloredPixels\":" << colored
            << ",\"totalPixels\":" << pixels.size() << ",\"uniform\":" << (uniform ? "true" : "false")
            << ",\"frameHash\":\"" << frameHash << "\""
            << ",\"releasedPrograms\":" << gl.releasedPrograms
            << ",\"releasedShaders\":" << gl.releasedShaders
            << ",\"version\":" << quote(version)
            << ",\"glsl\":" << quote(language) << ",\"renderer\":" << quote(renderer)
            << ",\"framebuffer\":" << target << "}";
        return out.str();
    }

public:
    void init() {
        gl.GenVertexArrays(1, &vao);
        gl.BindVertexArray(vao);
        glGenTextures(1, &texture);
        glBindTexture(GL_TEXTURE_2D, texture);
        glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
        glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
        glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, side, side, 0, GL_RGBA, GL_UNSIGNED_BYTE, nullptr);
        gl.GenFramebuffers(1, &target);
        gl.BindFramebuffer(GL_FRAMEBUFFER, target);
        gl.FramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, texture, 0);
        auto status = gl.CheckFramebufferStatus(GL_FRAMEBUFFER);
        if (status != GL_FRAMEBUFFER_COMPLETE)
            throw Error("offscreen framebuffer incomplete: " + std::to_string(status));
        glBindTexture(GL_TEXTURE_2D, 0);
        glDrawBuffer(GL_COLOR_ATTACHMENT0);
        glReadBuffer(GL_COLOR_ATTACHMENT0);
        glViewport(0, 0, side, side);
        glDisable(GL_DITHER);
        glDisable(GL_MULTISAMPLE);
        glDisable(GL_FRAMEBUFFER_SRGB);
        glCheck("create offscreen framebuffer");
        vertex.build(R"(#version 330 core
            const vec2 xy[6] = vec2[6](
                vec2(-1,-1), vec2(1,-1), vec2(1,1),
                vec2(-1,-1), vec2(1,1), vec2(-1,1));
            void main() { gl_Position = vec4(xy[gl_VertexID],0,1); }
        )");
        active.program = compile("#version 330 core\nout vec4 color;\n"
                                 "void main(){color=vec4(1,0,0,1);}");
        bind(active);
    }

    std::string execute(std::string_view line) {
        verify(active);
        if (line == "status") return render(active, history.size());
        if (line == "undo") {
            if (history.empty()) throw Error("no pipeline to restore");
            std::string result;
            try { result = render(history.back(), history.size() - 1); }
            catch (...) { bind(active); throw; }
            active = std::move(history.back());
            history.pop_back();
            return result;
        }
        if (history.size() == maxDepth) throw Error("pipeline journal full");
        State next = active;
        if (line == "wire 0" || line == "wire 1") next.wire = line.back() == '1';
        else if (line.starts_with("shader ")) next.program = compile(decode(line.substr(7)));
        else throw Error("unknown GL fixture command");

        history.push_back(active);
        try {
            auto result = render(next, history.size());
            active = std::move(next);
            return result;
        } catch (...) {
            history.pop_back();
            bind(active);
            throw;
        }
    }

    void finish() {
        while (!history.empty()) {
            verify(active);
            bind(history.back());
            active = std::move(history.back());
            history.pop_back();
        }
        verify(active);
        release();
        glCheck("release GL resources");
        if (gl.retained) throw Error("OpenGL object survived deletion");
    }

    ~Renderer() { release(); }
private:
    void release() {
        gl.UseProgram(0);
        history.clear();
        active.program.reset();
        vertex.release();
        gl.BindFramebuffer(GL_FRAMEBUFFER, 0);
        if (target) {
            gl.DeleteFramebuffers(1, &target);
            if (gl.IsFramebuffer(target)) gl.retained = true;
            target = 0;
        }
        if (texture) {
            glDeleteTextures(1, &texture);
            if (glIsTexture(texture)) gl.retained = true;
            texture = 0;
        }
        gl.BindVertexArray(0);
        if (vao) {
            gl.DeleteVertexArrays(1, &vao);
            if (gl.IsVertexArray(vao)) gl.retained = true;
            vao = 0;
        }
    }
};

void report(const std::string &message) {
    std::cout << "{\"error\":" << quote(message) << "}" << std::endl;
}
} // namespace

int main(int argc, char **) {
    if (argc != 1 || _setmode(_fileno(stdin), _O_BINARY) == -1 ||
        _setmode(_fileno(stdout), _O_BINARY) == -1) return 1;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
    Context context;
    std::unique_ptr<Renderer> app;
    std::string setupError;
    try {
        context.open();
        app = std::make_unique<Renderer>();
        app->init();
    } catch (const std::exception &e) {
        app.reset();
        setupError = e.what();
    }

    std::string line;
    while (std::getline(std::cin, line)) {
        if (std::cin.eof()) return 1; // Partial command.
        if (!line.empty() && line.back() == '\r') line.pop_back();
        try {
            if (app) std::cout << app->execute(line) << std::endl;
            else report(setupError);
        } catch (const std::exception &e) { report(e.what()); }
        if (!std::cout) break;
    }
    try {
        if (app) app->finish();
    } catch (const std::exception &e) {
        std::cerr << e.what() << std::endl;
        return 1;
    }
    return std::cin.bad() || !std::cout;
}
