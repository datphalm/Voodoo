#pragma once
// In-process ABI conformance harnesses. All writable storage is explicitly
// registered by C++ type. Offsets from the private metadata must match those
// slots exactly. No command accepts an offset, pointer, or external target.
#include "abi_values.hpp"
#include <fcntl.h>
#include <io.h>
#include <algorithm>
#include <cstddef>
#include <iostream>
#include <map>
#include <set>
#include <sstream>
#include <utility>

namespace abi {
inline bool identifier(View name) {
    return !name.empty() && name.size() <= 64 &&
        name.find_first_not_of("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") == View::npos;
}

// Allocate every replacement before touching the first member. Exchanging a
// string or a dynamic array also captures its previous allocation for undo
// if building the final observation fails.
struct Replacement {
    Slot slot;
    Value value;

    void exchange() noexcept {
        std::visit([&](auto ptr) noexcept {
            using T = std::remove_pointer_t<decltype(ptr)>;
            static_assert(std::is_nothrow_swappable_v<T>);
            std::swap(*ptr, std::get<T>(value));
        }, slot);
    }
};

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
    void stage(std::vector<Replacement> &changes, const Value &next) const {
        check(next.index() == static_cast<size_t>(kind));
        for (const auto &slot : slots) {
            check(slot.index() == next.index());
            changes.push_back({slot, next});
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
        out.exceptions(std::ios::badbit | std::ios::failbit);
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
                if (types) out << '"' << type_name(f.kind, backend) << '"';
                else out << f.offset;
            }
            out << '}';
        }
        out << "}}";
        return out.str();
    }

    Field &resolve(View id, const Text &name) {
        for (auto &node : nodes) {
            if (id != node.id) continue;
            auto found = node.fields.find(name);
            if (found == node.fields.end()) break;
            return found->second;
        }
        throw std::invalid_argument("unknown field");
    }

    Text command(const Text &line) {
        if (line == "status") return snapshot();
        std::istringstream in(line);
        Text op, id, key, raw;
        if (!(in >> op) || (op != "set" && op != "batch"))
            throw std::invalid_argument("invalid ABI command");

        std::vector<Replacement> changes;
        std::set<Field*> seen;
        const size_t limit = op == "batch" ? 32 : 1;
        while (in >> id) {
            if (!(in >> key >> raw) || !identifier(id) || !identifier(key) ||
                raw.size() > 513 || seen.size() == limit)
                throw std::invalid_argument("invalid ABI field assignment");
            Field &field = resolve(id, key);
            if (!seen.insert(&field).second)
                throw std::invalid_argument("duplicate ABI assignment");
            field.stage(changes, parse(field.kind, raw));
        }
        if (!in.eof() || changes.empty())
            throw std::invalid_argument("invalid ABI assignments");

        // The fixture has one dispatch thread. No reader can see an
        // intermediate state, even with multiple mirrored Unity slots.
        for (auto &change : changes) change.exchange();
        try {
            return snapshot();
        } catch (...) {
            for (auto &change : changes) change.exchange();
            throw;
        }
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
                if (line.size() >= 32 * 1024 || ch == 0) rejected = true;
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
