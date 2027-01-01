// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <fstream>
#include <limits>
#include <map>
#include <optional>
#include <sstream>
#include <string>
#include <string_view>
#include <type_traits>
#include <unordered_map>
#include <utility>
#include <variant>
#include <vector>

#include "nlohmann/json.hpp"

#include "x/cpp/base64/base64.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/indirect.h"
#include "x/cpp/strings/strings.h"
/// @brief general utilities for parsing configurations.
namespace x::json {

using nlohmann::json;

/// @brief counts the UTF-8 code points in a string, as a length rule does.
/// @param s the UTF-8 string to count.
/// @returns the number of code points in s.
[[nodiscard]] inline std::size_t code_points(const std::string_view s) noexcept {
    return std::ranges::count_if(s, [](const char c) {
        return (static_cast<unsigned char>(c) & 0xC0) != 0x80;
    });
}

/// @brief describes why text is not valid JSON, without the text itself, which can hold
/// a secret.
/// @param e the exception that json::parse threw.
/// @returns the reason, with the line and column of a syntax error and what the parser
/// expected there.
[[nodiscard]] inline std::string describe_parse_error(const json::exception &e) {
    const std::string_view what = e.what();
    // nlohmann gives the text it read only inside the message, after one of these.
    const auto start = std::min(what.find("; last read: '"), what.find(" parsing '"));
    if (start == std::string_view::npos) return std::string(what);
    std::string reason(what.substr(0, start));
    // The text can hold anything, so add only words from this list, never a slice.
    for (const std::string_view expected:
         {"'; expected string literal",
          "'; expected ':'",
          "'; expected '}'",
          "'; expected ']'",
          "'; expected end of input"})
        if (what.ends_with(expected)) return reason.append(expected.substr(1));
    return reason;
}

/// @brief the most containers inside one another that parse_shallow takes.
inline constexpr std::size_t MAX_NESTING = 256;

/// @returns whether JSON text nests deeper than MAX_NESTING.
[[nodiscard]] inline bool nests_too_deep(const std::string_view text) {
    std::size_t depth = 0;
    bool quoted = false;
    for (std::size_t i = 0; i < text.size(); i++) {
        const char c = text[i];
        if (quoted) {
            if (c == '\\')
                i++;
            else if (c == '"')
                quoted = false;
        } else if (c == '"')
            quoted = true;
        else if (c == '[' || c == '{') {
            if (++depth > MAX_NESTING) return true;
        } else if ((c == ']' || c == '}') && depth > 0)
            depth--;
    }
    return false;
}

/// @brief parses text from outside the cluster, such as the reply of a device. The
/// copy, comparison, and dump of a value recurse once per level, so the limit on
/// nesting bounds the stack that they use.
/// @param text the text to parse.
/// @returns the value, or VALIDATION when text is not JSON or nests deeper than
/// MAX_NESTING. The error does not quote the text, which can hold a secret.
[[nodiscard]] inline std::pair<json, errors::Error>
parse_shallow(const std::string_view text) {
    if (nests_too_deep(text))
        return {
            {},
            errors::Error(
                errors::VALIDATION,
                "nests deeper than " + std::to_string(MAX_NESTING) + " levels"
            )
        };
    try {
        return {json::parse(text), errors::NIL};
    } catch (const json::exception &e) {
        return {{}, errors::Error(errors::VALIDATION, describe_parse_error(e))};
    }
}

/// @brief writes JSON as text that keeps every string exact.
/// @param j the JSON to write.
/// @returns the text, or VALIDATION when a string in j is not valid UTF-8.
[[nodiscard]] inline std::pair<std::string, errors::Error> encode(const json &j) {
    try {
        return {j.dump(), errors::NIL};
    } catch (const json::type_error &e) {
        return {{}, errors::Error(errors::VALIDATION, e.what())};
    }
}

/// @brief writes JSON as text for display.
/// @param j the JSON to write.
/// @returns the text, with U+FFFD in place of bytes that are not valid UTF-8.
[[nodiscard]] inline std::string encode_display(const json &j) {
    return j.dump(-1, ' ', false, json::error_handler_t::replace);
}

/// @brief makes text valid UTF-8 for display.
/// @param text the text to convert.
/// @returns text, with U+FFFD in place of bytes that are not valid UTF-8.
[[nodiscard]] inline std::string display_text(const std::string &text) {
    if (strings::valid_utf8(text)) return text;
    return json::parse(encode_display(text)).get<std::string>();
}

/// @brief Type trait to detect std::vector types
template<typename T>
struct is_vector : std::false_type {
    using value_type = T;
};

template<typename T>
struct is_vector<std::vector<T>> : std::true_type {
    using value_type = T;
};

template<typename T>
inline constexpr bool is_vector_v = is_vector<T>::value;

/// @brief Type trait to detect a key type with a static parse from a string that
/// returns a pair of the key and an error, such as x::uuid::UUID.
template<typename K, typename = void>
struct is_string_parseable : std::false_type {};

template<typename K>
struct is_string_parseable<
    K,
    std::enable_if_t<std::is_same_v<
        decltype(K::parse(std::declval<const std::string &>())),
        std::pair<K, errors::Error>>>> : std::true_type {};

template<typename K>
inline constexpr bool is_string_parseable_v = is_string_parseable<K>::value;

/// @brief returns the JSON object key for a map key. Accepts strings, integers, and
/// types with a to_string member, such as x::uuid::UUID.
template<typename K>
std::string map_key(const K &key) {
    if constexpr (std::is_same_v<K, std::string>)
        return key;
    else if constexpr (std::is_integral_v<K>)
        return std::to_string(key);
    else
        return key.to_string();
}

/// @brief Type trait to detect std::map and std::unordered_map types with string,
/// numeric, or string-parseable keys
template<typename T>
struct is_map : std::false_type {
    using key_type = void;
    using value_type = T;
};

/// @brief the traits of a map with keys of type K and values of type V. JSON holds the
/// map when a string can encode K.
template<typename K, typename V>
struct map_traits : std::bool_constant<
                        std::is_same_v<K, std::string> || std::is_arithmetic_v<K> ||
                        is_string_parseable_v<K>> {
    using key_type = K;
    using value_type = V;
};

template<typename K, typename V>
struct is_map<std::map<K, V>> : map_traits<K, V> {};

template<typename K, typename V>
struct is_map<std::unordered_map<K, V>> : map_traits<K, V> {};

template<typename T>
inline constexpr bool is_map_v = is_map<T>::value;

/// @brief Type trait to detect std::optional types
template<typename T>
struct is_optional : std::false_type {
    using value_type = T;
};

template<typename T>
struct is_optional<std::optional<T>> : std::true_type {
    using value_type = T;
};

template<typename T>
inline constexpr bool is_optional_v = is_optional<T>::value;

/// @brief Type trait to detect x::mem::indirect types
template<typename T>
struct is_indirect : std::false_type {
    using value_type = T;
};

template<typename T>
struct is_indirect<x::mem::indirect<T>> : std::true_type {
    using value_type = T;
};

template<typename T>
inline constexpr bool is_indirect_v = is_indirect<T>::value;

/// @brief true for the integer types whose range the parser checks.
template<typename T>
inline constexpr bool is_ranged_integer_v = std::is_integral_v<T> &&
                                            !std::is_same_v<T, bool>;

/// @brief a utility class for improving the experience of parsing JSON-based
/// configurations.
class Parser {
    /// @brief the JSON configuration being parsed.
    json config;
    /// @brief noop means the parser should fail fast.
    bool noop = false;
    /// @brief true once a keyed lookup has reported a value that is not an object.
    bool shape_reported = false;

