// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <fstream>
#include <string_view>

/// Writes files as an array of driver::fips::File. Usage: embed <out> <in>...
int main(const int argc, char *argv[]) {
    if (argc < 3) return 1;
    std::ofstream out(argv[1], std::ios::binary);
    for (int i = 2; i < argc; i++) {
        std::ifstream in(argv[i], std::ios::binary);
        out << "const unsigned char BYTES_" << i << "[] = {";
        int column = 0;
        for (char byte = 0; in.get(byte);)
            out << static_cast<int>(static_cast<unsigned char>(byte))
                << (++column % 32 == 0 ? ",\n" : ",");
        if (!in.eof()) return 1;
        out << "};\n";
    }
    out << "const std::array<File, " << argc - 2 << "> FILES = {\n";
    for (int i = 2; i < argc; i++) {
        std::string_view name(argv[i]);
        name.remove_prefix(name.find_last_of("/\\") + 1);
        out << "    File{\"" << name << "\", BYTES_" << i << "},\n";
    }
    out << "};\n";
    out.close();
    return out ? 0 : 1;
}
