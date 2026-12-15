#pragma once
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <array>
#include <charconv>
#include <cmath>
#include <cstdint>
#include <stdexcept>
#include <string>
#include <string_view>
#include <type_traits>
#include <variant>
#include <vector>

namespace abi {
using Text = std::string;
using View = std::string_view;
using Vec3 = std::array<float, 3>;
using Fixed = std::array<int32_t, 4>;
using Dynamic = std::vector<int32_t>;

// The metadata kind doubles as an index into these parallel type lists.
enum class Kind { Int32, Boolean, Single, String, Vector, FixedArray, DynamicArray };
using Slot = std::variant<int32_t*, bool*, float*, Text*, Vec3*, Fixed*, Dynamic*>;
using Value = std::variant<int32_t, bool, float, Text, Vec3, Fixed, Dynamic>;

inline void check(bool ok) {
    if (!ok) throw std::runtime_error("ABI metadata invariant failed");
}

inline View type_name(Kind kind, View backend) {
    switch (kind) {
    case Kind::Int32: return "int32";
    case Kind::Boolean: return "bool";
    case Kind::Single: return "float32";
    case Kind::String: return "string";
    case Kind::Vector: return backend == "unreal" ? "FVector" : "Vector3";
    case Kind::FixedArray: return "int32[4]";
    case Kind::DynamicArray: return "int32[]";
    }
    throw std::runtime_error("invalid ABI field type");
}

inline Value read(const Slot &slot) {
    return std::visit([](auto ptr) -> Value { return *ptr; }, slot);
}

inline Text quotedText(View text) {
    static constexpr char hex[] = "0123456789abcdef";
    Text result = "\"";
    for (unsigned char ch : text) {
        if (ch < 0x20) {
            result += "\\u00";
            result += hex[ch >> 4];
            result += hex[ch & 15];
        } else {
            if (ch == '"' || ch == '\\') result += '\\';
            result += static_cast<char>(ch);
        }
    }
    return result + '"';
}

template<class T>
Text number(T value) {
    char buffer[64];
    const auto result = std::to_chars(buffer, buffer + sizeof(buffer), value);
    check(result.ec == std::errc{});
    return Text(buffer, result.ptr);
}

inline Text literal(const Value &value) {
    return std::visit([](const auto &v) -> Text {
        using T = std::remove_cvref_t<decltype(v)>;
        if constexpr (std::is_same_v<T, bool>) {
            return v ? "true" : "false";
        } else if constexpr (std::is_arithmetic_v<T>) {
            return number(v);
        } else if constexpr (std::is_same_v<T, Text>) {
            return quotedText(v);
        } else {
            Text out = "[";
            for (auto item : v) {
                if (out.size() > 1) out += ',';
                out += number(item);
            }
            return out + ']';
        }
    }, value);
}

inline Text parseString(View raw) {
    // The private stdio protocol uses exactly one ASCII token per field.
    if (!raw.starts_with('s') || raw.size() > 513 || raw.size() % 2 != 1)
        throw std::invalid_argument("invalid ABI string");
    raw.remove_prefix(1);
    Text out;
    out.reserve(raw.size() / 2);
    while (!raw.empty()) {
        unsigned char byte{};
        auto end = raw.data() + 2;
        auto result = std::from_chars(raw.data(), end, byte, 16);
        if (result.ec != std::errc{} || result.ptr != end)
            throw std::invalid_argument("invalid ABI string byte");
        out += static_cast<char>(byte);
        raw.remove_prefix(2);
    }
    // Explicit length lets embedded NUL bytes survive the call.
    if (!out.empty() && !MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, out.data(),
                                             static_cast<int>(out.size()), nullptr, 0))
        throw std::invalid_argument("invalid ABI UTF-8");
    return out;
}

template<class T>
T parseNumber(View text) {
    if (!text.empty() && text.size() <= 48) {
        T value{};
        auto last = text.data() + text.size();
        auto result = std::from_chars(text.data(), last, value);
        if (result.ec == std::errc{} && result.ptr == last && std::isfinite(value))
            return value;
    }
    throw std::invalid_argument("invalid ABI number");
}

template<class List>
List parseList(View text) {
    if (!text.starts_with('[') || !text.ends_with(']'))
        throw std::invalid_argument("invalid ABI array");
    text = text.substr(1, text.size() - 2);
    List values{};
    size_t count = 0;
    if (!text.empty()) {
        for (;;) {
            const size_t comma = text.find(',');
            auto value = parseNumber<typename List::value_type>(text.substr(0, comma));
            if constexpr (std::is_same_v<List, Dynamic>) {
                if (count >= 32) throw std::invalid_argument("ABI array too long");
                values.push_back(value);
            } else {
                if (count >= values.size()) throw std::invalid_argument("ABI extent mismatch");
                values[count] = value;
            }
            ++count;
            if (comma == View::npos) break;
            text.remove_prefix(comma + 1);
        }
    }
    if (count != values.size()) throw std::invalid_argument("ABI extent mismatch");
    return values;
}

inline Value parse(Kind kind, View text) {
    switch (kind) {
    case Kind::Boolean:
        if (text == "true") return true;
        if (text == "false") return false;
        break;
    case Kind::Int32: return parseNumber<int32_t>(text);
    case Kind::Single: return parseNumber<float>(text);
    case Kind::String: return parseString(text);
    case Kind::Vector: return parseList<Vec3>(text);
    case Kind::FixedArray: return parseList<Fixed>(text);
    case Kind::DynamicArray: return parseList<Dynamic>(text);
    }
    throw std::invalid_argument("invalid typed value");
}
} // namespace abi