    /// @brief finds the value at path. Null reads as missing. Any other value that is
    /// not an object binds one error, so a type with only defaulted fields cannot
    /// accept malformed content.
    json::iterator find(const std::string &path) {
        if (!config.is_object() && !config.is_null() && !shape_reported) {
            shape_reported = true;
            field_err("", "expected an object");
        }
        return config.find(path);
    }

    Parser(
        json config,
        std::shared_ptr<std::vector<json>> errors,
        std::string path_prefix
    ):
        config(std::move(config)),
        path_prefix(std::move(path_prefix)),
        errors(std::move(errors)) {}

    /// @brief Core parsing logic - handles all type conversions in one place
    template<typename T>
    T parse_value(const std::string &path, const json &j);

    template<typename T>
    void range_err(const std::string &path) const {
        field_err(
            path,
            "must be between " + std::to_string(+std::numeric_limits<T>::min()) +
                " and " + std::to_string(+std::numeric_limits<T>::max())
        );
    }

    /// @returns whether j holds T after the truncation that get<T> applies.
    template<typename T>
    static bool fits(const json &j) {
        if (j.is_number_unsigned()) return std::in_range<T>(j.get<uint64_t>());
        if (j.is_number_integer()) return std::in_range<T>(j.get<int64_t>());
        const double v = std::trunc(j.get<double>());
        const double upper = std::ldexp(1.0, std::numeric_limits<T>::digits);
        return v >= (std::is_signed_v<T> ? -upper : 0.0) && v < upper;
    }

