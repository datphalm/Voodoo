#pragma once
#include <memory>
#include <stdexcept>
#include <string>

// The client owns the counters so even a failed TLS constructor leaves
// evidence. Count calls at the application-data boundary, excluding handshake
// records and close_notify.
struct Operations {
    unsigned long long writes = 0, reads = 0;
};

struct PinMismatch final : std::runtime_error {
    std::string observed;
    explicit PinMismatch(const std::string& leaf)
        : std::runtime_error("pin mismatch"), observed(leaf) {}
};

// Owned by a single disposable client. The endpoint is always IPv4 loopback.
// One synchronous caller per stream. Observations cover exactly one exchange.
class Transport {
protected:
    Operations& operations;
    explicit Transport(Operations& counts) : operations(counts) {}

public:
    virtual ~Transport() = default;
    virtual void send(const std::string& data) = 0;
    virtual std::string receive() = 0;
    std::string sent, received, thumbprint, tlsVersion;
};

std::unique_ptr<Transport> connect_tls(unsigned short port, const std::string& expected,
                                      Operations& counts);
