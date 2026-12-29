// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <charconv>
#include <concepts>
#include <limits>
#include <optional>
#include <set>
#include <stdexcept>
#include <string>
#include <system_error>
#include <type_traits>
#include <utility>
#include <vector>

#include "x/cpp/caseconv/caseconv.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"

namespace x::args {
/// @brief Parser provides a simple command-line argument parsing utility that
/// supports required arguments, optional arguments with default values, and flags.
///
/// The Parser supports four main types of arguments:
/// 1. Required arguments: Must be provided in the command line
/// 2. Optional arguments: Can have default values if not provided
/// 3. Flags: Boolean values that are true if present, false if not
/// 4. Toggles: Flags that also take a value with an equals sign, as in --name=false
///
/// Arguments can be specified in two formats:
/// - Long form: --argument-name=value or --argument-name value
/// - Short form, for a name of one letter only: -a=value or -a value
///
/// A name in snake case is converted to kebab case: my_arg -> --my-arg.
///
/// You're required to specify both the short and long form for an argument. So you
/// need to do p.flag("--arm", "-a") to match "-a" as well as "--arm". "--arm" won't
/// auto-match "-a".
///
/// Example usage:
/// @code
/// int main(int argc, char* argv[]) {
///     args::Parser parser(argc, argv);
///
///     // Required argument
///     auto name = parser.field<std::string>("name");
///
///     // Optional argument with default
///     auto count = parser.field<int>("count", 10);
///
///     // Flag
///     auto verbose = parser.flag("verbose", "v");
///
///     if (parser.error()) {
///         std::cerr << parser.error().message() << std::endl;
///         return 1;
///     }
/// }
/// @endcode
class Parser {
    struct ArgVariants {
        std::string single_dash;
        std::string double_dash;
    };

    static ArgVariants normalize_arg_name(const std::string &name) {
        if (name.empty()) return {"", ""};
        std::string stripped = name;
        if (name[0] == '-')
            stripped = name.substr(name[0] == '-' && name[1] == '-' ? 2 : 1);

        const std::string kebab = caseconv::snake_to_kebab(stripped);
        const bool letter = kebab.size() == 1 && kebab != "-";
        return {letter ? "-" + kebab : "", "--" + kebab};
    }

    static bool matches_arg(const std::string &arg, const ArgVariants &norm) {
        if (arg.empty()) return false;
        return arg == norm.single_dash || arg == norm.double_dash;
    }

    /// @brief adds the names to the ones that reject_unread accepts. It writes nothing
    /// for a name it has, so threads can read the same names at once after the first
    /// read of each.
    template<typename... Args>
    static void record(std::set<std::string> &read, const Args &...names) {
        for (const auto &name: {names...}) {
            const auto dashed = normalize_arg_name(name).double_dash;
            if (!read.contains(dashed)) read.insert(dashed);
        }
    }

    std::set<std::string> read_fields;
    std::set<std::string> read_flags;
    std::set<std::string> read_toggles;
    size_t read_positions = 1;

    template<typename... Args>
    std::pair<std::string, bool> find_arg(const Args &...names) {
        record(this->read_fields, names...);
        std::pair<std::string, bool> last_found = {"", false};
        for (size_t i = 0; i < this->argv.size(); i++) {
            const std::string &arg = this->argv[i];
            for (const auto &name: {names...}) {
                auto norm = normalize_arg_name(name);
                if (arg.starts_with(norm.double_dash + "=") ||
                    (!norm.single_dash.empty() &&
                     arg.starts_with(norm.single_dash + "="))) {
                    last_found = {arg.substr(arg.find('=') + 1), true};
                    continue;
                }
                if (matches_arg(arg, norm) && i + 1 < this->argv.size()) {
                    last_found = {this->argv[i + 1], true};
                }
            }
        }
        return last_found;
    }

    static std::vector<std::string> split_by_comma(const std::string &str) {
        std::vector<std::string> result;
        std::string current;
        for (const char c: str) {
            if (c == ',') {
                if (!current.empty()) {
                    result.push_back(current);
                    current.clear();
                }
            } else
                current += c;
        }
        if (!current.empty()) result.push_back(current);
        return result;
    }

    enum class IntegerRead { VALID, NOT_A_NUMBER, OUT_OF_RANGE };

