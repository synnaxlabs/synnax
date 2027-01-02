#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Tests the macOS installer of the Core with real installs, and fails when a check
# fails. Run it on a throwaway Mac that never had a Core, as a logged in user who can
# use sudo with no password. Build the two packages with build_macos_installer.sh.
#
# Usage: test_macos_installer.sh <old package> <new package> <stable core>
#
# <stable core> is the plain Core binary of the last stable release, which has no
# package. Each file name ends with its version.
set -uo pipefail

usage="usage: test_macos_installer.sh <old package> <new package> <stable core>"
OLD=${1:?$usage}
NEW=${2:?$usage}
STABLE=${3:?$usage}

PORT=9090
DIR="/Library/Application Support/synnax-core"
CORE="$DIR/synnax"
CONFIG="$DIR/config.yaml"
DATA="$DIR/data"
LINK=/usr/local/bin/synnax
JOBS=/Library/LaunchDaemons
TOOL="/Applications/Synnax Core Manager.app"
AGENT=/Library/LaunchAgents/com.synnaxlabs.core.manager.plist
INSTALL_LOG=/var/log/install.log
WORK=$(mktemp -d)
FAILED=()

version_of() {
    local name
    name=$(basename "$1" .pkg)
    echo "${name##*-v}"
}

OLD_VERSION=$(version_of "$OLD")
NEW_VERSION=$(version_of "$NEW")

fail() {
    echo "$*" >&2
    exit 1
}

# Runs one check, a function with "set -e" in a shell of its own. A failed check does
# not stop the ones after it.
check() {
    local title=$1 code
    echo
    echo "CHECK $title"
    # In a condition, bash ignores the "set -e" of the shell.
    (
        set -e
        "$2"
    ) 2>&1 | tee "$WORK/output"
    code=${PIPESTATUS[0]}
    if [ "$code" = 0 ]; then
        echo "PASS $title"
        return
    fi
    echo "FAIL $title"
    if [ -n "${GITHUB_ACTIONS:-}" ]; then
        echo "::error title=$title::$(tail -1 "$WORK/output")"
    fi
    sudo "$CORE" service status
    FAILED+=("$title")
}

# Installs a package as an administrator does with no window, and prints the exit code.
install_code() {
    local start=$SECONDS code=0
    sudo installer -pkg "$1" -target / >&2 || code=$?
    echo "$(basename "$1") exited with $code after $((SECONDS - start)) s." >&2
    echo "$code"
}

install_core() {
    local code
    code=$(install_code "$1")
    [ "$code" = 0 ] || fail "the install exited with $code, not 0: $(install_errors)"
}

install_fails() {
    local code
    code=$(install_code "$1")
    [ "$code" != 0 ] || fail "$2, but the install exited with 0"
}

# Prints the last errors of the package scripts. Other programs write to this log too.
install_errors() {
    sudo grep "package_script_service.* Error: " "$INSTALL_LOG" | tail -3
}

# Waits until the log of the installer has an error with the text $1. macOS can write
# the output of a script to the log after the installer exits.
wait_install_error() {
    local deadline=$((SECONDS + 30))
    until install_errors | grep -F "$1"; do
        if [ $SECONDS -ge $deadline ]; then
            install_errors || true
            fail "after 30 s, no error in $INSTALL_LOG says '$1'"
        fi
        sleep 1
    done
}

post() {
    curl --silent --fail --max-time 5 --header "Content-Type: application/json" \
        --data @- "http://localhost:$PORT/api/v1/$1"
}

answer() { echo "{}" | post connectivity/check; }

# Waits until a Core of the version answers.
wait_core() {
    local deadline=$((SECONDS + 90)) version=""
    until version=$(answer | jq -r .node_version) && [ "$version" = "$1" ]; do
        [ $SECONDS -lt $deadline ] \
            || fail "after 90 s, Core '$version' answers on port $PORT, not Core $1"
        sleep 1
    done
}

# Waits until the state says that the Core serves, and so holds its addresses and its CA.
# The Core writes the state at most once per second.
wait_state() {
    local deadline=$((SECONDS + 30))
    until [ "$(state core .phase)" = running ]; do
        [ $SECONDS -lt $deadline ] \
            || fail "after 30 s, the state of the Core is '$(state core .phase)'"
        sleep 1
    done
}

