// A cooperative Schannel client for this fixture's one ephemeral loopback
// server. No caller-provided hosts or certificate store configuration.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#define SECURITY_WIN32
#include <winsock2.h>
#include <windows.h>
#include <security.h>
#include <schannel.h>
#include <wincrypt.h>

#include <algorithm>
#include <array>
#include <cstdio>
#include <cstring>
#include <stdexcept>
#include <vector>
#include "tls.hpp"

namespace {
using std::runtime_error;
using std::string;
constexpr ULONG flags = ISC_REQ_STREAM | ISC_REQ_CONFIDENTIALITY |
    ISC_REQ_SEQUENCE_DETECT | ISC_REQ_REPLAY_DETECT |
    ISC_REQ_ALLOCATE_MEMORY | ISC_REQ_MANUAL_CRED_VALIDATION;

[[noreturn]] void fail(const char* action, unsigned long code) {
    char detail[112];
    std::snprintf(detail, sizeof detail, "Schannel %s failed (0x%08lx)", action, code);
    throw runtime_error(detail);
}

void check(SECURITY_STATUS status, const char* action) {
    if (status != SEC_E_OK) fail(action, static_cast<unsigned long>(status));
}

struct Token {
    SecBuffer buffer{0, SECBUFFER_TOKEN, nullptr};
    SecBufferDesc desc{SECBUFFER_VERSION, 1, &buffer};
    ~Token() { if (buffer.pvBuffer) FreeContextBuffer(buffer.pvBuffer); }
};

class Schannel final : public Transport {
    SOCKET socket_ = INVALID_SOCKET;
    CredHandle cred{};
    CtxtHandle context{};
    SecPkgContext_StreamSizes sizes{};
    bool established = false;
    string pending;

    void dial(unsigned short port) {
        if (!port) throw runtime_error("invalid fixture port");
        socket_ = ::socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
        if (socket_ == INVALID_SOCKET) fail("socket", WSAGetLastError());
        DWORD timeout = 1800;
        for (int option : {SO_SNDTIMEO, SO_RCVTIMEO})
            if (setsockopt(socket_, SOL_SOCKET, option,
                           reinterpret_cast<const char*>(&timeout), sizeof timeout))
                fail("setsockopt", WSAGetLastError());

        sockaddr_in endpoint{};
        endpoint.sin_family = AF_INET;
        endpoint.sin_port = htons(port);
        endpoint.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        u_long async = 1;
        if (ioctlsocket(socket_, FIONBIO, &async)) fail("FIONBIO", WSAGetLastError());
        if (::connect(socket_, reinterpret_cast<sockaddr*>(&endpoint), sizeof endpoint)) {
            int code = WSAGetLastError();
            if (code != WSAEWOULDBLOCK) fail("connect", code);
            fd_set ready{}, failed{};
            FD_SET(socket_, &ready);
            FD_SET(socket_, &failed);
            timeval wait{1, 800000};
            int rc = select(0, nullptr, &ready, &failed, &wait);
            if (rc <= 0) fail("connect", rc ? WSAGetLastError() : WSAETIMEDOUT);
            int length = sizeof code;
            if (getsockopt(socket_, SOL_SOCKET, SO_ERROR, reinterpret_cast<char*>(&code), &length))
                fail("SO_ERROR", WSAGetLastError());
            if (code) fail("connect", code);
        }
        async = 0;
        if (ioctlsocket(socket_, FIONBIO, &async)) fail("blocking mode", WSAGetLastError());
    }

    void transmit(const SecBuffer& b) {
        const auto* data = static_cast<const char*>(b.pvBuffer);
        ULONG left = b.cbBuffer;
        while (left) {
            int sentBytes = ::send(socket_, data, static_cast<int>(left), 0);
            if (sentBytes <= 0) fail("send", WSAGetLastError());
            data += sentBytes;
            left -= sentBytes;
        }
    }

    void replenish() {
        char data[16384];
        int n = recv(socket_, data, sizeof data, 0);
        if (n == SOCKET_ERROR) fail("recv", WSAGetLastError());
        if (!n) throw runtime_error("Schannel peer closed the connection");
        if (pending.size() + n > 256 * 1024) throw runtime_error("oversized TLS input");
        pending.append(data, n);
    }

