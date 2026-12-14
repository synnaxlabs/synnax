// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <charconv>
#include <concepts>
#include <cstdlib>
#include <filesystem>
#include <optional>
#include <sstream>
#include <stdexcept>
#include <string>
#include <system_error>
#include <type_traits>
#include <vector>

#include "absl/log/log.h"

#include "x/cpp/caseconv/caseconv.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/strings/strings.h"

namespace x::env {
class Parser {
    /// @brief the environment variable prefix.
    std::string prefix;

    static constexpr auto BOOL_ERR = "must be true, false, yes, no, 1, or 0";

    template<typename T>
    static T convert_value(const std::string &value) {
        if constexpr (std::is_same_v<T, bool>) {
            const auto parsed = strings::parse_bool(value);
            if (!parsed) throw std::invalid_argument(BOOL_ERR);
            return *parsed;
        } else if constexpr (std::is_same_v<T, std::string>) {
            return value;
        } else if constexpr (std::is_floating_point_v<T>) {
            std::size_t end = 0;
            const auto parsed = std::stold(value, &end);
            while (end < value.size() &&
                   std::isspace(static_cast<unsigned char>(value[end])))
                ++end;
            if (end != value.size())
                throw std::invalid_argument("value is not a number");
            return static_cast<T>(parsed);
        } else if constexpr (std::is_integral_v<T>) {
            T parsed{};
            const char *end = value.data() + value.size();
            const auto [ptr, ec] = std::from_chars(value.data(), end, parsed);
            if (ec != std::errc{} || ptr != end)
                throw std::invalid_argument("value is not an integer in range");
            return parsed;
        } else {
            throw std::runtime_error("Unsupported type");
        }
    }

public:
    /// @brief any errors encountered during parsing.
    std::vector<errors::Error> errors;

    explicit Parser(std::string prefix = ""): prefix(std::move(prefix)) {
        if (!this->prefix.empty() && this->prefix.back() != '_') this->prefix += '_';
    }

    template<typename T>
    T field(const std::string &name, const T &default_value) {
        auto screaming_name = caseconv::snake_to_scream(this->prefix + name);
        const char *value = std::getenv(screaming_name.c_str());
        if (value == nullptr) return default_value;
        if constexpr (std::is_same_v<T, bool>)
            if (strings::trim(value).empty()) return default_value;

        VLOG(1) << "Loaded " << screaming_name << " from environment variable.";
        try {
            return convert_value<T>(std::string(value));
        } catch (const std::exception &e) {
            LOG(WARNING) << "Failed to convert environment variable " << screaming_name
                         << " to type " << typeid(T).name() << ": " << e.what();
            this->field_err(
                name,
                std::string("failed to convert ") + screaming_name + ": " + e.what()
            );
            return default_value;
        }
    }

    /// @brief parses an optional field, so a caller can tell an unset variable from one
    /// set to the default. A bool must be true, false, yes, no, 1, or 0 in any case;
    /// any other value binds a field error, and an empty one is unset.
    /// @returns default_value when the variable is unset or its value is invalid.
    template<typename O>
        requires std::same_as<O, std::optional<typename O::value_type>>
    O field(const std::string &name, const O &default_value) {
        const auto screaming_name = caseconv::snake_to_scream(this->prefix + name);
        const char *value = std::getenv(screaming_name.c_str());
        if (value == nullptr) return default_value;
        using T = O::value_type;
        if constexpr (std::is_same_v<T, bool>) {
            if (strings::trim(value).empty()) return default_value;
            const auto parsed = strings::parse_bool(value);
            if (parsed) return parsed;
            this->field_err(name, screaming_name + " " + BOOL_ERR);
            return default_value;
        } else
            return this->field<T>(name, T{});
    }

    /// @brief binds an error to the given field name.
    void field_err(const std::string &name, const std::string &message) {
        this->errors.emplace_back(errors::VALIDATION, name + ": " + message);
    }

    /// @brief binds an error to the given field name from an existing error.
    void field_err(const std::string &name, const errors::Error &err) {
        this->field_err(name, err.data());
    }

    /// @returns true if no errors have been accumulated.
    [[nodiscard]] bool ok() const { return this->errors.empty(); }

    /// @brief returns the first error encountered during parsing, or NIL.
    [[nodiscard]] errors::Error error() const {
        if (this->errors.empty()) return errors::NIL;
        return this->errors.at(0);
    }
};

template<typename T>
T load(const std::string &name, const T &default_value) {
    static Parser default_parser;
    return default_parser.field(name, default_value);
}

inline int set(const std::string &name, const std::string &value) {
#ifdef _WIN32
    return _putenv_s(name.c_str(), value.c_str());
#else
    return setenv(name.c_str(), value.c_str(), 1);
#endif
}

inline int unset(const std::string &name) {
#ifdef _WIN32
    return _putenv_s(name.c_str(), "");
#else
    return unsetenv(name.c_str());
#endif
}

/// @brief sets the KEY=VALUE pairs in the file at path into the process environment.
/// A variable the environment already holds is kept, so the environment overrides the
/// file. A file that does not exist is not an error. Blank lines, lines starting with
/// '#', and lines with no '=' are ignored, matching how a service manager reads the
/// same file.
inline errors::Error load_file(const std::string &path) {
    if (std::error_code ec; !std::filesystem::exists(path, ec)) return errors::NIL;
    auto [content, err] = fs::read_file(path);
    if (err) return err;
    std::istringstream lines(content);
    std::string line;
    while (std::getline(lines, line)) {
        const std::string entry(strings::trim(line));
        if (entry.empty() || entry.front() == '#') continue;
        const auto eq = entry.find('=');
        if (eq == std::string::npos) continue;
        const std::string name(strings::trim(entry.substr(0, eq)));
        if (name.empty() || std::getenv(name.c_str()) != nullptr) continue;
        const auto value = strings::unquote(
            std::string(strings::trim(entry.substr(eq + 1)))
        );
        if (set(name, value) != 0)
            return errors::Error("failed to set " + name + " from " + path);
        VLOG(1) << "Loaded " << name << " from " << path;
    }
    return errors::NIL;
}
}