    enum class IntegerRead { VALID, NOT_A_NUMBER, OUT_OF_RANGE };

    /// @brief reads an integer from text as std::istream reads one, then checks that it
    /// fits T.
    template<typename T>
    static std::pair<T, IntegerRead> read_integer(const std::string &text) {
        long long wide = 0;
        if (std::istringstream wide_in(text); wide_in >> wide) {
            if (std::in_range<T>(wide))
                return {static_cast<T>(wide), IntegerRead::VALID};
            return {T(), IntegerRead::OUT_OF_RANGE};
        }
        // A failed read stores 0 when the text is not a number, else the limit it
        // passed.
        if (wide == 0) return {T(), IntegerRead::NOT_A_NUMBER};
        unsigned long long above = 0;
        if (std::istringstream above_in(text);
            wide > 0 && above_in >> above && std::in_range<T>(above))
            return {static_cast<T>(above), IntegerRead::VALID};
        return {T(), IntegerRead::OUT_OF_RANGE};
    }

    template<typename K>
    std::pair<K, bool>
    convert_key(const std::string &json_key, const std::string &path) {
        if constexpr (std::is_same_v<K, std::string>)
            return {json_key, true};
        else if constexpr (is_ranged_integer_v<K>) {
            const auto [map_key, read] = read_integer<K>(json_key);
            if (read == IntegerRead::VALID) return {map_key, true};
            if (read == IntegerRead::OUT_OF_RANGE)
                range_err<K>(path);
            else
                field_err(path, "Invalid numeric key: '" + json_key + "'");
            return {K{}, false};
        } else if constexpr (std::is_arithmetic_v<K>) {
            try {
                K map_key;
                if constexpr (std::is_integral_v<K>)
                    map_key = static_cast<K>(std::stoll(json_key));
                else
                    map_key = static_cast<K>(std::stod(json_key));
                return {map_key, true};
            } catch (const std::exception &) {
                field_err(path, "Invalid numeric key: '" + json_key + "'");
                return {K{}, false};
            }
        } else if constexpr (is_string_parseable_v<K>) {
            auto [map_key, err] = K::parse(json_key);
            if (err) {
                field_err(path, "Invalid key: '" + json_key + "'");
                return {K{}, false};
            }
            return {map_key, true};
        }
        return {K{}, false};
    }

    [[nodiscard]] static std::string
    join_path(const std::string &parent, const std::string &child) {
        return parent.empty() ? child : parent + "." + child;
    }

    /// @brief Wrapper for iterator-based access
    template<typename T>
    T get(const std::string &path, const nlohmann::json::iterator &iter) {
        return parse_value<T>(path, *iter);
    }

    /// @brief runs parser, and records a parse error as an error at the root.
    void parse_with_err_handling(const std::function<json()> &parser) {
        try {
            config = parser();
        } catch (const nlohmann::json::exception &e) {
            field_err("", describe_parse_error(e));
            noop = true;
        }
    }

public:
    /// @brief used for tracking the path of a child parser.
    const std::string path_prefix;
    /// @brief the current list of accumulated errors.
    std::shared_ptr<std::vector<json>> errors;

    /// @brief constructs a parser for accessing values on the given JSON
    /// configuration.
    explicit Parser(json config):
        config(std::move(config)), errors(std::make_shared<std::vector<json>>()) {}

    /// @brief constructs a parser for accessing values on the given stringified
    /// JSON configuration. If the string is not valid JSON, immediately binds an
    /// error to the parser.
    explicit Parser(const std::string &encoded):
        errors(std::make_shared<std::vector<json>>()) {
        parse_with_err_handling([&encoded] {
            if (encoded.empty()) return nlohmann::json::object();
            return nlohmann::json::parse(encoded);
        });
    }

    /// @brief constructs a parser from an input stream (e.g., file stream).
    /// If the stream content is not valid JSON, immediately binds an error
    /// to the parser.
    explicit Parser(std::istream &stream):
        errors(std::make_shared<std::vector<json>>()) {
        parse_with_err_handling([&stream] { return nlohmann::json::parse(stream); });
    }

    /// @brief constructs a parser that fails fast.
    Parser(): noop(true), errors(std::make_shared<std::vector<json>>()) {}

