// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <string>

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ethercat/slave/slave.h"

namespace driver::ethercat::testutil {
/// @brief creates a master on network and, at position 1 on its bus, a slave with the
/// identity and PDO entries of props.
inline synnax::ethercat::slave::Slave create_slave(
    const synnax::Synnax &client,
    const synnax::rack::Key rack,
    const std::string &network,
    const slave::Properties &props
) {
    synnax::ethercat::master::Master m{
        .rack = rack,
        .name = make_unique_name(network),
        .interface = network,
    };
    EXPECT_NIL(client.ethercat.masters.create(m));
    synnax::ethercat::slave::Slave s{
        .rack = rack,
        .name = make_unique_name(props.name),
        .serial = props.serial,
        .vendor_id = props.vendor_id,
        .product_code = props.product_code,
        .revision = props.revision,
        .master = m.key,
    };
    for (const auto &e: props.input_pdos) {
        synnax::ethercat::slave::InputEntry entry;
        entry.name = e.name;
        entry.pdo_name = e.pdo_name;
        entry.index = e.index;
        entry.sub_index = e.sub_index;
        entry.bit_length = e.bit_length;
        entry.data_type = e.data_type;
        entry.pdo_index = e.pdo_index;
        s.pdos.inputs.push_back(entry);
    }
    for (const auto &e: props.output_pdos) {
        synnax::ethercat::slave::OutputEntry entry;
        entry.name = e.name;
        entry.pdo_name = e.pdo_name;
        entry.index = e.index;
        entry.sub_index = e.sub_index;
        entry.bit_length = e.bit_length;
        entry.data_type = e.data_type;
        entry.pdo_index = e.pdo_index;
        s.pdos.outputs.push_back(entry);
    }
    EXPECT_NIL(client.ethercat.slaves.create(s));
    EXPECT_NIL(client.ethercat.masters.dispatch(
        m.key,
        {synnax::ethercat::master::set(
            {.path = {"slaves"}, .value = x::json::json::array({s.key.to_string()})}
        )}
    ));
    return s;
}
}
