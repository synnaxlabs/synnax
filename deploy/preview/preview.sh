#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Manages the preview Cores on this host.
#
#   preview up <pr> <image> <sample image> [human|none <time> [<devices image>]]
#                             Starts or replaces the Core for a pull request, runs
#                             the sample image against it, and marks it as mark does.
#                             Each up makes a new password, which the site shows at
#                             /preview-login behind the GitHub login.
#                             It fails and changes nothing when <time> is more than
#                             25 minutes old, or older than the <time> of another up
#                             or down of the pull request, even one that still waits.
#                             At the cap, it first removes a preview: ones not marked
#                             human before ones marked human, and within each, the
#                             one deployed or viewed longest ago. With a devices
#                             image, the Core runs its embedded Driver with a higher
#                             memory limit, the simulators of the image's version
#                             run, and the image seeds devices and stopped tasks on
#                             them.
#   preview mark <pr> human|none <time>
#                             Sets whether a pull request waits on a human review, as
#                             its labels showed at <time> (Unix seconds). A mark older
#                             than the saved one changes nothing.
#   preview upgrade           Gets the wildcard certificate, restarts the GitHub login,
#                             rewrites the site of each preview, starts Caddy or
#                             recreates it when it runs another image or lacks its
#                             access log mount, and applies the CPU limit and priority
#                             to the running previews. Memory limits apply from the
#                             next deploy. It also sets how many commands the SSM agent
#                             runs and holds, which takes effect when the agent
#                             restarts.
#   preview down <pr> [<time>]
#                             Removes the Core for a pull request, closed at <time>
#                             (Unix seconds, default now). It does nothing when an up
#                             after <time> was sent, even one that still waits.
#   preview sweep             Removes every Core marked none and not deployed or
#                             viewed for the TTL, and renews the certificate when due.
#   preview notices           Prints the notices of removed previews, one per line:
#                             "<pr> <UTC time> evicted <pr that took its place>" or
#                             "<pr> <UTC time> expired".
#   preview ack [<pr> <UTC time>]...
#                             Deletes the notices that the pairs name.

set -euo pipefail

# shellcheck source=/dev/null
source "${PREVIEW_ENV:-/etc/synnax-preview.env}"
: "${PREVIEW_DOMAIN:?}" "${PREVIEW_SITES:?}" "${PREVIEW_TTL_DAYS:?}"
: "${PREVIEW_ZONE_ID:?}" "${PREVIEW_ACME:?}" "${PREVIEW_LOGIN_PARAMETERS:?}"
: "${PREVIEW_GITHUB_ORG:?}"
: "${PREVIEW_LICENSE_PARAMETER:?}" "${PREVIEW_REGION:?}"
: "${PREVIEW_MAX:?}" "${PREVIEW_CPUS:?}" "${PREVIEW_MEMORY:?}" "${PREVIEW_LOGS:?}"
: "${PREVIEW_GO_MEMORY:?}" "${PREVIEW_SIM_CPUS:?}" "${PREVIEW_SIM_MEMORY:?}"
: "${PREVIEW_DEVICES_MEMORY:?}"

NOTICES_LOCK=$PREVIEW_SITES/.notices.lock

# Holds the password of the preview of pull request $1. Its site shows it behind the
# GitHub login, so it must never reach the output, which CI prints in a public log.
password_file() { echo "$PREVIEW_SITES/pr-$1.password"; }

# Saves a new random password for pull request $1.
create_password() {
    (
        umask 077
        od -An -N16 -tx1 /dev/urandom | tr -d ' \n' > "$(password_file "$1")"
    )
}

container() { echo "synnax-pr-$1"; }

# A devices image carries the hash of its simulator sources in this label.
SIM_LABEL=synnax.preview.sim

# Each deploy pulls a new image, so the replaced one must go or the disk fills.
prune_images() { docker image prune --all --force > /dev/null; }

# Caddy reads no Console that a site stopped naming, so the reload frees it.
reload_caddy() {
    docker exec caddy caddy reload --config /etc/caddy/Caddyfile "$@"
    prune_consoles
}

# One wildcard certificate covers every preview, so a new preview never counts against
# the Let's Encrypt limit for the domain.
CERT=$PREVIEW_ACME/certificates/_.$PREVIEW_DOMAIN
LEGO=goacme/lego:v5.10.3
LEGO+=@sha256:0fa29493509862be957ae838f71b1694dc62f57bd39deedad339b9d62d43bbf3
CADDY=caddy:2.11.9
CADDY+=@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7