    /// @brief constructs an empty parser that fails fast when noop is true.
    explicit Parser(const bool noop):
        noop(noop), errors(std::make_shared<std::vector<json>>()) {}

    /// @brief parses the whole current value of the parser, such as a root value or the
    /// value of a child parser.
    /// @returns The parsed value of type T, or default-constructed T if parsing fails.
    template<typename T>
    T field() {
        if (noop) return T();
        return parse_value<T>("", config);
    }

    /// @brief gets the field at the given path. Works for scalars, vectors, and maps.
    /// If the field is not found, accumulates an error in the builder.
    /// Special case: if T is std::optional<U>, missing fields return std::nullopt
    /// without error.
    /// Special case: if T is x::mem::indirect<U>, missing fields return empty indirect
    /// (nullptr) without error.
    /// Special case: if path is empty string "", parses the root value (same as
    /// field<T>()).
    /// @param path The JSON path to the field.
    /// @returns The value at the given path, or a default-constructed T if not found.
    template<typename T>
    T field(const std::string &path) {
        if (noop) return T();
        if (path.empty()) return field<T>();
        const auto iter = find(path);
        if (iter == config.end()) {
            if constexpr (is_optional_v<T>) return std::nullopt;
            if constexpr (is_indirect_v<T>) return nullptr;
            field_err(path, "This field is required");
            return T();
        }
        return get<T>(path, iter);
    }

    /// @brief pulls the value at the given path like field, and also accumulates an
    /// error when the value is the zero value of T, such as an empty string, an empty
    /// vector, or 0.
    /// @param path The JSON path to the field.
    /// @returns The value at the given path, or a default-constructed T if not found.
    template<typename T>
    T required_field(const std::string &path) {
        if (noop) return T();
        const auto iter = find(path);
        if (iter == config.end()) return field<T>(path);
        const auto before = this->errors == nullptr ? 0 : this->errors->size();
        T value = get<T>(path, iter);
        const bool parsed = this->errors == nullptr || this->errors->size() == before;
        bool zero = false;
        if constexpr (requires { value.empty(); })
            zero = value.empty();
        else
            zero = value == T();
        if (parsed && zero) field_err(path, "This field is required");
        return value;
    }

    /// @brief attempts to pull the value at the provided path. If that path is not
    /// found, returns the default. Works for scalars, vectors, and maps.
    /// It still accumulates an error if the path is found but the value is not of the
    /// expected type.
    /// @param path The JSON path to the value.
    /// @param default_value The default value to return if the path is not found or
    /// null.
    /// @returns The value at the path, or default_value if not found or null.
    template<typename T>
    T field(const std::string &path, const T &default_value) {
        if (noop) return default_value;

        const auto iter = find(path);
        if (iter == config.end() || iter->is_null()) return default_value;
        return get<T>(path, iter);
    }

    /// @brief gets a field by trying multiple paths in order until one is found.
    /// @param paths The paths to try in order.
    /// @returns The value at the first found path, or default-constructed T if none
    /// found.
    template<typename T>
    T field(const std::vector<std::string> &paths) {
        if (noop) return T();
        if (paths.empty()) {
            field_err("", "No paths provided");
            return T();
        }

        for (const auto &path: paths) {
            if (const auto iter = find(path); iter != config.end())
                return get<T>(path, iter);
        }

        field_err(paths[0], "this field is required");
        return T();
    }

    /// @brief gets a field by trying multiple paths, with a default fallback.
    /// @param paths The paths to try in order.
    /// @param default_value The default value if no paths are found.
    /// @returns The value at the first found path, or default_value if none found.
    template<typename T>
    T field(const std::vector<std::string> &paths, const T &default_value) {
        if (noop) return default_value;
        if (paths.empty()) return default_value;

        for (const auto &path: paths) {
            if (const auto iter = find(path); iter != config.end())
                return get<T>(path, iter);
        }

        return default_value;
    }

    /// @brief gets the field at the given path and creates a new parser just for
    /// that field. The field must be an object or an array. If the field is not of
    /// the expected type, or if the field is not found, accumulates an error in the
    /// parser.
    /// @param path The JSON path to the field.
    [[nodiscard]] Parser child(const std::string &path) const {
        if (noop) return {};
        const auto iter = config.find(path);
        if (iter == config.end()) {
            field_err(path, "this field is required");
            return {};
        }
        if (!iter->is_object() && !iter->is_array()) {
            field_err(path, "expected an object or array");
            return {};
        }
        return {*iter, errors, path_prefix + path + "."};
    }