    /// @brief reads all of text as a base-10 integer, then checks that it fits T.
    template<std::integral T>
    static std::pair<T, IntegerRead> read_integer(const std::string &text) {
        const char *begin = text.data();
        const char *end = begin + text.size();
        long long wide = 0;
        const auto [ptr, ec] = std::from_chars(begin, end, wide);
        if (ec == std::errc{} && ptr == end) {
            if (std::in_range<T>(wide))
                return {static_cast<T>(wide), IntegerRead::VALID};
            return {T(), IntegerRead::OUT_OF_RANGE};
        }
        if (ec != std::errc::result_out_of_range || ptr != end)
            return {T(), IntegerRead::NOT_A_NUMBER};
        unsigned long long uwide = 0;
        const auto [uptr, uec] = std::from_chars(begin, end, uwide);
        if (uec == std::errc{} && uptr == end && std::in_range<T>(uwide))
            return {static_cast<T>(uwide), IntegerRead::VALID};
        return {T(), IntegerRead::OUT_OF_RANGE};
    }

    /// @brief reads all of text as a floating-point number.
    /// @throws std::invalid_argument when text holds anything after the number.
    template<std::floating_point T>
    static T read_float(const std::string &text) {
        std::size_t pos = 0;
        const long double parsed = std::stold(text, &pos);
        if (pos != text.size())
            throw std::invalid_argument("trailing text after number");
        return static_cast<T>(parsed);
    }

    /// @brief parses value as an integer of type T, and binds an error to name when
    /// value is not one or does not fit T.
    /// @returns the integer, and whether value held one that fits T.
    template<std::integral T>
    std::pair<T, bool> parse_integer(
        const std::string &value,
        const std::string &name,
        const char *error_msg
    ) {
        const auto [parsed, read] = read_integer<T>(value);
        if (read == IntegerRead::OUT_OF_RANGE)
            this->field_err(
                name,
                "must be between " + std::to_string(+std::numeric_limits<T>::min()) +
                    " and " + std::to_string(+std::numeric_limits<T>::max())
            );
        else if (read == IntegerRead::NOT_A_NUMBER)
            this->field_err(name, error_msg);
        return {parsed, read == IntegerRead::VALID};
    }

    template<typename T>
    T parse_value(
        const std::string &value,
        const std::string &name,
        const char *error_msg
    ) {
        try {
            if constexpr (std::is_same_v<T, std::string>)
                return value;
            else if constexpr (std::is_same_v<T, std::vector<std::string>>)
                return split_by_comma(value);
            else if constexpr (std::is_floating_point_v<T>)
                return read_float<T>(value);
            else if constexpr (std::is_integral_v<T> && !std::is_same_v<T, bool>)
                return parse_integer<T>(value, name, error_msg).first;
            else if constexpr (std::is_same_v<T, bool>) {
                const auto parsed = strings::parse_bool(value);
                if (!parsed)
                    this->field_err(name, "must be true, false, yes, no, 1, or 0");
                return parsed.value_or(false);
            } else if constexpr (std::is_same_v<T, const char *>)
                return value.c_str();
            else if constexpr (std::is_same_v<T, std::vector<int>>) {
                const auto strings = split_by_comma(value);
                std::vector<int> result;
                result.reserve(strings.size());
                for (const auto &s: strings) {
                    const auto [parsed, ok] = parse_integer<int>(s, name, error_msg);
                    if (!ok) return {};
                    result.push_back(parsed);
                }
                return result;
            } else if constexpr (std::is_same_v<T, std::vector<double>>) {
                const auto strings = split_by_comma(value);
                std::vector<double> result;
                result.reserve(strings.size());
                for (const auto &s: strings)
                    result.push_back(read_float<double>(s));
                return result;
            }

            this->field_err(name, "Unsupported type");
            return T();
        } catch (const std::exception &) {
            this->field_err(name, error_msg);
            return T();
        }
    }

    template<typename T>
    T handle_required(const std::string &name, const char *error_msg) {
        const auto [value, found] = find_arg(name);
        if (!found) {
            this->field_err(name, "required argument not found");
            return T();
        }
        return parse_value<T>(value, name, error_msg);
    }

    template<typename... Args>
    bool has_arg(const Args &...names) {
        record(this->read_flags, names...);
        for (const auto &arg: this->argv) {
            for (const auto &name: {names...}) {
                if (matches_arg(arg, normalize_arg_name(name))) return true;
            }
        }
        return false;
    }

public:
    /// @brief the command line arguments.
    std::vector<std::string> argv;
    /// @brief any errors encountered during parsing.
    std::vector<errors::Error> errors;

