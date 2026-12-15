// Cooperative TLS client for the disposable IPv4 loopback echo fixture.
// All observations are confined to the SSL object created below.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <winsock2.h>
#include <windows.h>
#include <openssl/err.h>
#include <openssl/ssl.h>
#include <algorithm>
#include <array>
#include <bit>
#include <climits>
#include <stdexcept>
#include <string>
#include "tls.hpp"

namespace {
using Error = std::runtime_error;
using Context = std::unique_ptr<SSL_CTX, decltype(&SSL_CTX_free)>;
using Session = std::unique_ptr<SSL, decltype(&SSL_free)>;

[[noreturn]] void tls_error(const char *stage) {
    char detail[256]{};
    ERR_error_string_n(ERR_peek_last_error(), detail, sizeof detail);
    throw Error(std::string(stage) + ": " + detail);
}

[[noreturn]] void socket_error(const char *stage, int code = WSAGetLastError()) {
    throw Error(std::string(stage) + " (Winsock " + std::to_string(code) + ")");
}

struct Socket {
    SOCKET handle = INVALID_SOCKET;
    ~Socket() {
        if (handle != INVALID_SOCKET) closesocket(handle);
    }
    Socket() = default;
    Socket(const Socket &) = delete;
    Socket &operator=(const Socket &) = delete;

    void open(unsigned short port) {
        if (!port) throw Error("invalid loopback port");
        // Winsock requires the overlapped attribute for SO_RCVTIMEO and
        // SO_SNDTIMEO to apply to synchronous I/O on WSASocket handles.
        handle = WSASocketW(AF_INET, SOCK_STREAM, IPPROTO_TCP, nullptr, 0,
                            WSA_FLAG_OVERLAPPED | WSA_FLAG_NO_HANDLE_INHERIT);
        if (handle == INVALID_SOCKET) socket_error("WSASocket");
        if (handle > INT_MAX) throw Error("socket outside SSL_set_fd range");
        constexpr DWORD timeout = 2000;
        for (int option : {SO_RCVTIMEO, SO_SNDTIMEO}) {
            if (setsockopt(handle, SOL_SOCKET, option, reinterpret_cast<const char *>(&timeout),
                           sizeof timeout) == SOCKET_ERROR) socket_error("setsockopt timeout");
        }
        sockaddr_in addr{};
        addr.sin_family = AF_INET;
        addr.sin_port = htons(port);
        addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        u_long nonblocking = 1;
        if (ioctlsocket(handle, FIONBIO, &nonblocking)) socket_error("nonblocking");
        if (::connect(handle, reinterpret_cast<const sockaddr *>(&addr), sizeof addr) == SOCKET_ERROR) {
            const int code = WSAGetLastError();
            if (code != WSAEWOULDBLOCK) socket_error("connect", code);
            fd_set writable{}, failed{};
            FD_SET(handle, &writable);
            FD_SET(handle, &failed);
            timeval deadline{2, 0};
            int ready = select(0, nullptr, &writable, &failed, &deadline);
            if (ready == SOCKET_ERROR) socket_error("select");
            if (!ready) throw Error("loopback connect timeout");
            int result = 0, size = sizeof result;
            if (getsockopt(handle, SOL_SOCKET, SO_ERROR, reinterpret_cast<char *>(&result), &size))
                socket_error("SO_ERROR");
            if (result) socket_error("connect", result);
        }
        nonblocking = 0;
        if (ioctlsocket(handle, FIONBIO, &nonblocking)) socket_error("blocking");
    }
};

using Digest = std::array<unsigned char, 32>;
struct Pin {
    Digest expected{}, observed{};
    bool matched = false;
    bool mismatch = false;

    static unsigned nibble(char c) {
        if (c >= '0' && c <= '9') return c - '0';
        if (c >= 'a' && c <= 'f') return c - 'a' + 10;
        throw Error("invalid SHA-256 pin");
    }
    explicit Pin(const std::string &hex) {
        if (hex.size() != expected.size() * 2) throw Error("invalid SHA-256 pin");
        for (size_t i = 0; i < expected.size(); ++i)
            expected[i] = static_cast<unsigned char>((nibble(hex[2*i]) << 4) | nibble(hex[2*i+1]));
    }
    std::string thumbprint() const {
        constexpr char digits[] = "0123456789abcdef";
        std::string text;
        for (unsigned char c : observed) {
            text.push_back(digits[c >> 4]);
            text.push_back(digits[c & 15]);
        }
        return text;
    }

    // The per-session pin is the sole trust anchor for the ephemeral
    // self-signed leaf. Retain normal validity, purpose and IP checks.
    static int verify(int valid, X509_STORE_CTX *store) noexcept {
        auto *ssl = static_cast<SSL *>(X509_STORE_CTX_get_ex_data(store, SSL_get_ex_data_X509_STORE_CTX_idx()));
        auto *pin = ssl ? static_cast<Pin *>(SSL_get_app_data(ssl)) : nullptr;
        if (!pin || X509_STORE_CTX_get_error_depth(store) != 0) return 0;
        X509 *leaf = X509_STORE_CTX_get_current_cert(store);
        unsigned length = 0;
        if (!leaf || !X509_digest(leaf, EVP_sha256(), pin->observed.data(), &length)
            || length != pin->observed.size()) return 0;
        if (CRYPTO_memcmp(pin->expected.data(), pin->observed.data(), length)) {
            pin->mismatch = true;
            X509_STORE_CTX_set_error(store, X509_V_ERR_APPLICATION_VERIFICATION);
            return 0;
        }
        if (!valid) {
            if (X509_STORE_CTX_get_error(store) != X509_V_ERR_DEPTH_ZERO_SELF_SIGNED_CERT) return 0;
            X509_STORE_CTX_set_error(store, X509_V_OK);
        }
        pin->matched = true;
        return 1;
    }
};

class OpenSSLTransport final : public Transport {
    // Destroy the SSL session before its socket, context and verification state.
    Pin pin;
    Socket socket;
    Context context{nullptr, SSL_CTX_free};
    Session session{nullptr, SSL_free};
    decltype(&SSL_write) write_tls = nullptr;
    decltype(&SSL_read) read_tls = nullptr;
    bool failed = false;

