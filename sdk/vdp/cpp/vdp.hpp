#pragma once
#include <charconv>
#include <cstdint>
#include <cstdlib>
#include <cstdio>
#include <utility>
#include <initializer_list>
#include <iostream>
#include <map>
#include <string>
#include <string_view>
#ifdef _WIN32
#include <fcntl.h>
#include <io.h>
#endif
namespace vdp {
using view = std::string_view;
using fields = std::map<std::string, view, std::less<>>;
inline constexpr int invalid = -32602, unknown = -32601;
inline constexpr std::size_t limit = 1 << 20;
inline view get(const fields& f, view name) {
    auto it = f.find(name); return it == f.end() ? view{} : it->second;
}
namespace detail {
inline void check(bool ok) { if (!ok) throw invalid; }
inline void utf8(view s, bool method = false) {
    for (std::size_t i = 0; i < s.size();) {
        auto b = static_cast<unsigned char>(s[i++]);
        check(b < 128 || (b >= 194 && b <= 244));
        unsigned n = b < 128 ? 0 : b < 224 ? 1 : b < 240 ? 2 : 3;
        unsigned cp = n ? b & (0x7f >> (n+1)) : b;
        for (unsigned j = 0; j < n; j++) {
            check(i < s.size() && (s[i] & 192) == 128);
            cp = (cp << 6) | (s[i++] & 63);
        }
        check((n < 2 || cp >= 2048) && (n < 3 || cp >= 65536) && cp <= 0x10ffff && (cp < 0xd800 || cp > 0xdfff));
        if (method && (i == n+1 || i == s.size()))
            check(!(cp == 32 || (cp >= 9 && cp <= 13) || cp == 0x85 || cp == 0xa0 || cp == 0x1680 ||
                    (cp >= 0x2000 && cp <= 0x200a) || cp == 0x2028 || cp == 0x2029 ||
                    cp == 0x202f || cp == 0x205f || cp == 0x3000));
    }
}
struct parser {
    view s;
    void space() { while (!s.empty() && view(" \r\n\t").find(s[0]) != view::npos) s.remove_prefix(1); }
    bool take(view prefix) {
        if (!s.starts_with(prefix)) return false;
        s.remove_prefix(prefix.size()); return true;
    }
    bool punct(view mark) { space(); return take(mark); }
    unsigned hex() {
        check(s.size() >= 4); unsigned n{};
        auto [end, ec] = std::from_chars(s.data(), s.data()+4, n, 16);
        check(ec == std::errc{} && end == s.data()+4);
        s.remove_prefix(4); return n;
    }
    std::string str() {
        check(take("\"")); std::string out;
        while (!take("\"")) {
            check(!s.empty() && static_cast<unsigned char>(s.front()) >= 32);
            if (!take("\\")) { out += s.front(); s.remove_prefix(1); continue; }
            check(!s.empty());
            if (!take("u")) {
                auto i = view("\"\\/bfnrt").find(s.front()); check(i != view::npos);
                out += "\"\\/\b\f\n\r\t"[i];
                s.remove_prefix(1); continue;
            }
            auto cp = hex();
            if (cp >= 0xd800 && cp <= 0xdbff) {
                check(take("\\u"));
                auto low = hex();
                check(low >= 0xdc00 && low <= 0xdfff);
                cp = 0x10000 + ((cp - 0xd800) << 10) + low - 0xdc00;
            }
            check(cp < 0xd800 || cp > 0xdfff);
            if (cp < 128) { out += char(cp); continue; }
            int n = cp < 2048 ? 1 : cp < 65536 ? 2 : 3;
            out += char((0xff << (7-n)) | (cp >> (6*n)));
            while (n--) out += char(128 | ((cp >> (6*n)) & 63));
        }
        return out;
    }
    fields obj(int depth) {
        check(punct("{")); fields f;
        if (punct("}")) return f;
        do {
            space(); auto key = str();
            check(punct(":") && f.size() < 4096);
            space(); auto start = s; value(depth+1);
            check(f.emplace(std::move(key), start.substr(0, start.size()-s.size())).second);
        } while (punct(","));
        check(take("}")); return f;
    }
    void digits() {
        auto n = s.find_first_not_of("0123456789");
        check(n != 0 && !s.empty());
        s.remove_prefix(n == view::npos ? s.size() : n);
    }
    void value(int depth) {
        check(depth <= 32);
        if (s.starts_with('"')) { str(); return; }
        if (s.starts_with('{')) { obj(depth); return; }
        if (take("[")) {
            if (punct("]")) return;
            do { space(); value(depth+1); } while (punct(","));
            check(take("]")); return;
        }
        if (take("true") || take("false") || take("null")) return;
        take("-"); if (!take("0")) digits();
        if (take(".")) digits();
        if (take("e") || take("E")) { if (!take("+")) take("-"); digits(); }
    }
};
inline void send(view id, std::string result, int code = 0) {
    if (!code) {
        check(result.size() <= limit); utf8(result);
        parser p{result}; p.space(); p.value(0); p.space(); check(p.s.empty());
    }
    auto body = std::string(R"({"jsonrpc":"2.0","id":)") + std::string(id);
    if (id.empty()) body = R"({"jsonrpc":"2.0","method":"event.emit","params":)" + result + "}";
    else if (!code) body += R"(,"result":)" + result + "}";
    else body += R"(,"error":{"code":)" + std::to_string(code) + R"(,"message":")" + result + "\"}}";
    check(body.size() <= limit);
    for (int i = 0; i < 4; i++) std::cout.put(char(body.size() >> (8*i)));
    std::cout << body << std::flush; check(std::cout.good());
}
} // namespace detail
inline fields object(view s) {
    detail::parser p{s}; auto f = p.obj(0);
    p.space(); detail::check(p.s.empty()); return f;
}
inline void emit(view params) { object(params); detail::send({}, std::string(params)); }
inline std::string text(view s) { return detail::parser{s}.str(); }
// The handler receives vdp.close once, including on a broken stream. Throw an RPC code on failure.
template<class Handler>
int serve(view driver, std::initializer_list<view> methods, Handler handle) {
    using namespace detail;
#ifdef _WIN32
    if (_setmode(_fileno(stdin), _O_BINARY) < 0 || _setmode(_fileno(stdout), _O_BINARY) < 0) return 1;
#endif
    bool ready = false;
    try {
        auto env = [](const char* name) { auto p = std::getenv(name); return p ? view(p) : view{}; };
        auto session = env("VOODOO_VDP_SESSION"), token = env("VOODOO_VDP_TOKEN");
        check(!session.empty() && session.size()<=128 && token.size()>=16 && token.size()<=512 &&
              session.find_first_of("\r\n")==view::npos && token.find_first_of("\r\n")==view::npos);
        auto valid = [](view s) { return !s.empty() && s.size()<=128 && s!="." && s!=".." &&
            s.find_first_not_of("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.")==view::npos; };
        check(valid(driver)); std::string caps;
        for (auto m : methods) {
            check(valid(m));
            if (!caps.empty()) caps += ",";
            caps += R"({"version":1,"name":")" + std::string(m) + "\"}";
        }
        for (;;) {
            if (std::cin.peek() == EOF && ready) { ready = false; handle("vdp.close", fields{}); return 0; }
            std::uint32_t n = 0;
            for (int i = 0; i < 4; i++) { auto c = std::cin.get(); check(c != EOF); n |= std::uint32_t(c) << (8*i); }
            check(n && n <= limit);
            std::string data(n, '\0');
            check(bool(std::cin.read(data.data(), n))); utf8(data);
            auto req = object(data), p = object(get(req,"params"));
            auto method = text(get(req,"method")); utf8(method, true);
            auto id = get(req,"id");
            check(req.size()==4 && text(get(req,"jsonrpc"))=="2.0" && !id.empty() && id.size()<=128 &&
                !method.empty() && method.size()<=128);
            if (id.front()!='"') {
                std::int64_t key{};
                auto [end, ec] = std::from_chars(id.data(), id.data()+id.size(), key);
                check(ec==std::errc{} && end==id.data()+id.size());
            }
            if (!ready) {
                auto supplied = get(p,"token").starts_with('"') ? text(get(p,"token")) : "";
                unsigned diff = unsigned(supplied.size() ^ token.size());
                if (!diff) for (std::size_t i=0; i<token.size(); i++) diff |= unsigned(supplied[i]^token[i]);
                if (method!="vdp.hello" || p.size()!=3 || get(p,"version")!="1" || !get(p,"session").starts_with('"') ||
                    text(get(p,"session"))!=session || diff) { send(id,"unauthorized session",-32001); return 1; }
                ready = true;
                send(id,R"({"version":1,"driver":")" + std::string(driver) + R"(","capabilities":[)" + caps + "]}");
                continue;
            }
            if (method=="vdp.close" && !p.empty()) { send(id,"invalid parameters",invalid); continue; }
            ready = method!="vdp.close";
            std::string result;
            try { result = handle(method,p); }
            catch (int code) {
                send(id,code==invalid ? "invalid parameters" : code==unknown ? "unsupported method" : "driver error",code);
                if (!ready) return 1;
                continue;
            }
            send(id,std::move(result));
            if (!ready) return 0;
        }
    } catch (...) {
        if (ready) try { handle("vdp.close",fields{}); } catch (...) {}
        return 1;
    }
}
} // namespace vdp