    // SSPI reports remaining ciphertext as a byte count at the end of the
    // input buffer. Do not discard records delivered together by recv.
    template<size_t N>
    void consume(const SecBuffer (&buffers)[N]) {
        size_t extra = 0;
        for (const auto& b : buffers)
            if (b.BufferType == SECBUFFER_EXTRA) extra = b.cbBuffer;
        if (extra >= pending.size()) throw runtime_error("Schannel made no progress");
        pending.erase(0, pending.size() - extra);
    }

    SECURITY_STATUS step(PCtxtHandle prior, SecBufferDesc* input, Token& output) {
        ULONG attributes = 0;
        wchar_t host[] = L"127.0.0.1";
        TimeStamp expiration{};
        return InitializeSecurityContextW(&cred, prior, host, flags, 0, SECURITY_NATIVE_DREP,
            input, 0, &context, &output.desc, &attributes, &expiration);
    }

    void handshake() {
        SCHANNEL_CRED config{};
        config.dwVersion = SCHANNEL_CRED_VERSION;
        config.grbitEnabledProtocols = SP_PROT_TLS1_2_CLIENT;
        config.dwFlags = SCH_CRED_MANUAL_CRED_VALIDATION | SCH_CRED_NO_DEFAULT_CREDS |
                         SCH_CRED_DISABLE_RECONNECTS | SCH_USE_STRONG_CRYPTO;
        TimeStamp expiry{};
        wchar_t package[] = UNISP_NAME_W;
        check(AcquireCredentialsHandleW(nullptr, package, SECPKG_CRED_OUTBOUND, nullptr,
              &config, nullptr, nullptr, &cred, &expiry), "AcquireCredentialsHandle");
        {
            Token output;
            SECURITY_STATUS status = step(nullptr, nullptr, output);
            if (status != SEC_I_CONTINUE_NEEDED) fail("ClientHello", status);
            transmit(output.buffer);
        }
        for (;;) {
            if (pending.empty()) replenish();
            SecBuffer in[] = {
                {static_cast<ULONG>(pending.size()), SECBUFFER_TOKEN, pending.data()},
                {0, SECBUFFER_EMPTY, nullptr}
            };
            SecBufferDesc desc{SECBUFFER_VERSION, 2, in};
            Token output;
            SECURITY_STATUS status = step(&context, &desc, output);
            if (status == SEC_E_INCOMPLETE_MESSAGE) {
                replenish();
                continue;
            }
            if (status != SEC_E_OK && status != SEC_I_CONTINUE_NEEDED)
                fail("InitializeSecurityContext", status);
            transmit(output.buffer);
            consume(in);
            if (status == SEC_E_OK) break;
        }
        established = true;
    }

    void verify(const string& expected) {
        PCCERT_CONTEXT raw = nullptr;
        check(QueryContextAttributesW(&context, SECPKG_ATTR_REMOTE_CERT_CONTEXT, &raw),
              "remote certificate");
        std::unique_ptr<const CERT_CONTEXT, decltype(&CertFreeCertificateContext)>
            cert(raw, CertFreeCertificateContext);
        if (!cert || CertVerifyTimeValidity(nullptr, cert->pCertInfo) != 0)
            throw runtime_error("missing or expired loopback certificate");
        std::array<BYTE,32> digest{};
        DWORD size = static_cast<DWORD>(digest.size());
        if (!CryptHashCertificate2(L"SHA256", 0, nullptr, cert->pbCertEncoded,
                                   cert->cbCertEncoded, digest.data(), &size))
            fail("CryptHashCertificate2", GetLastError());
        if (size != digest.size()) throw runtime_error("invalid certificate hash");
        static constexpr char hex[] = "0123456789abcdef";
        for (auto byte : digest) {
            thumbprint.push_back(hex[byte >> 4]);
            thumbprint.push_back(hex[byte & 15]);
        }
        unsigned diff = 0;
        for (size_t i = 0; i < thumbprint.size(); ++i) diff |= thumbprint[i] ^ expected[i];
        if (diff) throw PinMismatch(thumbprint);
    }

