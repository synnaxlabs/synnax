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
#include <cstdio>
#include <set>
#include <string>
#include <vector>

namespace x::thread::rt {
/// @brief builds the /proc/irq/*/smp_affinity mask that holds every CPU below num_cpus
/// except the excluded cores. The mask is hex, in 32-bit words split by commas, as
/// the kernel reads it. For example, 40 CPUs with core 39 excluded give "7f,ffffffff".
inline std::string
irq_affinity_mask(const std::set<int> &excluded_cores, const int num_cpus) {
    std::vector<std::uint32_t> words((num_cpus + 31) / 32, 0);
    for (int i = 0; i < num_cpus; i++)
        if (!excluded_cores.contains(i)) words[i / 32] |= std::uint32_t{1} << (i % 32);
    while (words.size() > 1 && words.back() == 0)
        words.pop_back();
    if (words.empty()) return "0";
    std::string result;
    char buf[9];
    for (auto i = words.size(); i-- > 0;) {
        if (!result.empty()) result += ',';
        if (i == words.size() - 1)
            std::snprintf(buf, sizeof(buf), "%x", words[i]);
        else
            std::snprintf(buf, sizeof(buf), "%08x", words[i]);
        result += buf;
    }
    return result;
}
}
