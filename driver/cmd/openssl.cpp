// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdlib>

/// @brief the main function of the openssl program, which ends the process.
extern "C" int openssl_main(int argc, char *argv[]);

namespace driver::cmd::sub {
[[noreturn]] void openssl(const int argc, char *argv[]) {
#ifdef _WIN32
    // With this variable, OpenSSL parses the whole command line of the process again,
    // and takes "openssl" for the name of the command to run.
    _putenv_s("OPENSSL_WIN32_UTF8", "");
#endif
    std::exit(openssl_main(argc, argv));
}
}
