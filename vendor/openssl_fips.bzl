# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

"""Module extension for the validated OpenSSL FIPS module from GitHub releases."""

load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

VERSION = "3.5.9"

# fips.dll needs vcruntime140.dll, which not every Windows computer has.
BUILD = """
filegroup(
    name = "files",
    srcs = glob(["fips.*"]) + glob(["vcruntime140.dll"], allow_empty = True),
    visibility = ["//visibility:public"],
)
"""

def _openssl_fips_impl(_):
    for os, sha256 in {
        "linux": "dca9b8f39f7d84da92d06b5c684693e3c5ecba132ef99c62f521c3b3a4819a14",
        "macos": "56a52ab2992778e6835bac5139e6304471c5cc53cf66af9788442844f225174a",
        "windows": "45041cd78ac57e8f39701be62c4c7eb8719f68730de7860d1a14c021885c43ee",
    }.items():
        http_archive(
            name = "openssl_fips_" + os,
            urls = [
                "https://github.com/synnaxlabs/synnax/releases/download/" +
                "openssl-fips/v{0}/openssl-fips-v{0}-{1}.tar.gz".format(VERSION, os),
            ],
            sha256 = sha256,
            build_file_content = BUILD,
        )

openssl_fips = module_extension(implementation = _openssl_fips_impl)