    void notifyClose() noexcept {
        DWORD code = SCHANNEL_SHUTDOWN;
        SecBuffer b{sizeof code, SECBUFFER_TOKEN, &code};
        SecBufferDesc desc{SECBUFFER_VERSION, 1, &b};
        if (ApplyControlToken(&context, &desc) != SEC_E_OK) return;
        Token token;
        SECURITY_STATUS status = step(&context, nullptr, token);
        if (status == SEC_E_OK || status == SEC_I_CONTEXT_EXPIRED) {
            try { transmit(token.buffer); } catch (...) { /* Peer may have already closed. */ }
        }
    }

public:
    explicit Schannel(Operations& counts) : Transport(counts) {
        SecInvalidateHandle(&cred);
        SecInvalidateHandle(&context);
    }
    Schannel(const Schannel&) = delete;
    Schannel& operator=(const Schannel&) = delete;
    ~Schannel() override {
        if (established) notifyClose();
        if (SecIsValidHandle(&context)) DeleteSecurityContext(&context);
        if (SecIsValidHandle(&cred)) FreeCredentialsHandle(&cred);
        if (socket_ != INVALID_SOCKET) {
            shutdown(socket_, SD_BOTH);
            closesocket(socket_);
        }
    }

    void open(unsigned short port, const string& expected) {
        if (expected.size() != 64 ||
            expected.find_first_not_of("0123456789abcdef") != string::npos)
            throw runtime_error("invalid SHA-256 pin");
        dial(port);
        handshake();
        verify(expected);
        SecPkgContext_ConnectionInfo info{};
        check(QueryContextAttributesW(&context, SECPKG_ATTR_CONNECTION_INFO, &info), "connection info");
        if (info.dwProtocol != SP_PROT_TLS1_2_CLIENT) throw runtime_error("unexpected Schannel TLS version");
        tlsVersion = "TLS1.2";
        check(QueryContextAttributesW(&context, SECPKG_ATTR_STREAM_SIZES, &sizes), "stream sizes");
        if (!sizes.cbMaximumMessage) throw runtime_error("invalid Schannel stream limits");
    }

    void send(const string& data) override {
        for (size_t pos = 0; pos < data.size();) {
            const ULONG len = static_cast<ULONG>(
                std::min<size_t>(data.size() - pos, sizes.cbMaximumMessage));
            std::vector<char> record(sizes.cbHeader + len + sizes.cbTrailer);
            auto* plain = record.data() + sizes.cbHeader;
            std::memcpy(plain, data.data() + pos, len);
            SecBuffer parts[] = {
                {sizes.cbHeader, SECBUFFER_STREAM_HEADER, record.data()},
                {len, SECBUFFER_DATA, plain},
                {sizes.cbTrailer, SECBUFFER_STREAM_TRAILER, plain + len},
                {0, SECBUFFER_EMPTY, nullptr}
            };
            SecBufferDesc desc{SECBUFFER_VERSION, 4, parts};
            sent.append(plain, len); // EncryptMessage overwrites this exact buffer.
            ++operations.writes;
            check(EncryptMessage(&context, 0, &desc, 0), "EncryptMessage");
            for (const auto& b : parts) transmit(b);
            pos += len;
        }
    }

    string receive() override {
        for (;;) {
            if (pending.empty()) replenish();
            SecBuffer parts[] = {
                {static_cast<ULONG>(pending.size()), SECBUFFER_DATA, pending.data()},
                {0, SECBUFFER_EMPTY, nullptr}, {0, SECBUFFER_EMPTY, nullptr},
                {0, SECBUFFER_EMPTY, nullptr}
            };
            SecBufferDesc desc{SECBUFFER_VERSION, 4, parts};
            SECURITY_STATUS status = DecryptMessage(&context, &desc, 0, nullptr);
            if (status == SEC_E_INCOMPLETE_MESSAGE) {
                replenish();
                continue;
            }
            // Reject renegotiation rather than transition to an unchecked peer.
            check(status, "DecryptMessage");
            string plain;
            for (const auto& b : parts)
                if (b.BufferType == SECBUFFER_DATA && b.cbBuffer)
                    plain.append(static_cast<const char*>(b.pvBuffer), b.cbBuffer);
            received.append(plain); // Capture before dropping consumed ciphertext.
            ++operations.reads;
            consume(parts);
            if (!plain.empty()) return plain;
        }
    }
};
} // namespace

std::unique_ptr<Transport> connect_tls(unsigned short port, const std::string& expected, Operations& counts) {
    auto client = std::make_unique<Schannel>(counts);
    client->open(port, expected);
    return client;
}
