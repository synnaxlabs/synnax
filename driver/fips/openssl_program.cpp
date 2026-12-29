// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdlib>
#include <string_view>

extern "C" int openssl_main(int argc, char *argv[]);

int main(const int argc, char *argv[]) {
    if (argc < 2 || std::string_view(argv[1]) != "openssl") return 2;
    std::exit(openssl_main(argc - 1, argv + 1));
}