AUTH=auth.$PREVIEW_DOMAIN
OAUTH2_PROXY=quay.io/oauth2-proxy/oauth2-proxy:v7.15.6
OAUTH2_PROXY+=@sha256:c3415e8660af553f5e18f5d90db050614c02493c0ac6260ac59442f6d9b12048

parameter() {
    aws ssm get-parameter --region "$PREVIEW_REGION" --name "$1" --with-decryption \
        --query Parameter.Value --output text
}

# Starts the GitHub login that every preview site checks. Its cookie is on the parent
# domain, so one sign-in covers every preview.
start_login() {
    OAUTH2_PROXY_CLIENT_ID=$(parameter "$PREVIEW_LOGIN_PARAMETERS/client-id")
    OAUTH2_PROXY_CLIENT_SECRET=$(parameter "$PREVIEW_LOGIN_PARAMETERS/client-secret")
    OAUTH2_PROXY_COOKIE_SECRET=$(parameter "$PREVIEW_LOGIN_PARAMETERS/cookie-secret")
    export OAUTH2_PROXY_CLIENT_ID OAUTH2_PROXY_CLIENT_SECRET OAUTH2_PROXY_COOKIE_SECRET
    docker pull --quiet "$OAUTH2_PROXY" > /dev/null
    docker rm --force login > /dev/null
    docker run --detach --name login --network preview --restart unless-stopped \
        --env OAUTH2_PROXY_CLIENT_ID --env OAUTH2_PROXY_CLIENT_SECRET \
        --env OAUTH2_PROXY_COOKIE_SECRET "$OAUTH2_PROXY" --provider=github \
        --github-org="$PREVIEW_GITHUB_ORG" --email-domain='*' \
        --http-address=0.0.0.0:4180 --reverse-proxy --upstream=static://202 \
        --redirect-url="https://$AUTH/oauth2/callback" \
        --cookie-domain=".$PREVIEW_DOMAIN" --whitelist-domain=".$PREVIEW_DOMAIN" \
        > /dev/null
    cat > "$PREVIEW_SITES/auth.caddy" << SITE
$AUTH {
    tls $CERT.crt $CERT.key
    reverse_proxy login:4180
}
SITE
}

cert_hash() { sha256sum "$CERT.crt" 2> /dev/null || true; }

# Gets the certificate, or renews it when it is due. The host may send DNS only to the
# VPC resolver, so lego checks the challenge record there and not at the name servers
# of the zone. lego gets the role from the instance metadata, which only the host
# network can reach.
renew_cert() {
    docker run --rm --network host --volume "$PREVIEW_ACME:/acme" \
        --env AWS_REGION="$PREVIEW_REGION" \
        --env AWS_HOSTED_ZONE_ID="$PREVIEW_ZONE_ID" "$LEGO" run --accept-tos \
        --no-random-sleep --dns route53 --dns.resolvers 169.254.169.253:53 \
        --dns.propagation.disable-ans --domains "*.$PREVIEW_DOMAIN" --path /acme
}

# Prints "<pr> <deployed>" for each preview.
previews() {
    docker ps --all --filter label=synnax.preview \
        --format '{{.Label "synnax.preview"}} {{.Label "synnax.preview.deployed"}}'
}

mark_file() { echo "$PREVIEW_SITES/pr-$1.human"; }

marked_human() { [[ $(cut -d' ' -f2 "$(mark_file "$1")" 2> /dev/null) == human ]]; }

# A preview deployed before marks and access logs existed has neither, so nothing
# shows whether it waits on a review or gets views. The sweep keeps it until its next
# deploy writes a mark.
marked_none() { [[ $(cut -d' ' -f2 "$(mark_file "$1")" 2> /dev/null) == none ]]; }

# Notices stay on the host until a deploy job posts them and sends ack, so a run that
# is cancelled or fails before it posts them loses none.
NOTICES=$PREVIEW_SITES/notices
TIME='^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'

notice() {
    (
        flock 8
        echo "$1 $(date -u +%Y-%m-%dT%H:%M:%SZ) $2" >> "$NOTICES"
    ) 8> "$NOTICES_LOCK"
}

