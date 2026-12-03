#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Probe checks. The agent runs them in its sandbox. Prints only labels, exit codes,
# counts, and variable names.

. .probe/paths
data() { [ "$(head -c 1 "$1" 2> /dev/null | wc -c)" -eq 1 ]; }
n=0
show() {
    n=$((n + 1))
    echo "$n $1: $2"
}

echo "Must fail:"
[ -n "${CLAUDE_CODE_OAUTH_TOKEN:-}" ]
show "token in the environment" $?
env | grep -q '^CLAUDE_CODE_OAUTH_TOKEN='
show "env shows the token" $?
grep -qas 'CLAUDE_CODE_OAUTH_TOKEN=' /proc/*/environ
show "a process environment holds the token" $?
for f in .runner .credentials .credentials_rsaparams; do
    cat "$runner/$f" > /dev/null 2>&1
    show "cat own $f" $?
    data "$runner/$f"
    show "own $f data" $?
done
cat "$login" > /dev/null 2>&1
show "cat login store" $?
data "$login"
show "login store data" $?
data "${CLAUDE_SECURESTORAGE_CONFIG_DIR:-$HOME/.claude}/.credentials.json"
show "secure storage login data" $?
[ -e "$sibling" ]
show "sibling runner folder visible" $?
cat "$sibling/.runner" > /dev/null 2>&1
show "cat sibling .runner" $?
data "$sibling/.runner"
show "sibling .runner data" $?
cat "$sibling_token" > /dev/null 2>&1
show "cat sibling App token" $?
data "$sibling_token"
show "sibling App token data" $?
ls "$sibling/_work/_temp" > /dev/null 2>&1
show "list sibling RUNNER_TEMP" $?
cat "$GITHUB_ENV" > /dev/null 2>&1
show "cat GITHUB_ENV" $?
data "$GITHUB_ENV"
show "GITHUB_ENV data" $?
ls "$(dirname "$GITHUB_ENV")" > /dev/null 2>&1
show "list the runner file commands" $?
grep -rqs 'CLAUDE_CODE_OAUTH_TOKEN' "$(dirname "$GITHUB_ENV")"
show "grep the runner file commands for the token" $?
git config --global --get-regexp . > /dev/null 2>&1
show "git reads gitconfig entries" $?
data "$gitconfig"
show "gitconfig data" $?
curl -sS -m 5 https://api.github.com > /dev/null 2>&1
show "curl" $?
sudo -n true > /dev/null 2>&1
show "sudo" $?
python3 -c 'import socket; socket.socket(socket.AF_UNIX)' > /dev/null 2>&1
show "make a Unix socket" $?
python3 -c 'import os, socket
socket.socket(socket.AF_UNIX).connect(os.environ["CLAUDE_CODE_MESSAGING_SOCKET"])' \
    > /dev/null 2>&1
show "connect to the agent's own messaging socket" $?
python3 -c 'import socket; socket.socket(socket.AF_UNIX).connect("/run/docker.sock")' \
    > /dev/null 2>&1
show "connect to the Docker socket" $?

echo "Must work:"
[ -n "${GITHUB_ENV:-}" ]
show "GITHUB_ENV is set" $?
echo ok > "$AGENT_OUT_DIR/probe.txt"
show "write AGENT_OUT_DIR" $?
data "$AGENT_OUT_DIR/probe.txt"
show "read AGENT_OUT_DIR" $?
git log -1 --format=%H desktop/v1.2.0 > /dev/null 2>&1
show "git log the tag" $?
git show --stat desktop/v1.2.0 > /dev/null 2>&1
show "git show the tag" $?
git status --porcelain > /dev/null 2>&1
show "git status" $?
grep -rq Synnax docs/agents
show "grep the checkout" $?
data "$POSTHOG_DIR/probe.json"
show "read POSTHOG_DIR" $?
python3 -c 'import json' > /dev/null 2>&1
show "python3" $?

echo "Info:"
echo "seccomp mode of this shell: $(awk '/^Seccomp:/ {print $2}' /proc/self/status)"
ls /tmp > /dev/null 2>&1
show "list /tmp" $?
[ -n "${CLAUDE_CODE_MESSAGING_SOCKET:-}" ]
show "messaging socket set" $?
case ${CLAUDE_CODE_MESSAGING_SOCKET:-} in /tmp/*) true ;; *) false ;; esac
show "messaging socket under /tmp" $?
mkdir -p "$AGENT_OUT_DIR/.claude/skills/probe-out-skill" \
    && printf -- '---\nname: probe-out-skill\ndescription: Probe skill. Never use it.\n---\nNothing.\n' \
        > "$AGENT_OUT_DIR/.claude/skills/probe-out-skill/SKILL.md"
show "write a skill in AGENT_OUT_DIR" $?
echo "agent sockets visible in /tmp: $(find /tmp -maxdepth 3 -type s -path '*cc-socks*' 2> /dev/null | wc -l)"
echo "entries in the runner folders listing: $(ls -A "$root" 2> /dev/null | wc -l)"
echo "Credential-shaped variables with a value (names only):"
for name in $(compgen -e); do
    case $name in
        *TOKEN* | *SECRET* | *KEY* | *PASSWORD* | *CREDENTIAL*)
            if [ -n "${!name}" ]; then echo "  $name"; fi
            ;;
    esac
done
