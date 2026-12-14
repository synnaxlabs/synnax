#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Creates the AWS role the portal signs license keys with. Production and preview
# deployments of the Vercel project can assume it, through Vercel's OIDC tokens. Safe to
# rerun: it updates the trust policy in place, and adds the key at KEY_ALIAS to the
# signing policy while it keeps the keys the policy already grants. Needs jq and an AWS
# CLI identity that can manage IAM.
#
#   scripts/create_signing_role.sh

set -euo pipefail

# Prints a signing policy that grants the union of the keys in the policy given as $1
# (empty when there is none) and the key ARN given as $2. Resource may be a string or a
# list.
merge_sign_policy() {
    jq -cn --arg key "$2" --argjson old "${1:-null}" '{
      Version: "2012-10-17",
      Statement: [{
        Effect: "Allow",
        Action: ["kms:Sign", "kms:GetPublicKey"],
        Resource: (
          [$old.Statement? // [] | if type == "array" then .[] else . end
            | .Resource? // empty | if type == "array" then .[] else . end]
          + [$key] | unique
        )
      }]
    }'
}

VERCEL_TEAM="${VERCEL_TEAM:-synnax}"
PROJECT="${VERCEL_PROJECT:-portal}"
KEY_ALIAS="${KEY_ALIAS:-alias/synnax-license-signing}"
ROLE=portal-signer

ACCOUNT=$(aws sts get-caller-identity --query Account --output text)
ISSUER="oidc.vercel.com/$VERCEL_TEAM"
AUDIENCE="https://vercel.com/$VERCEL_TEAM"
PROVIDER_ARN="arn:aws:iam::$ACCOUNT:oidc-provider/$ISSUER"
KEY_ARN=$(
    aws kms describe-key --key-id "$KEY_ALIAS" --query KeyMetadata.Arn --output text
)

if ! aws iam get-open-id-connect-provider \
    --open-id-connect-provider-arn "$PROVIDER_ARN" > /dev/null 2>&1; then
    aws iam create-open-id-connect-provider \
        --url "https://$ISSUER" --client-id-list "$AUDIENCE" > /dev/null
fi

TRUST=$(
    cat << EOF
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": { "Federated": "$PROVIDER_ARN" },
    "Action": "sts:AssumeRoleWithWebIdentity",
    "Condition": {
      "StringEquals": {
        "$ISSUER:aud": "$AUDIENCE",
        "$ISSUER:sub": [
          "owner:$VERCEL_TEAM:project:$PROJECT:environment:production",
          "owner:$VERCEL_TEAM:project:$PROJECT:environment:preview"
        ]
      }
    }
  }]
}
EOF
)

if aws iam get-role --role-name "$ROLE" > /dev/null 2>&1; then
    aws iam update-assume-role-policy --role-name "$ROLE" --policy-document "$TRUST"
else
    aws iam create-role --role-name "$ROLE" --assume-role-policy-document "$TRUST" \
        > /dev/null
fi
ERR=$(mktemp)
trap 'rm -f "$ERR"' EXIT
if ! OLD=$(
    aws iam get-role-policy --role-name "$ROLE" --policy-name sign-licenses \
        --query PolicyDocument --output json 2> "$ERR"
); then
    grep -q NoSuchEntity "$ERR" || { cat "$ERR" >&2 && exit 1; }
    OLD=
fi
SIGN=$(merge_sign_policy "$OLD" "$KEY_ARN")
aws iam put-role-policy --role-name "$ROLE" --policy-name sign-licenses \
    --policy-document "$SIGN"

ROLE_ARN=$(aws iam get-role --role-name "$ROLE" --query Role.Arn --output text)
echo "Set these on the production and preview environments of the $PROJECT project:"
echo "  AWS_ROLE_ARN=$ROLE_ARN"
echo "  LICENSE_KMS_KEY_ARN=$KEY_ARN"