    Parser() = default;

    /// @brief constructs a parser from argc and argv.
    explicit Parser(const int argc, char *argv[]): argv(argv, argv + argc) {}

    /// @brief constructs a parser from a vector of strings.
    explicit Parser(std::vector<std::string> argv): argv(std::move(argv)) {}

    /// @brief parses a required argument.
    template<typename T>
    T field(const std::string &name) {
        return handle_required<T>(name, "Invalid value");
    }

    /// @brief parses an optional argument with a default value.
    template<typename T>
    T field(const std::string &name, const T &default_value) {
        const auto [value, found] = find_arg(name);
        if (!found) return default_value;
        return parse_value<T>(value, name, "Invalid value");
    }

    /// @brief parses an optional argument, so a caller can tell a missing argument from
    /// one set to the default.
    /// @returns default_value when the argument is missing.
    template<typename O>
        requires std::same_as<O, std::optional<typename O::value_type>>
    O field(const std::string &name, const O &default_value) {
        const auto [value, found] = find_arg(name);
        if (!found) return default_value;
        return parse_value<typename O::value_type>(value, name, "Invalid value");
    }

    /// @brief convenience overload for string optional arguments with const char*
    /// defaults.
    std::string field(const std::string &name, const char *default_value) {
        return field<std::string>(name, default_value);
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

    /// @brief checks if a flag is present in the command line arguments. A flag takes
    /// no value, so --name=value does not set it.
    template<typename... Args>
    [[nodiscard]] bool flag(const Args &...names) {
        return has_arg(names...);
    }

    /// @brief reads a flag that also takes a value, as --name=false. The last one wins.
    /// A value after a space is not read.
    /// @returns true for --name alone, or nullopt when the argument is missing.
    std::optional<bool> toggle(const std::string &name) {
        record(this->read_toggles, name);
        const auto dashed = normalize_arg_name(name).double_dash;
        std::optional<bool> value;
        for (const auto &arg: this->argv)
            if (arg == dashed)
                value = true;
            else if (arg.starts_with(dashed + "="))
                value = parse_value<bool>(
                    arg.substr(dashed.size() + 1),
                    name,
                    "Invalid value"
                );
        return value;
    }

    /// @brief binds an error to the first argument that no call to field, flag, toggle,
    /// or at has read, that has no value but needs one, or that has a value but takes
    /// none.
    /// Call it after every read. The error never holds a value, which can be a secret.
    void reject_unread() {
        std::string last = "the command";
        for (size_t i = this->read_positions; i < this->argv.size(); i++) {
            const std::string &arg = this->argv[i];
            if (!arg.starts_with('-')) {
                this->field_err(last, "unexpected argument after it");
                return;
            }
            const auto equals = arg.find('=');
            const bool has_value = equals != std::string::npos;
            const std::string name = arg.substr(0, equals);
            const bool long_form = name.starts_with("--");
            const std::string dashed = long_form ? name : "-" + name;
            const bool field = this->read_fields.contains(dashed);
            const bool flag = this->read_flags.contains(dashed);
            const bool toggle = this->read_toggles.contains(dashed);
            last = name;
            if (!field && !flag && !toggle) {
                this->field_err(name, "unknown option");
                return;
            }
            if (!long_form && name.size() != 2) {
                this->field_err(name, "unknown option, use " + dashed);
                return;
            }
            if (toggle) continue;
            if (!field && has_value) {
                this->field_err(name, "takes no value");
                return;
            }
            if (!field || has_value) continue;
            if (++i == this->argv.size()) {
                this->field_err(name, "needs a value");
                return;
            }
        }
    }

    /// @brief returns the first error encountered during parsing, or NIL.
    [[nodiscard]] errors::Error error() const {
        if (this->errors.empty()) return errors::NIL;
        return this->errors.at(0);
    }

    /// @brief gets the argument at the specified index.
    std::string at(const int index, const std::string &error_msg) {
        if (static_cast<size_t>(index) >= this->argv.size()) {
            this->field_err("index", error_msg);
            return "";
        }
        this->read_positions = std::max(
            this->read_positions,
            static_cast<size_t>(index) + 1
        );
        return this->argv[index];
    }
};
}
