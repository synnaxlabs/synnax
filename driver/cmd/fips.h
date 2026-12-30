// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "x/cpp/args/args.h"
#include "x/cpp/errors/errors.h"

namespace driver::cmd {
/// @brief selects the cryptography of this process. In FIPS mode, it sets up and loads
/// the FIPS module. Call it once, before anything uses TLS.
/// @returns an error when FIPS mode is on and the module cannot run. The process must
/// then exit.
x::errors::Error choose_cryptography(x::args::Parser &args);

/// @brief saves the --fips option for the service, and sets up the module when FIPS
/// mode is on, so the service needs no write access to it.
x::errors::Error install_fips(x::args::Parser &args);
}
