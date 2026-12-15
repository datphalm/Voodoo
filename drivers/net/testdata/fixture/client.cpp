// One cooperative TLS connection per disposable child. The bridge supplies
// only the ephemeral port, exact leaf digest and fixture-generated frames.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <winsock2.h>
#include <windows.h>
#include <fcntl.h>
#include <io.h>
#include <algorithm>
#include <charconv>
#include <cctype>
#include <iostream>
#include <memory>
#include <sstream>
#include <stdexcept>
#include <string>
#include <string_view>
#include "tls.hpp"

namespace {
using std::string;
using std::string_view;
using Error = std::runtime_error;
constexpr size_t maxWire = 16384;
constexpr string_view digits = "0123456789abcdef";

string hex(string_view data) {
    string out;
    out.reserve(2 * data.size());
    for (unsigned char ch : data) {
        out += digits[ch >> 4];
        out += digits[ch & 15];
    }
    return out;
}

string unhex(string_view text) {
    if (text.empty() || text.size() > maxWire * 2 || text.size() % 2)
        throw Error("invalid frame size");
    string out;
    out.reserve(text.size() / 2);
    for (size_t i = 0; i < text.size(); i += 2) {
        auto a = digits.find(text[i]), b = digits.find(text[i + 1]);
        if (a == string_view::npos || b == string_view::npos) throw Error("invalid hex");
        out += static_cast<char>(a * 16 + b);
    }
    return out;
}

string quote(string_view message) {
    string out = "\"";
    for (unsigned char ch : message) {
        if (ch == '\\' || ch == '"') out += '\\';
        out += (ch >= 32 && ch < 127) ? char(ch) : '?';
    }
    return out + '"';
}

// A TLS read can end in the middle of a header, mask or fragment. Delimit
// exactly one data message. The loopback server negotiates no extensions.
size_t websocket_size(string_view bytes, bool masked) {
    size_t offset = 0, payload = 0;
    for (unsigned i = 0; i < 64; ++i) {
        if (bytes.size() - offset < 2) return 0;
        const auto first = static_cast<unsigned char>(bytes[offset++]);
        const auto second = static_cast<unsigned char>(bytes[offset++]);
        const auto opcode = first & 0x7f;
        if ((i ? opcode != 0 : opcode != 1 && opcode != 2) || ((second & 128) != 0) != masked)
            throw Error("unexpected WebSocket frame");
        size_t size = second & 0x7f;
        if (size == 127) throw Error("oversized WebSocket frame");
        if (size == 126) {
            if (bytes.size() - offset < 2) return 0;
            size = (static_cast<unsigned char>(bytes[offset]) << 8) |
                static_cast<unsigned char>(bytes[offset + 1]);
            if (size < 126) throw Error("noncanonical WebSocket length");
            offset += 2;
        }
        payload += size;
        if (payload > 8192) throw Error("oversized WebSocket message");
        offset += size + (masked ? 4 : 0);
        if (offset > bytes.size()) return 0;
        if (first & 128) return offset;
    }
    throw Error("too many WebSocket fragments");
}

// The echo endpoint accepts chunked uploads and replies with Content-Length.
size_t response_size(const string &bytes, bool websocket, bool upgrade) {
    if (websocket && !upgrade) return websocket_size(bytes, false);
    const auto end = bytes.find("\r\n\r\n");
    if (end == string::npos) return 0;
    if (upgrade) return end + 4;
    string headers = bytes.substr(0, end + 2);
    std::transform(headers.begin(), headers.end(), headers.begin(),
                   [](unsigned char c) { return char(std::tolower(c)); });
    constexpr string_view name = "\r\ncontent-length: ";
    auto pos = headers.find(name);
    if (pos == string::npos) throw Error("missing Content-Length");
    pos += name.size();
    size_t length = 0;
    const char *last = headers.data() + headers.find("\r\n", pos);
    auto parsed = std::from_chars(headers.data() + pos, last, length);
    if (parsed.ec != std::errc{} || parsed.ptr != last || length > 8192)
        throw Error("invalid Content-Length");
    return end + 4 + length;
}

class Client {
    Operations counts;
    std::unique_ptr<Transport> stream;
    unsigned short port = 0;
    bool ws = false, upgraded = false;
    string pending;

    string status() const {
        DWORD handles;
        if (!GetProcessHandleCount(GetCurrentProcess(), &handles)) throw Error("handle count failed");
        std::ostringstream out;
        out << "{\"pid\":" << GetCurrentProcessId() << ",\"handles\":" << handles
            << ",\"thumbprint\":" << quote(stream->thumbprint)
            << ",\"tlsVersion\":" << quote(stream->tlsVersion)
            << ",\"reads\":" << counts.reads << ",\"writes\":" << counts.writes;
        return out.str();
    }

