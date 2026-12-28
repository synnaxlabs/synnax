#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Updates a stand-in Driver through the systemd units of the Driver service. It installs
# the service on this computer, so use it only on a runner that nothing else needs.
#
# Usage: test_driver_service.sh <service_test_driver> <testdata>

set -euo pipefail

driver=$1
testdata=$2
name=synnax-driver-v0.63.0-linux
release=/opt/driver-release
binary=/var/lib/synnax-driver/bin/synnax-driver
result=/var/lib/synnax-driver/data/result
starts=/var/lib/synnax-driver/data/starts

show_logs() {
    systemctl status --no-pager synnax-driver-update.path || true
    journalctl --no-pager -u synnax-driver -u synnax-driver-update || true
}
trap 'show_logs >&2' ERR

# Starts the service, which asks for the update, and prints the outcome.
update() {
    rm -f "$result"
    systemctl start synnax-driver
    for _ in $(seq 100); do
        if [ -s "$result" ]; then
            cat "$result"
            return
        fi
        sleep 1
    done
    echo "the Driver gave no outcome" >&2
    return 1
}

expect() {
    if [ "$2" != "$3" ]; then
        echo "$1: want '$3', got '$2'" >&2
        return 1
    fi
    echo "ok: $1"
}

mkdir "$release"
cp "$testdata"/* "$release"
"$driver" install

drop_ins=/etc/systemd/system/synnax-driver.service.d
cp "$driver" /opt/other-driver
mkdir "$drop_ins"
printf '[Service]\nExecStart=\nExecStart=/opt/other-driver internal-start\n' \
    > "$drop_ins/other.conf"
systemctl daemon-reload
outcome=$(update)
expect "a service that starts another file does not update" \
    "${outcome%% that can*}" "The Driver does not run as a service"
rm -r "$drop_ins"
systemctl daemon-reload

printf changed > "$release/$name"
outcome=$(update)
case $outcome in
    *"no trusted Ed25519 statement"*) echo "ok: the Driver gets the refusal" ;;
    *) expect "the Driver gets the refusal" "$outcome" "no trusted Ed25519 statement" ;;
esac
cmp "$driver" "$binary"
expect "root still waits for a request" \
    "$(systemctl is-active synnax-driver-update.path)" active

# systemd refuses the fourth start in 60 s. So after two crashes, the Driver must wait
# before a restart that a person asks for. It starts 5 times, in about 2.5 minutes.
touch "$release/restart"
# Forgets the starts above. It fails when systemd has unloaded the unit, and with it
# the count.
systemctl reset-failed synnax-driver 2> /dev/null || true
systemctl start synnax-driver
for _ in $(seq 300); do
    [ "$(systemctl is-active synnax-driver)" = inactive ] && break
    systemctl is-failed --quiet synnax-driver && break
    sleep 1
done
expect "the Driver comes back from two crashes and two restarts" \
    "$(wc -l < "$starts") $(systemctl is-active synnax-driver)" "5 inactive"
rm "$release/restart"

printf driver > "$release/$name"
expect "root installs the release" "$(update)" installed
expect "the binary is the release" "$(cat "$binary")" driver
expect "only root can change it" "$(stat -c '%U %a' "$binary")" "root 755"
