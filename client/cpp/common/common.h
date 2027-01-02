// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/errors/errors.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::common {
/// @brief encodes each record to Protobuf and adds it to the repeated field.
template<typename Field, typename Record>
x::errors::Error add_protos(Field &field, const std::vector<Record> &records) {
    for (const auto &record: records) {
        auto [pb, err] = record.to_proto();
        if (err) return err;
        *field.Add() = std::move(pb);
    }
    return x::errors::NIL;
}

/// @brief encodes each action to JSON and adds it to the actions of the request.
template<typename Request, typename Action>
x::errors::Error add_actions(Request &request, const std::vector<Action> &actions) {
    for (const auto &action: actions) {
        auto [encoded, err] = x::json::encode(to_json(action));
        if (err) return err;
        request.add_actions(std::move(encoded));
    }
    return x::errors::NIL;
}

/// @brief sets the key and name of each record to those of the record the Core created
/// for it, in order.
/// @param name the name of the record kind, used in the error message.
template<typename Record, typename Created>
x::errors::Error set_keys_and_names(
    const std::string &name,
    std::vector<Record> &records,
    const Created &created
) {
    if (static_cast<std::size_t>(created.size()) != records.size())
        return errors::unexpected_missing_error(name);
    for (std::size_t i = 0; i < records.size(); i++) {
        const auto &c = created[static_cast<int>(i)];
        auto [key, err] = x::uuid::UUID::parse(c.key());
        if (err) return err;
        records[i].key = key;
        records[i].name = c.name();
    }
    return x::errors::NIL;
}

/// @brief creates record through the create of a list of records on client, and sets
/// the key and name of record to those of the record the Core created.
template<typename Client, typename Record, typename Options>
x::errors::Error
create_one(const Client &client, Record &record, const Options &options) {
    std::vector records{record};
    if (const auto err = client.create(records, options)) return err;
    record.key = records[0].key;
    record.name = records[0].name;
    return x::errors::NIL;
}
}