cluster() { answer | jq -er .cluster_key; }

core_pid() {
    sudo launchctl print system/com.synnaxlabs.core \
        | awk '$1 == "pid" { print $3; exit }'
}

# Reads a field of a state file, which every user can read.
state() { jq -r "$2" "$DIR/state/$1.json"; }

# Waits until the state names the user $1 that a first setup is left for, or null. The
# Core finds that out after it serves.
wait_setup() {
    local deadline=$((SECONDS + 30))
    until [ "$(state core .setup.username)" = "$1" ]; do
        [ $SECONDS -lt $deadline ] \
            || fail "after 30 s, the first setup in the state is not for '$1'"
        sleep 1
    done
}

# Waits until the management tool of a Core is in place. After an update, the new Core
# installs it once it serves.
wait_tool() {
    local deadline=$((SECONDS + 60)) version=""
    until version=$(cat "$TOOL/Contents/Resources/version") \
        && [ "$version" = "$1" ] && [ -e "$AGENT" ]; do
        [ $SECONDS -lt $deadline ] || fail "after 60 s, the tool is '$version', not $1"
        sleep 1
    done
}

# Waits until the last update ended, and checks how.
wait_update() {
    local deadline=$((SECONDS + 180)) now
    until [[ "$(state update .phase)" =~ ^(done|failed)$ ]]; do
        [ $SECONDS -lt $deadline ] || fail "after 180 s, the update did not end"
        sleep 1
    done
    now=$(state update '"\(.phase) from \(.from) to \(.to)"')
    [ "$now" = "$1" ] || fail "the last update is $now, not $1"
}

# Waits until the last move of the data ended, and checks that the data is in $1.
wait_move() {
    local deadline=$((SECONDS + 180)) now
    until [[ "$(state move .phase)" =~ ^(done|failed)$ ]]; do
        [ $SECONDS -lt $deadline ] || fail "after 180 s, the move did not end"
        sleep 1
    done
    now=$(state move '"\(.phase) to \(.to)\(.error // "")"')
    [ "$now" = "done to $1" ] || fail "the last move is $now, not done to $1"
}

# Ejects the disk $1. macOS itself can use a disk for some seconds after it comes, but
# nothing of Synnax may use one that the Core left.
eject() {
    local deadline=$((SECONDS + 60)) device output users
    # A try can unmount the disk and still not eject it. Only the device is left then.
    device=$(df "$1" | awk 'NR == 2 { print $1 }')
    until output=$(hdiutil detach "$device" 2>&1); do
        # lsof fails when no program uses the disk any more.
        users=$(sudo lsof -n +f -- "$1" | awk 'NR > 1 { print $1 }' | sort -u | xargs) \
            || true
        echo "$output In use by: $users"
        ! grep -qiE "(^| )synnax" <<< "$users" || fail "Synnax still uses $1: $users"
        [ $SECONDS -lt $deadline ] || fail "after 60 s, $1 is still in use by '$users'"
        sleep 1
    done
}

hash_of() { sudo shasum -a 256 "$1" | cut -d " " -f 1; }

# Logs in as the user of the first setup. The password stays out of the arguments.
log_in() {
    jq -n --rawfile password "$1" \
        '{proof: {method: "password", username: "synnax", password: $password}}' \
        | post auth/session/create
}

# Runs the script of a package, as macOS does, with more environment variables.
run_script() {
    rm -rf "$WORK/package"
    pkgutil --expand "$1" "$WORK/package"
    shift
    sudo env "$@" "$WORK/package/core.pkg/Scripts/postinstall"
}

uninstall_core() {
    local left
    sudo "$CORE" service uninstall
    for left in "$JOBS/com.synnaxlabs.core.plist" \
        "$JOBS/com.synnaxlabs.core.control.plist" "$AGENT" "$TOOL"; do
        [ ! -e "$left" ] || fail "$left is left"
    done
    ! launchctl print system/com.synnaxlabs.core > /dev/null 2>&1 \
        || fail "launchd still has the job of the Core"
}

