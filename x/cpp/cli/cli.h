// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#ifdef _WIN32
#include <windows.h>
#else
#include <termios.h>
#include <unistd.h>
#endif

#include <iostream>
#include <optional>
#include <stdexcept>
#include <string>
#include <utility>

/// @brief provides utilities for building interactive CLI applications.
namespace x::cli {
/// @brief prompts the user to enter a value.
/// @param message the message to display to the user.
/// @param default_value optional default value to use if input is empty
/// @param hide_input whether to hide the input (for passwords)
/// @return the default, or empty, if in is exhausted first.
inline std::string prompt(
    const std::string &message,
    std::optional<std::string> default_value = std::nullopt,
    bool hide_input = false,
    std::istream &in = std::cin,
    std::ostream &out = std::cout
) {
    while (true) {
        std::string prompt_text = message;
        if (default_value.has_value()) {
            if (default_value->empty())
                prompt_text += " [none]";
            else
                prompt_text += " [" + *default_value + "]";
        }
        prompt_text += ": ";

#ifdef _WIN32
        HANDLE h_stdin = GetStdHandle(STD_INPUT_HANDLE);
        DWORD mode;
        GetConsoleMode(h_stdin, &mode);
        if (hide_input) SetConsoleMode(h_stdin, mode & (~ENABLE_ECHO_INPUT));
#else
        termios mode{};
        const bool hidden = hide_input && tcgetattr(STDIN_FILENO, &mode) == 0;
        if (hidden) {
            termios no_echo = mode;
            no_echo.c_lflag &= ~static_cast<tcflag_t>(ECHO);
            if (tcsetattr(STDIN_FILENO, TCSANOW, &no_echo) != 0)
                std::cerr << "warning: failed to hide input" << std::endl;
        }
#endif

        std::string input;
        out << prompt_text;
        std::getline(in, input);

        if (hide_input) {
            out << std::endl;
#ifdef _WIN32
            SetConsoleMode(h_stdin, mode);
#else
            if (hidden && tcsetattr(STDIN_FILENO, TCSANOW, &mode) != 0)
                std::cerr << "warning: failed to restore terminal echo" << std::endl;
#endif
        }

        if (!input.empty() || default_value.has_value())
            return input.empty() ? *default_value : input;
        if (!in) return "";
    }
}

/// @brief prompts the user to confirm an action with a yes/no question.
/// @param message the confirmation message to display to the user.
/// @param default_value optional default value to use if input is empty
/// @return true if the user confirms (Y/y), false if denied (N/n).
inline bool confirm(
    const std::string &message,
    std::optional<bool> default_value = std::nullopt,
    std::istream &in = std::cin,
    std::ostream &out = std::cout
) {
    while (true) {
        std::string input = prompt(
            message + " (Y/N)",
            default_value.has_value()
                ? std::optional<std::string>(default_value.value() ? "Y" : "N")
                : std::nullopt,
            false,
            in,
            out
        );
        if (!in) return default_value.value_or(false);
        if (input.empty() || input.size() > 1) continue;
        const char response = static_cast<char>(
            std::toupper(static_cast<unsigned char>(input[0]))
        );
        if (response == 'Y') return true;
        if (response == 'N') return false;
        out << "Please enter Y or N" << std::endl;
    }
}

/// @brief prompts the user to enter a numeric value.
/// @tparam T the numeric type (int, float, double, etc.)
/// @param message the message to display to the user.
/// @param default_value optional default value to use if input is empty
/// @return the default, or a zeroed T, if in is exhausted first.
template<typename T>
inline T prompt(
    const std::string &message,
    std::optional<T> default_value = std::nullopt,
    std::istream &in = std::cin,
    std::ostream &out = std::cout
) {
    static_assert(
        std::is_arithmetic_v<T>,
        "Template parameter T must be an arithmetic type"
    );
    while (true) {
        const std::string &prompt_text = message;
        std::string default_str;
        if (default_value.has_value()) default_str = std::to_string(*default_value);
        std::string input = prompt(prompt_text, default_str, false, in, out);
        try {
            if constexpr (std::is_same_v<T, int>)
                return std::stoi(input);
            else if constexpr (std::is_same_v<T, float>)
                return std::stof(input);
            else if constexpr (std::is_same_v<T, double>)
                return std::stod(input);
            else if constexpr (std::is_same_v<T, long>)
                return std::stol(input);
            else if constexpr (std::is_same_v<T, unsigned short>) {
                const long value = std::stol(input);
                if (!std::in_range<unsigned short>(value))
                    throw std::out_of_range("value does not fit in unsigned short");
                return static_cast<unsigned short>(value);
            } else
                static_assert(sizeof(T) == 0, "Unsupported numeric type");
        } catch (const std::exception &) {
            if (!in) return default_value.value_or(T{});
            out << "Invalid input: please enter a valid number" << std::endl;
        }
    }
}
}