    /// @brief gets the field at the given path and creates a new parser for that field,
    /// returning a noop parser if the field does not exist. Unlike child(), this method
    /// does not accumulate an error when the field is missing.
    /// @param path The JSON path to the field.
    /// @returns A parser for the child field, or a noop parser if not found.
    [[nodiscard]] Parser optional_child(const std::string &path) const {
        if (noop) return {};
        const auto iter = config.find(path);
        if (iter == config.end()) return {};
        if (!iter->is_object() && !iter->is_array()) {
            field_err(path, "expected an object or array");
            return {};
        }
        return {*iter, errors, path_prefix + path + "."};
    }

    /// @brief checks whether a field exists at the given path.
    /// @param path The JSON path to check.
    /// @returns true if the field exists, false otherwise (including if parser is
    /// noop).
    [[nodiscard]] bool has(const std::string &path) const {
        if (noop) return false;
        const auto iter = config.find(path);
        return iter != config.end();
    }

    /// @brief Iterates over an array at the given path, executing a function for
    /// each element. If the path does not point to an array, logs an error.
    /// @param path The JSON path to the array.
    /// @param func The function to execute for each element of the array. It should
    /// take a Parser as its argument.
    void
    iter(const std::string &path, const std::function<void(Parser &)> &func) const {
        if (noop) return;
        const auto iter = config.find(path);
        if (iter == config.end()) {
            field_err(path, "this field is required");
            return;
        }
        if (!iter->is_array()) {
            field_err(path, "expected an array");
            return;
        }
        for (size_t i = 0; i < iter->size(); ++i) {
            const auto child_path = path_prefix + path + "." + std::to_string(i) + ".";
            Parser childParser((*iter)[i], errors, child_path);
            func(childParser);
        }
    }

    /// @brief Maps over an array at the given path, executing a function for each
    /// element and collecting the results into a vector. If the path does not point
    /// to an array, logs an error and returns an empty vector.
    /// @param path The JSON path to the array.
    /// @param func The function to execute for each element of the array. It should
    /// take a Parser as its argument and return a value of type T.
    /// @return A vector containing the results of applying func to each element.
    template<typename T>
    [[nodiscard]] std::vector<T>
    map(const std::string &path,
        const std::function<std::pair<T, bool>(Parser &)> &func) const {
        if (noop) return {};
        const auto iter = config.find(path);
        if (iter == config.end()) {
            field_err(path, "this field is required");
            return {};
        }
        if (!iter->is_array()) {
            field_err(path, "expected an array");
            return {};
        }
        std::vector<T> results;
        results.reserve(iter->size());
        for (size_t i = 0; i < iter->size(); ++i) {
            const auto child_path = path_prefix + path + "." + std::to_string(i) + ".";
            Parser childParser((*iter)[i], errors, child_path);
            auto [res, ok] = func(childParser);
            if (ok) results.push_back(std::move(res));
        }
        return results;
    }

    /// @brief gets a map whose values are parsed by a function. Two keys that read as
    /// the same K hold one entry, the last. If T is std::optional, a missing or null
    /// field returns std::nullopt without an error.
    /// @param path The JSON path to the object.
    /// @param parse_item The function that parses a value from its own parser.
    template<typename T, typename ParseItem>
    [[nodiscard]] T map_field(const std::string &path, const ParseItem &parse_item) {
        if (noop) return T();
        if constexpr (is_optional_v<T>) {
            const auto iter = config.find(path);
            if (iter == config.end() || iter->is_null()) return std::nullopt;
            return map_field<typename is_optional<T>::value_type>(path, parse_item);
        } else {
            T result;
            const auto items = field<json>(path);
            if (!has(path)) return result;
            if (!items.is_object()) {
                field_err(path, "expected an object");
                return result;
            }
            const Parser values(items, errors, path_prefix + path + ".");
            for (const auto &[json_key, _]: items.items()) {
                const auto item_path = join_path(path, json_key);
                const auto [key, ok] = convert_key<typename is_map<T>::key_type>(
                    json_key,
                    item_path
                );
                if (ok) result[key] = parse_item(values.child(json_key));
            }
            return result;
        }
    }

    /// @brief gets a map whose values are parsed by a function, with a fallback for a
    /// missing or null field.
    /// @param path The JSON path to the object.
    /// @param parse_item The function that parses a value from its own parser.
    /// @param default_value The value of a missing or null field.
    template<typename T, typename ParseItem>
    [[nodiscard]] T map_field(
        const std::string &path,
        const ParseItem &parse_item,
        const T &default_value
    ) {
        if (noop) return default_value;
        const auto iter = config.find(path);
        if (iter == config.end() || iter->is_null()) return default_value;
        return map_field<T>(path, parse_item);
    }