# Prints the later of deployed time $2 and the last view of pull request $1. A
# preview's access log changes on each request, so its time is the last view.
active() {
    local log="$PREVIEW_LOGS/pr-$1.log"
    if [[ -f $log ]] && (($(date -r "$log" +%s) > $2)); then
        date -r "$log" +%s
    else
        echo "$2"
    fi
}

# Prints the pull requests of the previews other than $1, in the order up evicts them.
eviction_order() {
    local pr deployed human
    previews | while read -r pr deployed; do
        if [[ $pr == "$1" ]]; then continue; fi
        human=0
        if marked_human "$pr"; then human=1; fi
        echo "$pr $human $(active "$pr" "$deployed")"
    done | sort -k2,2n -k3,3n | cut -d' ' -f1
}

check_pr() {
    if [[ ! $1 =~ ^[0-9]+$ ]]; then
        echo "invalid pull request number: $1" >&2
        exit 1
    fi
}

mark() {
    local file saved
    check_pr "$1"
    if [[ ! $2 =~ ^(human|none)$ || ! $3 =~ ^[0-9]+$ ]]; then
        echo "invalid review mark: $2 $3" >&2
        exit 1
    fi
    file=$(mark_file "$1")
    saved=$(cut -d' ' -f1 "$file" 2> /dev/null || echo 0)
    if (($3 >= saved)); then echo "$3 $2" > "$file"; fi
}

