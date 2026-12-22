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
#include <iostream>
#include <memory>
#include <string>
#include <vector>

#include "x/go/errors/x/go/errors/errors.pb.h"

namespace x::errors {

/// @brief the type of a nil error. Inline, so every file reads one string, set up
/// before the error constants that follow it.
inline const std::string TYPE_NIL = "nil";
inline const std::string TYPE_UNKNOWN = "unknown";

/// @brief a network transportable error with a type and string encoded data. Copies
/// share one immutable payload. A nil error has empty data.
class Error {
    struct Payload {
        std::string type;
        std::string data;
    };
    /// @brief null for a nil error.
    std::shared_ptr<const Payload> payload;

    static std::shared_ptr<const Payload> make(std::string type, std::string data) {
        if (type == TYPE_NIL) return nullptr;
        return std::make_shared<const Payload>(
            Payload{.type = std::move(type), .data = std::move(data)}
        );
    }

public:
    /// @brief constructs the default version fo the error with TYPE_NIL.
    Error() = default;

    /// @brief constructs the error from a particular string data and data.
    Error(std::string type, std::string data):
        payload(make(std::move(type), std::move(data))) {}

    /// @brief constructs the error from a particular string freighter:Error and
    /// data.
    Error(const Error &err, std::string data):
        payload(make(err.type(), std::move(data))) {}

    /// @brief constructs the provided error from a string. If the string is of the
    /// form "type---data", the type and data will be extracted from the string.
    /// Otherwise, the string is assumed to be the type.
    explicit Error(const std::string &err_or_type) {
        const size_t pos = err_or_type.find("---");
        if (pos == std::string::npos)
            this->payload = make(err_or_type, "");
        else
            this->payload = make(
                err_or_type.substr(0, pos),
                err_or_type.substr(pos + 3)
            );
    }

    /// @brief constructs the error from its protobuf representation.
    explicit Error(const ::errors::PBPayload &err):
        payload(make(err.type(), err.data())) {}

    /// @brief returns the general class that the error belongs to, which handling
    /// logic branches on, especially for errors sent over the network.
    [[nodiscard]] const std::string &type() const {
        return this->payload ? this->payload->type : TYPE_NIL;
    }

    /// @brief returns data about the error: a message, or sometimes a serialized
    /// object.
    [[nodiscard]] const std::string &data() const {
        static const std::string empty;
        return this->payload ? this->payload->data : empty;
    }

    [[nodiscard]] Error sub(const std::string &type_extension) const {
        return Error(this->type() + "." + type_extension);
    }

    [[nodiscard]] Error reparent(const Error &parent) const {
        const auto pos = this->type().rfind('.');
        if (pos == std::string::npos) return *this;
        return {parent.type() + this->type().substr(pos), this->data()};
    }

    /// @brief returns a copy of the error with context before its data, as
    /// "context: data". Wrapping NIL returns NIL.
    [[nodiscard]] Error wrap(const std::string &context) const {
        if (this->ok()) return *this;
        return {*this, context + ": " + this->data()};
    }

    /// @brief copy constructor.
    Error(const Error &other) = default;

    /// @returns true if the error if of TYPE_NIL, and false otherwise.
    [[nodiscard]] bool ok() const { return this->payload == nullptr; }

    /// @returns a string formatted error message.
    [[nodiscard]] std::string message() const {
        return "[" + this->type() + "] " + this->data();
    }

    explicit operator bool() const { return !ok(); }

    friend std::ostream &operator<<(std::ostream &os, const Error &err) {
        os << err.message();
        return os;
    }

    /// @brief checks if the error matches the provided error, as the string overload
    /// does.
    [[nodiscard]] bool matches(const Error &other) const {
        return matches(other.type());
    }

    /// @brief checks if the error matches the provided type. The error matches if its
    /// type is equal to the provided type or is a sub-type of it: "a.b" matches "a",
    /// but "ab" does not.
    [[nodiscard]] bool matches(const std::string &other) const {
        const auto &type = this->type();
        if (!type.starts_with(other)) return false;
        return type.size() == other.size() || type[other.size()] == '.';
    }

    /// @brief checks if the error matches any of the provided types.
    [[nodiscard]] bool matches(const std::vector<std::string> &types) const {
        return std::ranges::any_of(types, [this](const std::string &t) {
            return matches(t);
        });
    }

    /// @brief checks if the error matches any of the provided errors.
    [[nodiscard]] bool matches(const std::vector<Error> &errors) const {
        return std::ranges::any_of(errors, [this](const Error &e) {
            return matches(e);
        });
    }

    /// @brief if the error matches the provided error, 'skips' the error by
    /// returning nil, otherwise returns the error.
    [[nodiscard]] Error skip(const Error &ignore) const {
        if (this->matches(ignore)) return {};
        return *this;
    }

    /// @brief if the error matches any the provided errors, 'skips' the error by
    /// returning nil, otherwise returns the error.
    [[nodiscard]] Error skip(const std::vector<Error> &ignore) const {
        if (this->matches(ignore)) return {};
        return *this;
    }

    /// @brief if the error matches the provided type, 'skips' the error by
    /// returning nil, otherwise returns the error.
    [[nodiscard]] Error skip(const std::string &other) const {
        if (this->matches(other)) return {};
        return *this;
    }

    bool operator==(const Error &other) const { return this->type() == other.type(); };

    bool operator!=(const Error &other) const { return this->type() != other.type(); };

    bool operator==(const std::string &other) const { return this->type() == other; };

    bool operator!=(const std::string &other) const { return this->type() != other; };
};

inline const Error UNKNOWN = {TYPE_UNKNOWN, ""};
inline const Error NIL = {TYPE_NIL, ""};
inline const Error SY("sy");
inline const Error VALIDATION = SY.sub("validation");
/// @brief a write that overlaps data the Core already stores.
inline const Error OVERLAP = VALIDATION.sub("overlap");
/// @brief the Core refused a commit, because another writer holds a time range that it
/// reaches.
inline const Error HELD_WRITE = VALIDATION.sub("held");
/// @brief the Core dropped or refused samples that their index has no timestamps for.
/// A writer's close returns it, or a write once the writer keeps too many such samples.
/// Its message names each channel and the number of samples.
inline const Error SAMPLES_DROPPED = VALIDATION.sub("unstamped");
inline const Error QUERY = SY.sub("query");
inline const Error MULTIPLE_RESULTS = QUERY.sub("multiple_results");
inline const Error NOT_FOUND = QUERY.sub("not_found");
/// @brief the queried entity cannot answer the query, such as the history of a
/// calculation of a channel that stores no samples.
inline const Error UNSUPPORTED = QUERY.sub("unsupported");
inline const Error NOT_SUPPORTED = SY.sub("not_supported");

/// @brief a reply that does not decode, often because the Core is at another version.
inline const Error DECODE = SY.sub("decode");
inline const Error INTERNAL = SY.sub("internal");
inline const Error UNEXPECTED = SY.sub("unexpected");
/// @brief work that stopped because its caller cancelled it.
inline const Error CANCELLED = SY.sub("cancelled");
inline const Error CONTROL = SY.sub("control");
inline const Error UNAUTHORIZED = CONTROL.sub("unauthorized");
/// @brief the Core refused a writer's open, because another writer holds a time range
/// that it reaches. HELD_WRITE is the same refusal of a commit.
inline const Error HELD = UNAUTHORIZED.sub("held");
/// @brief the Core refused a writer, because another writer in the region holds its
/// control subject.
inline const Error SUBJECT_TAKEN = CONTROL.sub("subject_taken");
}
