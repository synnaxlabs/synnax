# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

"""The systems that have a FIPS module."""

# Skips a target on a system with no module.
HAS_MODULE = select({
    "//driver/fips:linux_x86_64": [],
    "//driver/fips:macos_arm64": [],
    "//driver/fips:nilinuxrt": ["@platforms//:incompatible"],
    "//driver/fips:windows_x86_64": [],
    "//conditions:default": ["@platforms//:incompatible"],
})