# Caddy reads the Console of each preview under its configuration mount. Each deploy
# copies the Console to a new folder, and the file of pull request $1 names the one its
# site serves, so a failed deploy leaves the old site whole.
CONSOLES=${PREVIEW_SITES%/*}/console
CONSOLE_LABEL=synnax.preview.console
console_file() { echo "$PREVIEW_SITES/pr-$1.console"; }
console_dir() { cat "$(console_file "$1")" 2> /dev/null || true; }

# Puts the Console of sample image $2 in place for pull request $1. A sample image with
# no Console label has none, so the Core serves its own.
put_console() {
    local file dir id
    file=$(console_file "$1")
    docker pull --quiet "$2" > /dev/null
    if [[ $(docker image inspect -f "{{index .Config.Labels \"$CONSOLE_LABEL\"}}" \
        "$2") != true ]]; then
        rm -f "$file"
        return
    fi
    mkdir -p "$CONSOLES"
    id=$(docker create "$2")
    dir=$CONSOLES/pr-$1-$id
    if ! docker cp "$id:/console" "$dir"; then
        docker rm "$id" > /dev/null
        rm -rf "$dir"
        echo "could not copy the Console out of $2" >&2
        exit 1
    fi
    docker rm "$id" > /dev/null
    echo "$dir" > "$file.new"
    mv "$file.new" "$file"
}

# Removes the Consoles that no site serves.
prune_consoles() {
    local used dir
    used=$(cat "$PREVIEW_SITES"/pr-*.console 2> /dev/null || true)
    for dir in "$CONSOLES"/pr-*; do
        if [[ -e $dir ]] && ! grep -qxF "$dir" <<< "$used"; then rm -rf "$dir"; fi
    done
}

# The Content-Security-Policy that the Core sends with the Console's HTML.
CSP="default-src 'self'; script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval'; "
CSP+="style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; "
CSP+="font-src 'self' data:; connect-src 'self' data: http: https: ws: wss:; "
CSP+="worker-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; "
CSP+="frame-src 'none'; frame-ancestors 'none'"

# Prints the routes of the site of pull request $1. A Caddy reload closes every proxied
# websocket unless delayed, so without the delay one preview's deploy breaks the streams
# of all the others. With a Console in place, Caddy serves it as the Core serves its
# embedded one, and sends the Core only the paths the Core owns.
site_routes() {
    local core dir file newline=$'\n'
    # A preview from before random passwords has no file, so it gets no login page.
    # Caddy reads the file at each request.
    file=$(password_file "$1")
    if [[ -f $file ]]; then
        cat << ROUTES
    handle /preview-login {
        header Cache-Control no-store
        respond "Username: synnax
Password: {file.$file}

The test users have the same password."
    }
ROUTES
    fi
    core="reverse_proxy $(container "$1"):9090 {
        stream_close_delay 1h
    }"
    dir=$(console_dir "$1")
    if [[ -z $dir || ! -d $dir ]]; then
        echo "    $core"
        return
    fi
    # A path with no extension gets the app shell, and a missing file answers 404.
    cat << ROUTES
    @core path /api/* /console/update/*
    handle @core {
        ${core//$newline/$newline    }
    }
    handle {
        root * $dir
        encode zstd gzip
        header X-Content-Type-Options nosniff
        @hashed path_regexp (^|/)assets/
        @unhashed not path_regexp (^|/)assets/
        header @hashed {
            Cache-Control "public, max-age=31536000, immutable"
            match status 2xx
        }
        header @unhashed Cache-Control no-store
        @page not path_regexp \.[^/]*$
        @html path *.html
        header @page Content-Security-Policy "$CSP"
        header @html Content-Security-Policy "$CSP"
        rewrite @page /index.html
        file_server
    }
ROUTES
}

# Routes the site of pull request $1 to its Core, behind the GitHub login.
write_site() {
    local routes
    routes=$(site_routes "$1")
    cat > "$PREVIEW_SITES/pr-$1.caddy" << SITE
pr-$1.$PREVIEW_DOMAIN {
    tls $CERT.crt $CERT.key
    log {
        output file $PREVIEW_LOGS/pr-$1.log
    }
    forward_auth login:4180 {
        uri /oauth2/auth
        @signed_out status 401
        handle_response @signed_out {
            redir * https://$AUTH/oauth2/start?rd={scheme}://{host}{uri}
        }
    }
$routes
}
SITE
}

# A preview that runs for days can use all of its CPU limit. With the lowest priority,
# the running previews and simulators leave most of the CPU to a deploy.
PREVIEW_SHARES=2

# Holds the simulator container that pull request $1 uses.
sim_file() { echo "$PREVIEW_SITES/pr-$1.sim"; }

# Prints the simulator container of devices image $1. Each version of the simulator
# sources gets its own container, so a deploy never replaces the simulators that other
# previews read from.
sim_name() {
    local hash
    hash=$(docker image inspect -f "{{index .Config.Labels \"$SIM_LABEL\"}}" "$1")
    if [[ ! $hash =~ ^[0-9a-f]{12,}$ ]]; then
        echo "devices image $1 has no simulator label" >&2
        exit 1
    fi
    echo "preview-sim-${hash:0:12}"
}

# Starts simulator container $1 from devices image $2, unless it runs with the current
# limits, so a limit change reaches it on the next deploy.
start_sim() {
    local limits="$PREVIEW_SIM_CPUS $PREVIEW_SIM_MEMORY" have
    have=$(docker inspect -f \
        "{{.State.Running}} {{index .Config.Labels \"$SIM_LABEL.limits\"}}" "$1" \
        2> /dev/null || true)
    if [[ $have == "true $limits" ]]; then return; fi
    docker rm --force "$1" > /dev/null 2>&1 || true
    docker run --detach --name "$1" --network preview --restart unless-stopped \
        --memory "$PREVIEW_SIM_MEMORY" --memory-swap "$PREVIEW_SIM_MEMORY" \
        --cpus "$PREVIEW_SIM_CPUS" --cpu-shares "$PREVIEW_SHARES" \
        --log-opt max-size=10m --label "$SIM_LABEL.limits=$limits" "$2" \
        devices/simulate.py "$1" > /dev/null
}

# Removes the simulator containers that no preview uses.
prune_sims() {
    local sim used
    used=$(cat "$PREVIEW_SITES"/pr-*.sim 2> /dev/null || true)
    for sim in $(docker ps --all --filter "label=$SIM_LABEL.limits" \
        --format '{{.Names}}'); do
        if ! grep -qxF "$sim" <<< "$used"; then docker rm --force "$sim" > /dev/null; fi
    done
}

# A deploy that has not started this long after CI read the labels does nothing. CI waits
# 600 s longer than this, so a deploy that starts in time ends before CI stops waiting.
STALE_SECONDS=${PREVIEW_STALE_SECONDS:-1500}

# Holds the <time> of the newest up or down sent for a pull request. An eviction keeps
# it, so a late up cannot bring back an older image or a closed preview.
request_file() { echo "$PREVIEW_SITES/pr-$1.deployed"; }

newest_request() { cat "$(request_file "$1")" 2> /dev/null || echo 0; }

# Records an up or down for pull request $1 at <time> $2. It runs before the command
# waits for its turn, so a deploy that a newer one replaces ends as soon as its turn
# comes.
request() {
    local file
    check_pr "$1"
    if [[ ! $2 =~ ^[0-9]+$ ]]; then
        echo "invalid time: $2" >&2
        exit 1
    fi
    file=$(request_file "$1")
    (
        flock 8
        if (($2 > $(newest_request "$1"))); then
            # A waiting command can read the file at any time.
            echo "$2" > "$file.new"
            mv "$file.new" "$file"
        fi
    ) 8> "$PREVIEW_SITES/.requests.lock"
}

# True when container $1 stopped since it was created. Docker starts it again, so its
# state does not show the stop.
core_stopped() { [[ $(docker inspect -f '{{.RestartCount}}' "$1") != 0 ]]; }

# Prints each stop of the Core for pull request $1 and the end of its log before the
# first one, without its secrets, because CI prints the output in a public log. SSM cuts
# a long output at the end, so only the last 16000 bytes of the log go out.
report_core() {
    local name created count stops stop log args=()
    name=$(container "$1")
    read -r created count \
        <<< "$(docker inspect -f '{{.Created}} {{.RestartCount}}' "$name")"
    # Docker reads whole seconds, so the next one keeps a stop in this second.
    stops=$(docker events --since "$created" --until "$(($(date +%s) + 1))" \
        --filter "container=$name" --filter event=die --filter event=oom \
        --format '{{.TimeNano}} {{.Action}} {{index .Actor.Attributes "exitCode"}}')
    echo "Core for pull request $1: $count restarts. Stops (time, event, exit code):"
    echo "${stops:-none}"
    # Docker reads a time with a fraction as <seconds>.<nanoseconds>.
    stop=$(awk '$2 == "die" { n = length($1)
        print substr($1, 1, n - 9) "." substr($1, n - 8); exit }' <<< "$stops")
    if [[ -n $stop ]]; then args=(--until "$stop"); fi
    # Not --tail, which can count the lines after the stop.
    log=$(docker logs ${args[@]+"${args[@]}"} "$name" 2>&1 | tail -n 200)
    log=${log//"$SYNNAX_PASSWORD"/***}
    log=${log//"$SYNNAX_LICENSE_KEY"/***}
    tail -c 16000 <<< "$log"
}

# Ends an up that exits with status $2 for pull request $1. A Core whose deploy fails
# keeps running, so it gets the low priority too.
finish_up() {
    if (($2 != 0)); then report_core "$1" || true; fi
    docker update --cpu-shares "$PREVIEW_SHARES" "$(container "$1")" > /dev/null
}

up() {
    local pr=$1 image=$2 sample=$3 at=${5:-0} devices=${6:-} name sim
    check_pr "$pr"
    if ((at > 0 && $(date +%s) - at > STALE_SECONDS)); then
        echo "the deploy is stale: CI stopped waiting for it" >&2
        exit 1
    fi
    if ((at < $(newest_request "$pr"))); then
        echo "the deploy is stale: a newer run deploys or removes it" >&2
        exit 1
    fi
    mark "$pr" "${4:-none}" "$at"
    name=$(container "$pr")
    # An unlicensed Core rejects every request but login. The license and the image come
    # first, so a failure to get either leaves every running Core in place.
    SYNNAX_LICENSE_KEY=$(parameter "$PREVIEW_LICENSE_PARAMETER")
    export SYNNAX_LICENSE_KEY
    docker pull --quiet "$image"
    local order others=() other i
    # A plain assignment, so a failed listing stops the deploy before the cap.
    order=$(eviction_order "$pr")
    if [[ -n $order ]]; then
        while read -r other; do others+=("$other"); done <<< "$order"
    fi
    for ((i = 0; i <= ${#others[@]} - PREVIEW_MAX; i++)); do
        # Written first, so a failed removal still gets a notice.
        notice "${others[i]}" "evicted $pr"
        # No prune here: it would delete the image pulled above.
        remove "${others[i]}"
    done
    local flags=(--listen 0.0.0.0:9090 --insecure --mem) memory=$PREVIEW_MEMORY
    # The embedded Driver and its mapped binary need more memory.
    if [[ -z $devices ]]; then
        flags+=(--no-driver)
    else
        memory=$PREVIEW_DEVICES_MEMORY
    fi
    docker rm --force "$name" > /dev/null
    # The Core, the sample, and the devices seed read the password from the environment.
    create_password "$pr"
    SYNNAX_PASSWORD=$(cat "$(password_file "$pr")")
    export SYNNAX_PASSWORD
    # In-memory storage: each deploy starts from an empty Core.
    docker run --detach --name "$name" --network preview --restart unless-stopped \
        --memory "$memory" --memory-swap "$memory" \
        --cpus "$PREVIEW_CPUS" --env SYNNAX_LICENSE_KEY \
        --env GOMEMLIMIT="$PREVIEW_GO_MEMORY" \
        --env SYNNAX_PASSWORD \
        --label synnax.preview="$pr" --label synnax.preview.deployed="$(date +%s)" \
        "$image" "${flags[@]}" > /dev/null
    # shellcheck disable=SC2064
    trap "finish_up $pr \$?" EXIT
    prune_images
    # Pulled after the prune, which would delete it.
    if [[ -n $devices ]]; then
        docker pull --quiet "$devices" > /dev/null
        sim=$(sim_name "$devices")
        start_sim "$sim" "$devices"
        echo "$sim" > "$(sim_file "$pr")"
    else
        rm -f "$(sim_file "$pr")"
    fi
    prune_sims
    for _ in $(seq 60); do
        if docker exec "$name" curl -fsS -o /dev/null -X POST \
            -H "Content-Type: application/json" -d '{}' \
            http://localhost:9090/api/v1/connectivity/check; then
            put_console "$pr" "$sample"
            write_site "$pr"
            reload_caddy
            # The lock stays held through the load, so another up cannot evict the Core
            # while the sample still needs it.
            docker run --rm --network preview --memory "$PREVIEW_MEMORY" \
                --cpus "$PREVIEW_CPUS" --env SYNNAX_PASSWORD \
                "$sample" "http://$name:9090"
            # Under an init process the seed is not PID 1, so its alarm can stop it.
            if [[ -n $devices ]]; then
                docker run --rm --init --network preview \
                    --memory "$PREVIEW_SIM_MEMORY" --cpus "$PREVIEW_CPUS" \
                    --env SYNNAX_PASSWORD "$devices" \
                    devices/seed.py "http://$name:9090" "$sim"
            fi
            # A restart empties the Core, so the loaded data is gone.
            if core_stopped "$name"; then
                echo "Core for pull request $pr stopped during its deploy" >&2
                exit 1
            fi
            return
        fi
        if core_stopped "$name"; then break; fi
        sleep 2
    done
    echo "Core for pull request $pr did not start" >&2
    exit 1
}

remove() {
    docker rm --force "$(container "$1")" > /dev/null
    rm -f "$PREVIEW_SITES/pr-$1.caddy" "$PREVIEW_LOGS/pr-$1.log" "$(mark_file "$1")" \
        "$(sim_file "$1")" "$(password_file "$1")"
    reload_caddy
    rm -f "$(console_file "$1")"
    prune_consoles
}

down() {
    # The pull request reopened and a newer run deploys it.
    if ((${2:-$(date +%s)} < $(newest_request "$1"))); then return; fi
    remove "$1"
    prune_sims
    prune_images
}

AGENT_CONFIG=${PREVIEW_AGENT_CONFIG:-/etc/amazon/ssm/amazon-ssm-agent.json}
AGENT_WORKERS='"CommandWorkersLimit" : 60'
AGENT_BUFFER='"CommandWorkerBufferLimit" : 100'

# A command that waits for its turn holds a worker, so with the 5 workers of the default
# a burst of deploys also holds back notices, which needs no turn, and the newer deploy
# that replaces a waiting one. A waiting command takes about 15 MB. The agent drops a
# command that its buffer cannot hold, and SSM can send it again later than CI waits.
configure_agent() {
    sed -e "s/\"CommandWorkersLimit\" : [0-9]*/$AGENT_WORKERS/" \
        -e "s/\"CommandWorkerBufferLimit\" : [0-9]*/$AGENT_BUFFER/" \
        "$AGENT_CONFIG.template" > "$AGENT_CONFIG.new"
    grep -qF "$AGENT_WORKERS" "$AGENT_CONFIG.new"
    grep -qF "$AGENT_BUFFER" "$AGENT_CONFIG.new"
    mv "$AGENT_CONFIG.new" "$AGENT_CONFIG"
}

