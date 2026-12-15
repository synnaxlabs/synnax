#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Starts the runners of the control host that Terraform created. Run it with AWS access
# and a GitHub CLI login that administers the organization's runners, after the App
# secret has a value (see control.tf).
#
# Usage:
#   control.sh start  Makes the control-runners group if it is missing, then starts
#                     the host's runner services, as many as its `runners` tag. Each
#                     service registers its own one-time runner before each job. It
#                     never stops a service, and is safe to run again.

set -euo pipefail

if [ "${1:-}" != start ]; then
    echo "Usage: control.sh start" >&2
    exit 1
fi

ORG=synnaxlabs
REPO=$ORG/synnax
GROUP=control-runners
export AWS_REGION=${AWS_REGION:-us-east-1}

# A pull_request job runs at refs/pull/N/merge, and a group's workflow list matches only
# exact refs, so the group allows every workflow of this one repository. A job reaches
# these runners only through the `control` label.
group=$(gh api "orgs/$ORG/actions/runner-groups" --paginate \
    --jq ".runner_groups[] | select(.name == \"$GROUP\") | .id")
if [ -z "$group" ]; then
    repo_id=$(gh api "repos/$REPO" --jq .id)
    jq -n --arg name "$GROUP" --argjson repo "$repo_id" '{
        name: $name, visibility: "selected", selected_repository_ids: [$repo],
        allows_public_repositories: true, restricted_to_workflows: false
    }' | gh api "orgs/$ORG/actions/runner-groups" -X POST --input - > /dev/null
    echo "Made the $GROUP runner group for $REPO"
fi

tag() { echo "Tags[?Key==\`$1\`]|[0].Value"; }
read -r id runners <<< "$(aws ec2 describe-instances --output text \
    --filters Name=tag:Name,Values=synnax-control-runner \
    Name=instance-state-name,Values=pending,running \
    --query "Reservations[].Instances[].[InstanceId,$(tag runners)]")"
if [ -z "$id" ]; then
    echo "No running control host in $AWS_REGION" >&2
    exit 1
fi
if [[ ! $runners =~ ^[1-9][0-9]*$ ]]; then
    echo "The control host has no runners tag: run terraform apply" >&2
    exit 1
fi
until [ "$(aws ssm describe-instance-information --output text \
    --filters "Key=InstanceIds,Values=$id" \
    --query 'InstanceInformationList[0].PingStatus')" = Online ]; do
    sleep 10
done

# Waits for the bootstrap, which exits 2 on errors it recovered from. A service needs
# its user and folders to exist when it starts. SSM runs the script with sh.
script="set -eu
cloud-init status --wait > /dev/null || [ \$? = 2 ]
for i in \$(seq $runners); do
    user=control-\$i
    id -u \$user > /dev/null 2>&1 \\
        || useradd --no-create-home --home-dir /home/\$user --shell /bin/bash \$user
    install -d -o \$user -g \$user -m 700 /home/\$user /opt/control-runners/\$user
    systemctl enable --now control-runner@\$i
done"
command_id=$(aws ssm send-command --instance-ids "$id" --output text \
    --document-name AWS-RunShellScript --query Command.CommandId \
    --parameters "$(jq -n --arg c "$script" \
        '{commands: [$c], executionTimeout: ["3600"]}')")
while :; do
    status=$(aws ssm get-command-invocation --command-id "$command_id" \
        --instance-id "$id" --output text --query Status 2> /dev/null || true)
    case $status in
        "" | Pending | InProgress | Delayed) sleep 15 ;;
        *) break ;;
    esac
done
if [ "$status" != Success ]; then
    aws ssm get-command-invocation --command-id "$command_id" \
        --instance-id "$id" --output text --query StandardErrorContent >&2
    exit 1
fi
echo "Started $runners runners on $id in $GROUP"
