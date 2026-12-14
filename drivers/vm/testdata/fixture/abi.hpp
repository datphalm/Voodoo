#pragma once
// In-process ABI conformance harnesses. All writable storage is explicitly
// registered by C++ type. Offsets from the private metadata must match those
// slots exactly. No command accepts an offset, pointer, or external target.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <fcntl.h>
#include <io.h>
#include <algorithm>
#include <array>
#include <charconv>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <iostream>
#include <map>
#include <set>
#include <sstream>
#include <stdexcept>
#include <string>
#include <string_view>
#include <type_traits>
#include <variant>
#include <vector>

namespace abi {
using Text = std::string;
using View = std::string_view;
using Slot = std::variant<int32_t*, bool*, float*>;
using Value = std::variant<int32_t, bool, float>;
enum class Kind { Int32, Boolean, Single };

inline void check(bool ok) {
    if (!ok) throw std::runtime_error("ABI metadata invariant failed");
}

inline bool identifier(View name) {
    return !name.empty() && name.size() <= 64 &&
        name.find_first_not_of("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") == View::npos;
}

inline View type_name(Kind kind) {
    switch (kind) {
    case Kind::Int32: return "int32";
    case Kind::Boolean: return "bool";
    case Kind::Single: return "float32";
    }
    throw std::runtime_error("invalid ABI field type");
}

inline Value read(const Slot &slot) {
    return std::visit([](auto ptr) -> Value { return *ptr; }, slot);
}

inline Text literal(Value value) {
    return std::visit([](auto v) -> Text {
        if constexpr (std::is_same_v<decltype(v), bool>) {
            return v ? "true" : "false";
        } else {
            char buffer[64];
            const auto result = std::to_chars(buffer, buffer + sizeof(buffer), v);
            check(result.ec == std::errc{});
            return Text(buffer, result.ptr);
        }
    }, value);
}

inline Value parse(Kind kind, View text) {
    if (kind == Kind::Boolean) {
        if (text == "true") return true;
        if (text == "false") return false;
    } else if (!text.empty()) {
        auto first = text.data(), last = first + text.size();
        if (kind == Kind::Int32) {
            int32_t i;
            auto r = std::from_chars(first, last, i);
            if (r.ec == std::errc{} && r.ptr == last) return i;
        } else {
            float f;
            auto r = std::from_chars(first, last, f);
            if (r.ec == std::errc{} && r.ptr == last && std::isfinite(f)) return f;
        }
    }
    throw std::invalid_argument("invalid typed value");
}

struct Field {
    Kind kind;
    size_t offset;
    std::vector<Slot> slots;

    Value current() const {
        check(!slots.empty());
        Value first = read(slots.front());
        for (auto &ptr : slots) check(read(ptr) == first);
        return first;
    }
    void set(Value value) {
        check(value.index() == static_cast<size_t>(kind));
        for (auto &slot : slots) {
            std::visit([&](auto ptr) {
                using T = std::remove_pointer_t<decltype(ptr)>;
                *ptr = std::get<T>(value);
            }, slot);
        }
    }
};

struct Node {
    Text id, parent, role;
    std::map<Text, Field> fields;

    // A valid property must describe the exact type, extent and displacement
    // of an allowlisted C++ member. Never derive a pointer from metadata.
    template<class T>
    void bind(T &object, View name, Kind kind, size_t offset, size_t size,
              std::initializer_list<Slot> members) {
        static_assert(std::is_standard_layout_v<T>);
        check(identifier(name) && offset < sizeof(T) && size <= sizeof(T) - offset);
        for (auto &slot : members) {
            if (slot.index() != static_cast<size_t>(kind)) continue;
            bool matches = std::visit([&](auto ptr) {
                return sizeof(*ptr) == size && reinterpret_cast<uintptr_t>(ptr) ==
                    reinterpret_cast<uintptr_t>(&object) + offset;
            }, slot);
            if (matches) {
                check(fields.emplace(name, Field{kind, offset, {slot}}).second);
                return;
            }
        }
        throw std::runtime_error("unbound property");
    }
};

struct Graph {
    Text backend;
    std::vector<Node> nodes;
    std::map<Text, size_t> counts;

    Node &add(View id, View parent, View role) {
        check(identifier(id) && identifier(role));
        check(std::none_of(nodes.begin(), nodes.end(), [&](auto &n) { return n.id == id; }));
        if (nodes.empty()) check(id == "root" && parent.empty());
        else check(std::any_of(nodes.begin(), nodes.end(), [&](auto &n) { return n.id == parent; }));
        nodes.push_back({Text(id), Text(parent), Text(role), {}});
        return nodes.back();
    }