    /// @brief binds a new error to the field at the given path, using the data from
    /// a errors::Error. The type prefix is omitted: error() re-wraps the accumulated
    /// messages in a validation error, which would otherwise double the prefix.
    /// @param path The JSON path to the field.
    /// @param err The error whose data will be used.
    void field_err(const std::string &path, const errors::Error &err) const {
        this->field_err(path, err.data());
    }

    /// @brief binds a new error to the field at the given path.
    /// @param path The JSON path to the field.
    /// @param message The error message to bind.
    void field_err(const std::string &path, const std::string &message) const {
        if (this->noop || this->errors == nullptr) return;
        auto full_path = path_prefix + path;
        // A child's own path is its prefix without the separator.
        if (path.empty() && full_path.ends_with('.')) full_path.pop_back();
        this->errors->push_back({{"path", full_path}, {"message", message}});
    }

    /// @returns true if an error is bound to the field at the given path.
    [[nodiscard]] bool field_has_err(const std::string &path) const {
        if (this->errors == nullptr) return false;
        const auto full_path = path_prefix + path;
        return std::ranges::any_of(*this->errors, [&](const json &err) {
            return err["path"] == full_path;
        });
    }

    /// @returns true if the parser has accumulated no errors. A noop parser is never
    /// ok.
    [[nodiscard]] bool ok() const {
        if (this->noop) return false;
        return this->errors == nullptr || this->errors->empty();
    }

    /// @returns the parser's errors as a JSON object of the form {"errors":
    /// [ACCUMULATED_ERRORS]}.
    [[nodiscard]] json error_json() const {
        json err;
        err["errors"] = *errors;
        return err;
    }

    /// @brief converts the parser's accumulated errors into a errors::Error.
    /// @returns errors::NIL if no errors, a simple validation error if there's a
    /// single error with an empty path, or a validation error containing all errors as
    /// JSON.
    [[nodiscard]] errors::Error error() const {
        if (this->errors->empty()) return errors::NIL;
        if (this->errors->size() == 1) {
            const auto &err = this->errors->at(0);
            if (err["path"].get<std::string>().empty())
                return errors::Error{
                    errors::VALIDATION,
                    err["message"].get<std::string>()
                };
        }
        return errors::Error{errors::VALIDATION, error_json().dump()};
    }

    /// @returns the underlying JSON configuration being parsed.
    [[nodiscard]] json get_json() const { return config; }

