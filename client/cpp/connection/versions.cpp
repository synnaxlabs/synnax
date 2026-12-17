// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <vector>

#include "google/protobuf/descriptor.h"
#include "google/protobuf/reflection.h"

#include "client/cpp/connection/versions.h"

namespace synnax::connection {
Versions::Versions(std::string client): client(std::move(client)) {}

namespace {
/// @returns the full name of the first field in msg, or in a message it holds, whose
/// value this client does not know, and an empty string when there is none. That is an
/// enum value that is not in its enum, or a oneof with no field set in a message that
/// holds unknown fields, which is how a variant that this client does not know
/// decodes.
std::string unknown_value(const google::protobuf::Message &msg) {
    const auto *refl = msg.GetReflection();
    if (!refl->GetUnknownFields(msg).empty()) {
        const auto *desc = msg.GetDescriptor();
        for (int i = 0; i < desc->real_oneof_decl_count(); i++)
            if (!refl->HasOneof(msg, desc->real_oneof_decl(i)))
                return std::string(desc->real_oneof_decl(i)->full_name());
    }
    std::vector<const google::protobuf::FieldDescriptor *> fields;
    refl->ListFields(msg, &fields);
    for (const auto *field: fields) {
        using Type = google::protobuf::FieldDescriptor;
        if (field->cpp_type() == Type::CPPTYPE_ENUM) {
            const auto *values = field->enum_type();
            if (field->is_repeated()) {
                for (int i = 0; i < refl->FieldSize(msg, field); i++)
                    if (values->FindValueByNumber(
                            refl->GetRepeatedEnumValue(msg, field, i)
                        ) == nullptr)
                        return std::string(field->full_name());
            } else if (
                values->FindValueByNumber(refl->GetEnumValue(msg, field)) == nullptr
            )
                return std::string(field->full_name());
        } else if (field->cpp_type() == Type::CPPTYPE_MESSAGE) {
            if (field->is_repeated()) {
                for (int i = 0; i < refl->FieldSize(msg, field); i++)
                    if (auto name = unknown_value(
                            refl->GetRepeatedMessage(msg, field, i)
                        );
                        !name.empty())
                        return name;
            } else if (
                auto name = unknown_value(refl->GetMessage(msg, field)); !name.empty()
            )
                return name;
        }
    }
    return "";
}
}

void Versions::forget_core() {
    std::lock_guard lk(this->mu);
    this->differ.store(true, std::memory_order_relaxed);
    this->core.clear();
}

void Versions::set_core(std::string version) {
    std::lock_guard lk(this->mu);
    this->differ.store(version != this->client, std::memory_order_relaxed);
    this->core = std::move(version);
}

x::errors::Error Versions::check(const google::protobuf::Message &msg) const {
    if (!this->skewed()) return x::errors::NIL;
    const auto field = unknown_value(msg);
    if (field.empty()) return x::errors::NIL;
    return this->decode_error(
        x::errors::Error(
            x::errors::DECODE,
            "the Core sent a value of " + field + " that this client does not know"
        )
    );
}

x::errors::Error Versions::decode_error(const x::errors::Error &err) const {
    if (err.ok()) return err;
    std::string core;
    {
        std::lock_guard lk(this->mu);
        core = this->core;
    }
    std::string versions = core.empty() ? "the version of the Core is not known"
                                        : "the Core is at " + core;
    versions += " and this client is at " + this->client;
    if (err.data().empty()) return {err, versions};
    return {err, err.data() + " (" + versions + ")"};
}
}