    // Retrying a timed-out write with a different request would violate
    // OpenSSL's buffer semantics. Discard the session on every I/O error.
    [[noreturn]] void io_error(const char *stage, int result) {
        const int winerr = WSAGetLastError();
        const int reason = SSL_get_error(session.get(), result);
        failed = true;
        if (reason == SSL_ERROR_ZERO_RETURN) throw Error("OpenSSL peer closed");
        if (reason == SSL_ERROR_SYSCALL && winerr) socket_error(stage, winerr);
        if (reason == SSL_ERROR_WANT_READ || reason == SSL_ERROR_WANT_WRITE)
            throw Error(std::string(stage) + " timed out");
        tls_error(stage);
    }

public:
    OpenSSLTransport(unsigned short port, const std::string &expected, Operations& counts)
        : Transport(counts), pin(expected) {
        if (!OPENSSL_init_ssl(OPENSSL_INIT_NO_LOAD_CONFIG, nullptr)) tls_error("OPENSSL_init_ssl");
        const auto module = GetModuleHandleW(L"libssl-3-x64.dll");
        if (!module) throw Error("libssl-3-x64.dll not loaded");
        write_tls = std::bit_cast<decltype(write_tls)>(GetProcAddress(module, "SSL_write"));
        read_tls = std::bit_cast<decltype(read_tls)>(GetProcAddress(module, "SSL_read"));
        if (!write_tls || !read_tls) throw Error("OpenSSL I/O symbols unavailable");
        context.reset(SSL_CTX_new(TLS_client_method()));
        if (!context || !SSL_CTX_set_min_proto_version(context.get(), TLS1_3_VERSION)
            || !SSL_CTX_set_max_proto_version(context.get(), TLS1_3_VERSION)) tls_error("TLS 1.3");
        SSL_CTX_set_verify(context.get(), SSL_VERIFY_PEER, Pin::verify);
        SSL_CTX_set_options(context.get(), SSL_OP_NO_RENEGOTIATION | SSL_OP_NO_TICKET);
        session.reset(SSL_new(context.get()));
        if (!session || !SSL_set_app_data(session.get(), &pin)
            || !X509_VERIFY_PARAM_set1_ip_asc(SSL_get0_param(session.get()), "127.0.0.1"))
            tls_error("configure loopback identity");
        socket.open(port);
        if (!SSL_set_fd(session.get(), static_cast<int>(socket.handle))) tls_error("SSL_set_fd");
        ERR_clear_error();
        const int result = SSL_connect(session.get());
        if (pin.mismatch) throw PinMismatch(pin.thumbprint());
        if (result != 1) io_error("SSL_connect", result);
        if (!pin.matched || SSL_get_verify_result(session.get()) != X509_V_OK)
            throw Error("unverified loopback peer");
        if (SSL_version(session.get()) != TLS1_3_VERSION) throw Error("unexpected OpenSSL TLS version");
        tlsVersion = "TLS1.3";
        thumbprint = pin.thumbprint();
    }

    ~OpenSSLTransport() override {
        // A single call sends close_notify without blocking for the peer.
        if (!failed && SSL_is_init_finished(session.get())) SSL_shutdown(session.get());
    }

    void send(const std::string &data) override {
        if (failed) throw Error("OpenSSL session closed");
        if (data.empty() || data.size() > 65536) throw Error("invalid plaintext size");
        size_t offset = 0;
        while (offset < data.size()) {
            const int length = static_cast<int>((std::min)(size_t{16384}, data.size() - offset));
            const size_t before = sent.size();
            sent.append(data, offset, length);
            ERR_clear_error();
            ++operations.writes;
            int written = write_tls(session.get(), data.data() + offset, length);
            if (written <= 0) {
                sent.resize(before);
                io_error("SSL_write", written);
            }
            sent.resize(before + static_cast<size_t>(written));
            offset += static_cast<size_t>(written);
        }
    }

    std::string receive() override {
        if (failed) throw Error("OpenSSL session closed");
        std::array<char, 16384> buffer;
        ERR_clear_error();
        int count = read_tls(session.get(), buffer.data(), static_cast<int>(buffer.size()));
        if (count <= 0) io_error("SSL_read", count);
        received.append(buffer.data(), static_cast<size_t>(count));
        ++operations.reads;
        return std::string(buffer.data(), static_cast<size_t>(count));
    }
};
} // namespace

std::unique_ptr<Transport> connect_tls(unsigned short port, const std::string &expected, Operations& counts) {
    return std::make_unique<OpenSSLTransport>(port, expected, counts);
}
