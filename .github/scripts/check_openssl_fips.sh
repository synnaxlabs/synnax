#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Sets up the output of build_openssl_fips.sh as each computer must, and fails when
# OpenSSL refuses the module or loads another version.
#
# Usage: check_openssl_fips.sh <dir> <version>
set -euo pipefail

DIR=${1:?usage: check_openssl_fips.sh <dir> <version>}
VERSION=${2:?usage: check_openssl_fips.sh <dir> <version>}
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
# Relative paths work for Windows programs in Git Bash.
cp "$DIR"/* "$WORK"
cd "$WORK"
MODULE=$(echo fips.*)

# The tool must not read the settings of a system OpenSSL.
cat > empty.cnf < /dev/null
export OPENSSL_CONF=empty.cnf
./openssl version -v | grep -F "OpenSSL $VERSION "
./openssl fipsinstall -pedantic -module "./$MODULE" -out fipsmodule.cnf
./openssl fipsinstall -verify -module "./$MODULE" -in fipsmodule.cnf

cat > openssl.cnf << CNF
openssl_conf = init
.include ./fipsmodule.cnf
[init]
providers = providers
[providers]
fips = fips_sect
base = base_sect
[base_sect]
activate = 1
CNF
export OPENSSL_CONF=openssl.cnf OPENSSL_MODULES=.
./openssl list -providers | tee providers.txt
grep -A3 "OpenSSL FIPS Provider" providers.txt | grep -F "version: $VERSION"
grep -A3 "OpenSSL FIPS Provider" providers.txt | grep -F "status: active"