upgrade() {
    local have preview pr sim
    renew_cert
    start_login
    # A running preview gets its site in the current form, so it needs no redeploy.
    previews | while read -r pr _; do write_site "$pr"; done
    # No Caddy container yet, on a new host, reads as no image and no mounts.
    have=$(docker inspect -f \
        '{{.Config.Image}} {{range .Mounts}}{{.Destination}} {{end}}' caddy \
        2> /dev/null || true)
    if [[ $have != "$CADDY "* || " $have " != *" $PREVIEW_LOGS "* ]]; then
        mkdir -p "$PREVIEW_LOGS"
        docker pull --quiet "$CADDY" > /dev/null
        docker rm --force caddy > /dev/null
        docker run --detach --name caddy --network preview --restart unless-stopped \
            --publish 443:443 --volume /etc/caddy:/etc/caddy:ro \
            --volume "$PREVIEW_LOGS:$PREVIEW_LOGS" --volume caddy_data:/data \
            "$CADDY" > /dev/null
    else
        reload_caddy --force
    fi
    # A running Core cannot get GOMEMLIMIT, so a lower memory limit could kill it.
    for preview in $(docker ps --all --quiet --filter label=synnax.preview); do
        docker update --cpus "$PREVIEW_CPUS" --cpu-shares "$PREVIEW_SHARES" \
            "$preview" > /dev/null
    done
    for sim in $(docker ps --all --quiet --filter "label=$SIM_LABEL.limits"); do
        docker update --cpu-shares "$PREVIEW_SHARES" "$sim" > /dev/null
    done
    configure_agent
}