# Installer finds the format of a page from its text, as textutil does with no file name.
pages() {
    local page text
    pkgutil --expand "$NEW" "$WORK/pages"
    for page in "$WORK/pages/Resources/"{welcome,conclusion}.html; do
        text=$(textutil -convert txt -stdin -stdout < "$page")
        [ -n "$text" ] || fail "$(basename "$page") is empty"
        ! grep -F "<" <<< "$text" || fail "$(basename "$page") shows as code"
    done
}

fresh_install() {
    install_core "$OLD"
    wait_core "$OLD_VERSION"
    wait_tool "$OLD_VERSION"
    [ "$(readlink "$LINK")" = "$CORE" ] || fail "$LINK is no link to the Core"
    "$LINK" version | grep -F "$OLD_VERSION"
    ! pgrep -x synnax-manager || fail "an install with no window opened the tool"
}

# A new Core uses TLS with a certificate of its own CA, and only programs on this Mac
# reach it, with or without TLS.
encrypted() {
    local address
    wait_state
    [ "$(state core '.addresses | map([.secure, .loopback, .plain_loopback]) | tojson')" \
        = "[[true,true,true]]" ] || fail "the Core serves $(state core .addresses)"
    state core .ca.certificate > "$WORK/ca.crt"
    curl --silent --fail --max-time 5 --cacert "$WORK/ca.crt" --request POST \
        --header "Content-Type: application/json" --data "{}" \
        "https://localhost:$PORT/api/v1/connectivity/check" > /dev/null \
        || fail "the CA in the state does not prove the Core"
    answer > /dev/null || fail "a program on this Mac needs TLS"
    address=$(ipconfig getifaddr en0) || fail "this Mac has no network"
    ! curl --silent --insecure --max-time 5 "https://$address:$PORT" > /dev/null \
        || fail "the Core answers other computers at $address"
    "$LINK" service status | grep -F "Certificate code: " \
        || fail "the status has no certificate code"
}

first_setup() {
    local code=0
    wait_setup synnax
    # The password is new for each test and only opens this throwaway Core.
    openssl rand -hex 16 | tr -d "\n" > "$WORK/password"
    "$LINK" service setup < "$WORK/password" && fail "a user with no sudo did the setup"
    sudo test -e "$DATA/root-password" || fail "the refused setup deleted the file"

    # shellcheck disable=SC2024 # Any user can read this file.
    sudo "$LINK" service setup < "$WORK/password"
    log_in "$WORK/password" | jq -e .token > /dev/null || fail "the login failed"
    sudo test ! -e "$DATA/root-password" || fail "the file with the password is left"
    wait_setup null
    # shellcheck disable=SC2024 # Any user can read this file.
    sudo "$LINK" service setup < "$WORK/password" || code=$?
    [ "$code" != 0 ] || fail "a second setup exited with 0"
    ! sudo grep -rqF -f "$WORK/password" "$DIR/logs" "$DIR/state" "$INSTALL_LOG" \
        || fail "a log or the state holds the password"
}

update() {
    local key config job
    # An install that makes the service again loses the comment.
    echo "# Added by the installer test" | sudo tee -a "$CONFIG" > /dev/null
    config=$(hash_of "$CONFIG")
    job=$(hash_of "$JOBS/com.synnaxlabs.core.plist")
    key=$(cluster)
    install_core "$NEW"
    wait_update "done from $OLD_VERSION to $NEW_VERSION"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "the Core started with new data"
    [ "$(hash_of "$CONFIG")" = "$config" ] || fail "the install changed $CONFIG"
    [ "$(hash_of "$JOBS/com.synnaxlabs.core.plist")" = "$job" ] \
        || fail "the install changed the job of the Core"
    log_in "$WORK/password" > /dev/null || fail "the password changed"
    wait_tool "$NEW_VERSION"
}

same_version() {
    local pid
    pid=$(core_pid)
    install_core "$NEW"
    [ -n "$pid" ] && [ "$(core_pid)" = "$pid" ] || fail "the install restarted the Core"
    sudo "$CORE" service stop
    install_core "$NEW"
    wait_core "$NEW_VERSION"
}