    /// @brief creates a parser from a file at the given path
    /// @param path The path to the JSON configuration file
    /// @return A parser for the configuration file
    static Parser from_file_path(const std::string &path) {
        std::ifstream file(path);
        if (!file.is_open()) {
            Parser p(false);
            p.field_err("", "failed to open file: " + path);
            return p;
        }
        return Parser(file);
    }
};

template<typename T, typename = void>
struct has_static_parse : std::false_type {};

template<typename T>
struct has_static_parse<
    T,
    std::enable_if_t<std::is_same_v<T, decltype(T::parse(std::declval<Parser>()))>>>
    : std::true_type {};

template<typename T>
inline constexpr bool has_static_parse_v = has_static_parse<T>::value;

template<typename T>
inline constexpr bool
    is_parser_constructible_v = std::is_constructible_v<T, Parser> ||
                                std::is_constructible_v<T, Parser &> ||
                                std::is_constructible_v<T, const Parser &> ||
                                std::is_constructible_v<T, Parser &&>;

template<typename T>
inline constexpr bool is_json_type_v = std::is_same_v<std::decay_t<T>, json>;

template<typename T>
inline constexpr bool is_parseable_v = !is_json_type_v<T> &&
                                       (is_parser_constructible_v<T> ||
                                        has_static_parse_v<T>);

template<typename T>
T Parser::parse_value(const std::string &path, const json &j) {
    // Handle std::monostate - just return default constructed monostate
    if constexpr (std::is_same_v<T, std::monostate>) {
        return std::monostate{};
    } else if constexpr (is_optional_v<T>) {
        if (j.is_null()) return std::nullopt;
        using U = is_optional<T>::value_type;
        return std::make_optional(parse_value<U>(path, j));
    } else if constexpr (is_indirect_v<T>) {
        using U = is_indirect<T>::value_type;
        return x::mem::indirect<U>(parse_value<U>(path, j));
    } else if constexpr (is_map_v<T>) {
        using K = is_map<T>::key_type;
        using V = is_map<T>::value_type;
        if (!j.is_object()) {
            field_err(path, "expected an object");
            return T();
        }
        T map_result;
        for (const auto &[json_key, value]: j.items()) {
            const auto child_path = join_path(path, json_key);
            auto [map_key, ok] = convert_key<K>(json_key, child_path);
            if (!ok) continue;
            map_result[map_key] = parse_value<V>(child_path, value);
        }
        return map_result;
    } else if constexpr (std::is_same_v<T, std::vector<std::uint8_t>>) {
        if (!j.is_string()) {
            field_err(path, "expected a base64 string");
            return T();
        }
        const auto [decoded, err] = base64::decode_strict(j.get<std::string>());
        if (err) {
            field_err(path, "expected padded, canonical base64");
            return T();
        }
        return T(decoded.begin(), decoded.end());
    } else if constexpr (is_vector_v<T>) {
        using U = is_vector<T>::value_type;
        if (!j.is_array()) {
            field_err(path, "expected an array");
            return T();
        }
        std::vector<U> values;
        values.reserve(j.size());
        for (size_t i = 0; i < j.size(); ++i) {
            const auto child_path = join_path(path, std::to_string(i));
            values.push_back(parse_value<U>(child_path, j[i]));
        }
        return values;
    } else if constexpr (is_parseable_v<T>) {
        const auto child_prefix = path.empty() ? path_prefix : path_prefix + path + ".";
        Parser child_parser(j, errors, child_prefix);
        if constexpr (is_parser_constructible_v<T>) {
            if (!j.is_object() && !j.is_array()) {
                field_err(path, "expected an object or array");
                return T();
            }
            return T(child_parser);
        } else
            return T::parse(child_parser);
    } else {
        try {
            if constexpr (is_ranged_integer_v<T>) {
                if (j.is_string()) {
                    const auto text = j.get<std::string>();
                    const auto [value, read] = read_integer<T>(text);
                    if (read == IntegerRead::NOT_A_NUMBER)
                        field_err(path, "expected a number, got '" + text + "'");
                    else if (read == IntegerRead::OUT_OF_RANGE)
                        range_err<T>(path);
                    return value;
                }
                if (j.is_number() && !fits<T>(j)) {
                    range_err<T>(path);
                    return T();
                }
            } else if constexpr (std::is_arithmetic_v<T>) {
                if (j.is_string()) {
                    T value;
                    std::istringstream iss(j.get<std::string>());
                    if (!(iss >> value)) {
                        field_err(
                            path,
                            "expected a number, got '" + j.get<std::string>() + "'"
                        );
                        return T();
                    }
                    return value;
                }
            }
            return j.get<T>();
        } catch (const nlohmann::json::type_error &e) {
            field_err(path, std::string(e.what()).substr(32));
            return T();
        }
    }
}

/// @brief Type trait to detect if a type has a to_json() method
template<typename T, typename = void>
struct has_to_json : std::false_type {};

template<typename T>
struct has_to_json<T, std::void_t<decltype(std::declval<T>().to_json())>>
    : std::true_type {};

template<typename T>
inline constexpr bool has_to_json_v = has_to_json<T>::value;

/// @brief Converts a value to JSON. A value with a to_json() method has it called, a
/// std::monostate becomes null, bytes become standard, padded base64, and any other
/// value is assigned directly.
template<typename T>
json to_json(const T &value) {
    if constexpr (std::is_same_v<T, std::monostate>)
        return nullptr;
    else if constexpr (std::is_same_v<T, std::vector<std::uint8_t>>)
        return base64::encode(std::string(value.begin(), value.end()));
    else if constexpr (has_to_json_v<T>)
        return value.to_json();
    else
        return value;
}

/// @brief Converts a container of items to a JSON array, converting each item with
/// to_json.
/// @param items The container to convert.
/// @returns A JSON array containing the serialized items.
template<typename Container>
json to_array(const Container &items) {
    auto arr = json::array();
    for (const auto &item: items)
        arr.push_back(to_json(item));
    return arr;
}

/// @brief binds "must be unique" at path.i.key to each item i whose key an earlier
/// item holds.
/// @param parser the parser to bind the errors to.
/// @param path the path of the list.
/// @param key the name of the key field of an item.
/// @param items the items to check.
/// @param key_of returns the key of an item.
template<typename T, typename KeyOf>
void check_unique(
    const Parser &parser,
    const std::string &path,
    const std::string &key,
    const std::vector<T> &items,
    KeyOf key_of
) {
    for (std::size_t i = 1; i < items.size(); i++)
        for (std::size_t j = 0; j < i; j++)
            if (key_of(items[j]) == key_of(items[i])) {
                parser.field_err(
                    path + "." + std::to_string(i) + "." + key,
                    "must be unique"
                );
                break;
            }
}

/// @brief binds "must be greater than the item before it" at path.i.key, or at path.i
/// when key is empty, to each item i after the first whose key is not greater than
/// the key of item i-1.
/// @param parser the parser to bind the errors to.
/// @param path the path of the list.
/// @param key the name of the compared field of an item, or empty for the item itself.
/// @param items the items to check.
/// @param key_of returns the compared value of an item.
template<typename T, typename KeyOf>
void check_increasing(
    const Parser &parser,
    const std::string &path,
    const std::string &key,
    const std::vector<T> &items,
    KeyOf key_of
) {
    for (std::size_t i = 1; i < items.size(); i++) {
        if (key_of(items[i - 1]) < key_of(items[i])) continue;
        auto item_path = path + "." + std::to_string(i);
        if (!key.empty()) item_path += "." + key;
        parser.field_err(item_path, "must be greater than the item before it");
    }
}

/// @brief binds message at path when one read holds more than limit samples. A read
/// holds floor(sample_rate / stream_rate) samples of each item that counted accepts,
/// or of one item when none does. It binds nothing while stream_rate is not positive.
/// @param parser the parser to bind the error to.
/// @param path the path of the sample rate field.
/// @param sample_rate the sample rate, in Hz.
/// @param stream_rate the stream rate, in Hz.
/// @param items the items that a read samples.
/// @param counted returns true for an item that a read samples.
/// @param limit the most samples that one read may hold.
/// @param message the error message.
template<typename T, typename Counted>
void check_samples_per_read(
    const Parser &parser,
    const std::string &path,
    const double sample_rate,
    const double stream_rate,
    const std::vector<T> &items,
    Counted counted,
    const std::int64_t limit,
    const std::string &message
) {
    if (stream_rate <= 0) return;
    const auto n = std::count_if(items.begin(), items.end(), counted);
    const double samples = std::floor(sample_rate / stream_rate) *
                           static_cast<double>(std::max<std::ptrdiff_t>(n, 1));
    if (!(samples <= static_cast<double>(limit))) parser.field_err(path, message);
}

/// @brief binds the error that error_of returns for each item i of items at path.i,
/// skipping an item that already holds an error.
/// @param parser the parser to bind the errors to.
/// @param path the path of the list or array.
/// @param items the items to check.
/// @param error_of returns the error message of an item, or nullptr if it is valid.
template<typename Items, typename ErrorOf>
void check_items(
    const Parser &parser,
    const std::string &path,
    const Items &items,
    ErrorOf error_of
) {
    std::size_t i = 0;
    for (const auto &item: items) {
        const auto item_path = path + "." + std::to_string(i++);
        if (parser.field_has_err(item_path)) continue;
        if (const char *message = error_of(item); message != nullptr)
            parser.field_err(item_path, message);
    }
}

/// @brief binds the error that error_of returns for each item of the map items at
/// path.key. It skips the map when any of its keys or values failed to parse, since
/// parse binds those errors at the raw JSON key.
/// @param parser the parser to bind the errors to.
/// @param path the path of the map.
/// @param items the map to check.
/// @param error_of returns the error message of an item, or nullptr if it is valid.
template<typename K, typename V, typename ErrorOf>
void check_items(
    const Parser &parser,
    const std::string &path,
    const std::unordered_map<K, V> &items,
    ErrorOf error_of
) {
    const auto prefix = parser.path_prefix + path + ".";
    if (parser.errors != nullptr &&
        std::ranges::any_of(*parser.errors, [&](const json &err) {
            return err["path"].get<std::string>().starts_with(prefix);
        }))
        return;
    for (const auto &[key, item]: items) {
        const char *message = error_of(item);
        if (message == nullptr) continue;
        if constexpr (std::is_same_v<K, std::string>)
            parser.field_err(path + "." + key, message);
        else if constexpr (std::is_integral_v<K>)
            parser.field_err(path + "." + std::to_string(key), message);
        else
            parser.field_err(path + "." + key.to_string(), message);
    }
}

}