    string exchange(const string &frame, bool upgrade) {
        stream->sent.clear();
        stream->received.clear();
        stream->send(frame);
        string bytes;
        for (;;) {
            auto chunk = stream->receive();
            if (chunk.empty() || chunk.size() > maxWire - bytes.size())
                throw Error("truncated or oversized response");
            bytes += chunk;
            const size_t needed = response_size(bytes, ws, upgrade);
            if (needed > maxWire || (needed && bytes.size() > needed))
                throw Error("invalid response boundary");
            if (needed && bytes.size() == needed) break;
        }
        if (stream->sent != frame || stream->received != bytes)
            throw Error("TLS API observations differ from the fixture exchange");
        string result = status() + ",\"sent\":\"" + hex(stream->sent) +
            "\",\"received\":\"" + hex(stream->received) + "\"}";
        stream->sent.clear();
        stream->received.clear();
        return result;
    }

    void check_frame(const string &body) const {
        if (ws) {
            if (!upgraded || body.empty() || websocket_size(body, true) != body.size())
                throw Error("expected one complete masked WebSocket message");
        } else if (!body.starts_with("POST /echo HTTP/1.1\r\n")) {
            throw Error("expected local echo request");
        }
    }

public:
    string command(const string &line) {
        if (line.starts_with("open ") && !stream) {
            std::istringstream input(line.substr(5));
            string pin, protocol, extra;
            unsigned int p;
            if (!(input >> p >> pin >> protocol) || input >> extra || p == 0 || p > 65535 ||
                pin.size() != 64 || pin.find_first_not_of(digits) != string::npos ||
                (protocol != "http" && protocol != "ws")) throw Error("invalid fixture endpoint");
            port = static_cast<unsigned short>(p);
            ws = protocol == "ws";
            try {
                auto verified = connect_tls(port, pin, counts);
                if (!verified || verified->thumbprint != pin) throw Error("unverified TLS transport");
                stream = std::move(verified);
            } catch (const PinMismatch &failure) {
                return "{\"pid\":" + std::to_string(GetCurrentProcessId()) +
                    ",\"rejected\":true,\"reason\":" + quote(failure.what()) +
                    ",\"observed\":" + quote(failure.observed) +
                    ",\"writes\":" + std::to_string(counts.writes) + "}";
            }
            return status() + '}';
        }
        if (!stream) throw Error("verified TLS connection required");
        if (line == "status") return status() + '}';
        if (line.starts_with("upgrade ") && ws && !upgraded) {
            string key = line.substr(8);
            if (key.size() != 24 || key.find_first_not_of(
                "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=") != string::npos)
                throw Error("invalid WebSocket nonce");
            string result = exchange("GET /ws HTTP/1.1\r\nHost: 127.0.0.1:" + std::to_string(port) +
                "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\n"
                "Sec-WebSocket-Key: " + key + "\r\n\r\n", true);
            upgraded = true;
            return result;
        }
        if (line == "cancel") {
            pending.clear();
            return status() + '}';
        }
        // Pause the fixture's own outgoing message at its application boundary
        // while the authenticated bridge parses and applies the current rules.
        if (line.starts_with("prepare ") && pending.empty()) {
            string original = unhex(string_view(line).substr(8));
            check_frame(original);
            pending = std::move(original);
            return status() + ",\"original\":\"" + hex(pending) + "\"}";
        }
        if (line.starts_with("commit ") && !pending.empty()) {
            string replacement = unhex(string_view(line).substr(7));
            check_frame(replacement);
            pending.clear();
            return exchange(replacement, false);
        }
        throw Error("invalid fixture command");
    }
};

bool serve() {
    Client c;
    string line;
    bool invalid = false;
    for (int ch; (ch = std::cin.get()) != EOF;) {
        if (ch != '\n') {
            if (!ch || ch == '\r' || line.size() >= 2 * maxWire + 32) invalid = true;
            else line += char(ch);
            continue;
        }
        try {
            if (invalid) throw Error("invalid command framing");
            std::cout << c.command(line) << std::endl;
        } catch (const std::exception &e) {
            std::cout << "{\"error\":" << quote(e.what()) << "}" << std::endl;
        }
        if (!std::cout) return false;
        invalid = false;
        line.clear();
    }
    return std::cin.eof() && !invalid && line.empty();
}
} // namespace

static int session() {
    WSADATA data{};
    if (WSAStartup(MAKEWORD(2, 2), &data)) return 1;
    bool ok = false;
    try {
        ok = serve();
    } catch (...) {
        // The C extension boundary cannot propagate C++ exceptions.
    }
    return WSACleanup() == 0 && ok ? 0 : 1;
}

#ifdef NET_EXTENSION
extern "C" __declspec(dllexport) int run(int argc, char **, int *) {
    if (argc || GetFileType(GetStdHandle(STD_INPUT_HANDLE)) != FILE_TYPE_PIPE ||
        GetFileType(GetStdHandle(STD_OUTPUT_HANDLE)) != FILE_TYPE_PIPE) return 2;
#else
int main(int argc, char **) {
    if (argc != 1) return 2;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
#endif
    const int in = _setmode(_fileno(stdin), _O_BINARY);
    if (in < 0) return 2;
    const int out = _setmode(_fileno(stdout), _O_BINARY);
    int result = out < 0 ? 2 : session();
    if (out >= 0 && _setmode(_fileno(stdout), out) < 0) result = 1;
    if (_setmode(_fileno(stdin), in) < 0) result = 1;
    return result;
}