sweep() {
    local cutoff pr deployed before
    cutoff=$(($(date +%s) - PREVIEW_TTL_DAYS * 86400))
    previews | while read -r pr deployed _; do
        if ! marked_none "$pr" || (($(active "$pr" "$deployed") >= cutoff)); then
            continue
        fi
        notice "$pr" expired
        down "$pr"
    done
    # A failed deploy can leave a pulled image that no container uses.
    prune_images
    before=$(cert_hash)
    renew_cert
    # Caddy loads a changed certificate file only on a forced reload.
    if [[ $(cert_hash) != "$before" ]]; then reload_caddy --force; fi
}

notices() { if [[ -f $NOTICES ]]; then cat "$NOTICES"; fi; }

ack() {
    local rest
    if (($# % 2)); then
        echo "usage: preview ack [<pr> <UTC time>]..." >&2
        exit 2
    fi
    while (($#)); do
        check_pr "$1"
        if [[ ! $2 =~ $TIME ]]; then
            echo "invalid notice time: $2" >&2
            exit 1
        fi
        if [[ -f $NOTICES ]]; then
            rest=$(awk -v pr="$1" -v at="$2" '!($1 == pr && $2 == at)' "$NOTICES")
            if [[ -n $rest ]]; then echo "$rest" > "$NOTICES"; else rm "$NOTICES"; fi
        fi
        shift 2
    done
}

case "${1:-}" in
    up) request "$2" "${6:-0}" ;;
    down) request "$2" "${3:-$(date +%s)}" ;;
esac

# One command at a time, so a sweep never removes a preview that up just replaced.
# notices and ack touch only the notices, so they take their own lock and never wait
# behind a deploy.
if [[ ${1:-} == notices || ${1:-} == ack ]]; then
    exec 9> "$NOTICES_LOCK"
else
    exec 9> "$PREVIEW_SITES/.lock"
fi
flock 9

case "${1:-}" in
    up) up "$2" "$3" "${4:-}" "${5:-}" "${6:-}" "${7:-}" ;;
    mark) mark "$2" "${3:-}" "${4:-}" ;;
    upgrade) upgrade ;;
    down) down "$2" "${3:-}" ;;
    sweep) sweep ;;
    notices) notices ;;
    ack) ack "${@:2}" ;;
    *)
        echo "usage: preview up <pr> <image> <sample image>" \
            "[human|none <time> [<devices image>]]" \
            "| mark <pr> human|none <time> | upgrade | down <pr> | sweep" \
            "| notices | ack [<pr> <UTC time>]..." >&2
        exit 2
        ;;
esac
