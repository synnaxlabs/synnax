#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Makes each later apt-get on this host wait up to 10 minutes for the dpkg lock, not
# fail at once. unattended-upgrades on a runner can hold the lock when a job starts. The
# setting is in the apt config, so the apt-get install that Playwright runs also waits.
# apt-get update and the package cache do not use this setting: run them through
# apt_lock_retry.sh.
#
# Environment: APT_CONF_FILE (optional) names the config file to write.

set -euo pipefail

# Jobs on one host run apt at once, so the file changes only when its content is wrong.
file=${APT_CONF_FILE:-/etc/apt/apt.conf.d/90-lock-timeout}
setting='DPkg::Lock::Timeout "600";'
if [[ $(cat "$file" 2> /dev/null) != "$setting" ]]; then
    sudo tee "$file" > /dev/null <<< "$setting"
fi
