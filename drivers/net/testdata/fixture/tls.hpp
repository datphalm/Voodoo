#pragma once
#include <memory>
#include <string>

// Owned by a single disposable client. The endpoint is always IPv4 loopback.
// One synchronous caller per stream. Observations cover exactly one exchange.
class Transport {
public:
    virtual ~Transport() = default;
    virtual void send(const std::string& data) = 0;
    virtual std::string receive() = 0;
    std::string sent, received, thumbprint;
    unsigned long long writes = 0, reads = 0;
};

std::unique_ptr<Transport> connect_tls(unsigned short port, const std::string& expected);
