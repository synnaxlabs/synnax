// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/pipeline/acquisition.h"

namespace driver::pipeline {
/// @brief it should return UNAUTHORIZED from a commit that lacks control of a channel,
/// and NIL from one that has control.
TEST(SynnaxWriter, CommitReportsALackOfControl) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    SynnaxWriterFactory factory(client);
    const auto start = x::telem::Timestamp::now();
    synnax::framer::WriterConfig cfg;
    cfg.channels = {data.key};
    cfg.time_groups = {{data.key}};
    cfg.start = start;
    cfg.err_on_unauthorized = false;
    cfg.authorities = {200};
    cfg.subject = {.key = "high", .name = "high"};
    // ASSERT_NIL_P only records a failure, so the spec stops at a writer that did not
    // open.
    auto high = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(high, nullptr);
    cfg.authorities = {100};
    cfg.subject = {.key = "low", .name = "low"};
    auto low = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(low, nullptr);
    x::telem::Frame fr(1);
    fr.emplace(data.key, x::telem::Series(1.5f));
    fr.emplace_time(0, x::telem::Series(start));
    ASSERT_NIL(low->write(fr));
    ASSERT_OCCURRED_AS(low->commit(), x::errors::UNAUTHORIZED);
    ASSERT_NIL(high->write(fr));
    ASSERT_NIL(high->commit());
    ASSERT_NIL(low->close());
    ASSERT_NIL(high->close());
}
}