changes_stopped_core() {
    sudo "$CORE" service stop --hold
    ! output=$("$CORE" service start 2>&1) || fail "a user with no sudo ended the hold"
    ! output=$(sudo "$CORE" service set port 6000 2>&1) \
        || fail "the Core took a port that browsers block"
    echo "$output"
    [ -f "$DIR/state/hold.json" ] || fail "the refused change ended the hold"
    sudo "$CORE" service set verbose on
    wait_core "$NEW_VERSION"
    [ ! -f "$DIR/state/hold.json" ] || fail "the hold is still there"
    sudo "$CORE" service set verbose off
    wait_core "$NEW_VERSION"
}

older_version() {
    local pid
    pid=$(core_pid)
    install_fails "$OLD" "the package is older than the installed Core"
    # The script refuses it too, for a tool with a version that Installer cannot read.
    ! run_script "$OLD" COMMAND_LINE_INSTALL=1 > "$WORK/script" 2>&1 \
        || fail "the script of an older package exited with 0"
    cat "$WORK/script"
    grep -qF "is older than the installed Core" "$WORK/script" \
        || fail "the script does not say why it refuses"
    [ "$(core_pid)" = "$pid" ] || fail "the refused install restarted the Core"
    [ "$(answer | jq -r .node_version)" = "$NEW_VERSION" ] || fail "the Core changed"
}

# Moves the data to another disk and back, as a person whose disk is full does. macOS
# lets every user open the files on a disk that is new to it.
moves_to_disk() {
    local key disk="/Volumes/Core data" new image="$WORK/disk.sparseimage" output
    new="$disk/Synnax Core"
    key=$(cluster)
    hdiutil create -quiet -type SPARSE -size 20g -fs APFS -volname "Core data" "$image"
    hdiutil attach -quiet -owners off "$image"
    ! output=$(sudo "$CORE" service move "$new" 2>&1) \
        || fail "the data moved to a disk that every user can open"
    grep -F "Ignore ownership" <<< "$output" || fail "the refusal says '$output'"
    sudo test ! -e "$new" || fail "the refused move left $new"

    sudo diskutil enableOwnership "$disk"
    sudo "$CORE" service move "$new"
    wait_move "$new"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "the Core started with new data"
    log_in "$WORK/password" > /dev/null || fail "the password changed"
    [ "$(stat -f "%Su %Lp" "$new")" = "root 700" ] \
        || fail "the new folder has the access $(stat -f "%Su %Lp" "$new")"
    wait_state
    [ "$(state core .data)" = "$new" ] || fail "the state names $(state core .data)"
    sudo test -e "$DATA" || fail "the move removed the old folder"

    # The Core of a disk that is not there makes no new data in its place.
    sudo "$CORE" service stop
    eject "$disk"
    ! output=$(sudo "$CORE" service start 2>&1) \
        || fail "the Core started without its disk"
    grep -F "$new is not there" <<< "$output" || fail "the start says '$output'"
    [ "$(state core .cause.type)" = data_missing ] \
        || fail "the cause in the state is $(state core .cause)"
    [ ! -e "$disk" ] || fail "the Core made a folder in place of its disk"
    # launchd starts the Core again until the disk is there.
    hdiutil attach -quiet -owners on "$image"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "the Core started with new data"

    sudo rm -rf "$DATA"
    sudo "$CORE" service move "$DATA"
    wait_move "$DATA"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "the Core started with new data"
    eject "$disk"
}

opens_the_tool() {
    local deadline=$((SECONDS + 60)) person
    person=$(stat -f %Su /dev/console)
    [ "$person" != root ] || fail "nobody is logged in to this Mac"
    run_script "$NEW"
    until pgrep -x -U "$person" synnax-manager > "$WORK/tool"; do
        [ $SECONDS -lt $deadline ] || fail "after 60 s, the tool is not open for $person"
        sleep 1
    done
    ! pgrep -x -U root synnax-manager || fail "root opened the tool"
    xargs kill < "$WORK/tool"
}