    // Unity has two independent heaps. A logical write is accepted only if
    // Mono and IL2CPP independently resolve identical paths, types and values.
    void mirror(const Graph &peer) {
        check(nodes.size() == peer.nodes.size());
        for (size_t i = 0; i < nodes.size(); ++i) {
            auto &n = nodes[i];
            const auto &p = peer.nodes[i];
            check(n.id == p.id && n.parent == p.parent && n.role == p.role &&
                  n.fields.size() == p.fields.size());
            for (auto &[name, field] : n.fields) {
                const auto &other = p.fields.at(name);
                check(field.kind == other.kind && field.current() == other.current());
                field.slots.push_back(other.slots.front());
            }
        }
        counts["mirroredObjects"] = peer.nodes.size();
    }

    Text snapshot() const {
        size_t fields = 0;
        std::set<Text> roles;
        for (auto &n : nodes) {
            roles.insert(n.role);
            fields += n.fields.size();
        }
        std::ostringstream out;
        out << "{\"pid\":" << GetCurrentProcessId() << ",\"collections\":0,\"nodes\":[";
        bool firstNode = true;
        for (auto &n : nodes) {
            if (!firstNode) out << ',';
            firstNode = false;
            out << "{\"id\":\"" << n.id << "\",\"name\":\"" << n.id
                << "\",\"role\":\"" << n.role << '"';
            if (!n.parent.empty()) out << ",\"parent\":\"" << n.parent << '"';
            out << ",\"cells\":{";
            Text writable;
            for (auto &[key, f] : n.fields) {
                if (!writable.empty()) { out << ','; writable += ','; }
                out << '"' << key << "\":" << literal(f.current());
                writable += '"' + key + '"';
            }
            out << "},\"writable\":[" << writable << "]}";
        }
        out << "],\"evidence\":{\"abiHarness\":true,\"backend\":\"" << backend
            << "\",\"objects\":" << nodes.size() << ",\"fields\":" << fields
            << ",\"classes\":" << roles.size();
        for (auto &[k, v] : counts) out << ",\"" << k << "\":" << v;
        for (bool types : {true, false}) {
            out << (types ? ",\"types\":{" : ",\"layouts\":{");
            bool first = true;
            for (auto &n : nodes) for (auto &[k, f] : n.fields) {
                if (!first) out << ',';
                first = false;
                out << '"' << n.id << '.' << k << "\":";
                if (types) out << '"' << type_name(f.kind) << '"';
                else out << f.offset;
            }
            out << '}';
        }
        out << "}}";
        return out.str();
    }

    Text command(const Text &line) {
        if (line == "status") return snapshot();
        std::istringstream in(line);
        Text op, id, key, raw, tail;
        if (!(in >> op >> id >> key >> raw) || op != "set" || in >> tail ||
            !identifier(id) || !identifier(key) || raw.size() > 48)
            throw std::invalid_argument("invalid ABI command");
        for (auto &node : nodes) {
            if (id != node.id) continue;
            auto found = node.fields.find(key);
            if (found == node.fields.end()) break;
            auto &field = found->second;
            auto before = field.current();
            auto next = parse(field.kind, raw);
            try {
                field.set(next);
                return snapshot();
            } catch (...) {
                field.set(before);
                throw;
            }
        }
        throw std::invalid_argument("unknown field");
    }
};

template<class Fixture>
int serve(int argc) {
    if (argc != 1 || _setmode(_fileno(stdin), _O_BINARY) == -1 ||
        _setmode(_fileno(stdout), _O_BINARY) == -1) return 2;
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX);
    try {
        Fixture host;
        auto baseline = host.enumerate().snapshot();
        Text line;
        bool rejected = false;
        for (int ch; (ch = std::cin.get()) != EOF;) {
            if (ch != '\n') {
                if (line.size() >= 256 || ch == 0) rejected = true;
                else line.push_back(static_cast<char>(ch));
                continue;
            }
            if (!line.empty() && line.back() == '\r') line.pop_back();
            try {
                if (rejected || line.find('\r') != Text::npos)
                    throw std::invalid_argument("invalid ABI frame");
                std::cout << host.enumerate().command(line) << std::endl;
            } catch (const std::invalid_argument &e) {
                std::cout << "{\"error\":\"" << e.what() << "\"}" << std::endl;
            }
            if (!std::cout) return 1;
            rejected = false;
            line.clear();
        }
        if (!std::cin.eof() || !line.empty() || rejected) return 1;
        // The VDP session restores pending writes before closing its pipe.
        // Exit status certifies that the native snapshot is back at baseline.
        check(host.enumerate().snapshot() == baseline);
        return 0;
    } catch (const std::exception &e) {
        std::cerr << e.what() << std::endl;
        return 1;
    }
}
} // namespace abi
