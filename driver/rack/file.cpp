// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "absl/log/log.h"

#include "x/cpp/path/path.h"

#include "driver/rack/rack.h"

namespace driver::rack {
x::errors::Error
Config::load_config_file(x::args::Parser &args, x::breaker::Breaker &breaker) {
    std::string config_path = args.field("--config", "");
    if (config_path.empty()) {
        if (breaker.retry_count() == 0) LOG(INFO) << "no config file specified";
        return x::errors::NIL;
    }
    if (breaker.retry_count() == 0)
        LOG(INFO) << "loading config file from "
                  << x::path::resolve_relative(config_path);
    auto p = x::json::Parser::from_file_path(config_path);
    auto conn = p.optional_child("connection");
    this->connection.override(conn);
    auto rem_info = p.optional_child("remote_info");
    this->remote_info.override(rem_info);
    auto timing_config = p.optional_child("timing");
    this->timing.override(timing_config);
    auto manager_config = p.optional_child("manager");
    this->manager.override(manager_config);
    auto retry_config = p.optional_child("retry");
    this->retry.override(retry_config);
    auto outage_config = p.optional_child("outage");
    this->override_outage(outage_config);
    this->outage.override(outage_config);
    auto arc_config = p.optional_child("arc");
    this->arc.override(arc_config);
    auto key_renewal_config = p.optional_child("api_key");
    this->key_renewal.override(key_renewal_config);
    this->integrations = check_integrations(
        p,
        "integrations",
        p.field("integrations", this->integrations),
        true,
        breaker.retry_count() == 0
    );
    if (const auto dir = p.field<std::string>("secrets_dir", ""); !dir.empty())
        this->secrets_dir = x::path::resolve_relative(dir);
    return p.error();
}
}