failed_update() {
    local key watcher
    sudo "$CORE" update undo --yes
    wait_core "$OLD_VERSION"
    key=$(cluster)
    sudo cp "$DATA/secrets.key" "$WORK/secrets.key"
    echo "no key" | sudo tee "$DATA/secrets.key" > /dev/null
    # The new Core reads the file after it starts the update of the data and before it
    # commits it. The old Core needs the right one again.
    sudo bash -c 'until [ -e "$1/UPDATE_FAILED" ]; do sleep 0.05; done
        cat "$2" > "$1/secrets.key"' _ "$DATA" "$WORK/secrets.key" &
    watcher=$!
    install_fails "$NEW" "the update of the data failed"
    sudo test -e "$DATA/UPDATE_FAILED" || {
        sudo kill "$watcher"
        fail "the update of the data did not fail"
    }
    wait_update "failed from $OLD_VERSION to $NEW_VERSION"
    wait_core "$OLD_VERSION"
    [ "$(cluster)" = "$key" ] || fail "Core $OLD_VERSION does not open its data again"
    wait_install_error "Update to Core $NEW_VERSION failed"

    sudo "$CORE" update retry
    install_core "$NEW"
    wait_update "done from $OLD_VERSION to $NEW_VERSION"
    wait_core "$NEW_VERSION"
}

# An update moves the old Core away, then moves the new one in its place. This is what a
# power loss between the two leaves.
lost_binary() {
    local key config
    key=$(cluster)
    config=$(hash_of "$CONFIG")
    sudo "$CORE" service stop
    sudo mv "$CORE" "$CORE.old"
    install_core "$NEW"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "the Core started with new data"
    [ "$(hash_of "$CONFIG")" = "$config" ] || fail "the install changed $CONFIG"
    log_in "$WORK/password" > /dev/null || fail "the password changed"
}

uninstall() {
    local key config
    key=$(cluster)
    # The settings of an install from before Cores encrypted connections, with the note
    # of a person. The command writes them only when the file is not there.
    sudo rm "$CONFIG"
    sudo "$CORE" service install --config "" --insecure
    echo "# Ask Ana first." | sudo tee -a "$CONFIG" > /dev/null
    config=$(hash_of "$CONFIG")
    uninstall_core
    [ ! -L "$LINK" ] || fail "$LINK is left"
    sudo test -e "$CONFIG" || fail "the uninstall removed the settings"
    sudo test -d "$DATA" || fail "the uninstall removed the data"
    install_core "$NEW"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "a new install does not open the kept data"
    [ "$(state core .setup)" = null ] || fail "a new install asks for a setup again"
    [ "$(hash_of "$CONFIG")" = "$config" ] || fail "the install changed $CONFIG"
    wait_state
    [ "$(state core '.addresses[0].secure')" = false ] \
        || fail "the install encrypted a Core that a person set up without it"
}

# An uninstall that cannot move the tool leaves the window, the job that answers it, and
# the command, so a person can try again with each.
uninstall_again() {
    local left
    sudo chflags uchg "$TOOL"
    if sudo "$CORE" service uninstall; then
        sudo chflags nouchg "$TOOL"
        fail "the uninstall kept the tool, but it reports no error"
    fi
    sudo chflags nouchg "$TOOL"
    for left in "$TOOL" "$CORE" "$LINK" "$JOBS/com.synnaxlabs.core.plist" \
        "$JOBS/com.synnaxlabs.core.control.plist"; do
        [ -e "$left" ] || fail "$left is gone"
    done
    launchctl print system/com.synnaxlabs.core.control > /dev/null \
        || fail "nothing answers the tool"
    uninstall_core
    [ ! -L "$LINK" ] || fail "$LINK is left"
    install_core "$NEW"
    wait_core "$NEW_VERSION"
}

# A person of the last stable release put the plain Core at $LINK and starts it in a
# terminal.
keeps_old_core() {
    local key pid
    uninstall_core
    sudo rm -rf "$DIR"
    sudo install -m 0755 "$STABLE" "$LINK"
    "$LINK" start --insecure --no-driver --data "$WORK/first" > "$WORK/first.log" \
        2>&1 &
    pid=$!
    wait_core "$(version_of "$STABLE")"
    key=$(cluster)
    echo "$key" > "$WORK/key"

    install_fails "$NEW" "another Core uses port $PORT"
    wait_install_error "port $PORT is in use by"
    cmp "$STABLE" "$LINK" || fail "the install changed $LINK"
    [ "$(cluster)" = "$key" ] || fail "the install stopped the Core that ran"
    kill "$pid"
    wait "$pid" || true
    # launchd starts the installed Core again until the port is free.
    wait_core "$NEW_VERSION"
    [ "$(cluster)" != "$key" ] || fail "the new Core opened the data of the old one"
    wait_tool "$NEW_VERSION"
}

# The steps of the docs that move the data of that Core to the service.
moves_data() {
    sudo "$CORE" service stop
    sudo mv "$DATA" "$DATA-empty"
    sudo cp -R "$WORK/first" "$DATA"
    sudo "$CORE" service start
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$(cat "$WORK/key")" ] || fail "the Core did not open the data"
    uninstall_core
    cmp "$STABLE" "$LINK" || fail "the uninstall changed $LINK"
}

# That Core has its settings in the file that it reads by default. The new Core goes on
# with them and with a copy of the data.
takes_over() {
    local config=/usr/local/synnax/config.yaml data="$WORK/old" key pid address
    sudo rm -rf "$DIR"
    sudo mkdir -p "${config%/*}"
    printf '%s\n' "data: $data" "insecure: true" "no-driver: true" \
        "log-file-path: ./synnax-logs/synnax.log" | sudo tee "$config"
    "$LINK" start > "$WORK/old.log" 2>&1 &
    pid=$!
    wait_core "$(version_of "$STABLE")"
    key=$(cluster)
    install_fails "$NEW" "a Core uses the data"
    wait_install_error "another Core uses the data in $data"
    kill "$pid"
    wait "$pid" || true
    install_core "$NEW"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "the new Core has other data"
    sudo test -s "$DIR/logs/synnax.log" || fail "the service has no log"
    address=$(ipconfig getifaddr en0) || fail "this Mac has no network"
    curl --silent --max-time 5 "http://$address:$PORT" > /dev/null \
        || fail "other computers cannot connect as before"
    uninstall_core
    # The old config file is still there, but the service has data of its own now.
    install_core "$NEW"
    wait_core "$NEW_VERSION"
    [ "$(cluster)" = "$key" ] || fail "a second install lost the data"
    uninstall_core
    sudo rm -rf "$DIR"
    # The old data did not change, so the old Core still opens it.
    "$LINK" start > "$WORK/old.log" 2>&1 &
    pid=$!
    wait_core "$(version_of "$STABLE")"
    [ "$(cluster)" = "$key" ] || fail "the old data is not there"
    kill "$pid"
    wait "$pid" || true
    sudo rm -rf "${config%/*}"
}

if [ -e "$DIR" ] || [ -e "$LINK" ] || [ -e "$TOOL" ]; then
    fail "This Mac has a Core or its data. Use a throwaway Mac."
fi

check "Installer shows its pages as text" pages
check "A fresh install starts the service" fresh_install
check "A new Core encrypts connections, and serves only this Mac" encrypted
check "The first setup replaces the password" first_setup
check "An install of a newer version updates the Core" update
check "An install of the same version keeps or starts the Core" same_version
check "New settings start a Core that is on hold" changes_stopped_core
check "An older package changes nothing" older_version
check "An administrator moves the data to another disk and back" moves_to_disk
check "An install with a window opens the tool for the logged in user" opens_the_tool
check "An update that fails puts the old Core back" failed_update
check "An install puts back a Core that an update lost" lost_binary
check "An uninstall keeps the settings and the data" uninstall
check "An uninstall that failed finishes later" uninstall_again
check "An install keeps the Core that a person starts in a terminal" keeps_old_core
check "The service opens the data of that Core" moves_data
check "An install takes over a Core with a config file" takes_over

if [ ${#FAILED[@]} != 0 ]; then
    printf 'Failed check: %s\n' "${FAILED[@]}"
    exit 1
fi
echo "All checks passed."
