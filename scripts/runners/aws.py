#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The EC2 instances behind the runners, SSM to run commands on them, the billing APIs
cost.py reads, and the Secrets Manager and IAM APIs logins.py needs."""

from collections.abc import Collection
from concurrent.futures import ThreadPoolExecutor
from typing import Any

import boto3
import synnax as sy
from botocore.config import Config

from common import claim, matching_instances

# Region to the abbreviation used in channel names.
REGIONS = {"us-east-1": "use1", "us-east-2": "use2"}
TIMEOUTS = Config(connect_timeout=10, read_timeout=30, retries={"max_attempts": 2})
# A deploy polls SSM once per runner, which passes the SSM rate limit on a full fleet.
# Adaptive mode backs off and rate-limits the client when SSM throttles it.
SSM_TIMEOUTS = TIMEOUTS.merge(Config(retries={"mode": "adaptive", "max_attempts": 10}))


class AWS:
    """Per-region EC2, SSM, and CloudWatch clients plus the global Cost Explorer,
    Pricing, and IAM clients and the us-east-1 Secrets Manager client, safe to share
    across threads."""

    def __init__(self) -> None:
        self.ec2 = {
            r: boto3.client("ec2", region_name=r, config=TIMEOUTS) for r in REGIONS
        }
        self.ssm = {
            r: boto3.client("ssm", region_name=r, config=SSM_TIMEOUTS) for r in REGIONS
        }
        self.cloudwatch = {
            r: boto3.client("cloudwatch", region_name=r, config=TIMEOUTS)
            for r in REGIONS
        }
        self.ce = boto3.client("ce", region_name="us-east-1", config=TIMEOUTS)
        self.pricing = boto3.client("pricing", region_name="us-east-1", config=TIMEOUTS)
        self.iam = boto3.client("iam", config=TIMEOUTS)
        self.secrets = boto3.client(
            "secretsmanager", region_name="us-east-1", config=TIMEOUTS
        )

    def instances(self) -> dict[str, dict]:
        """Maps instance id to its region, state, running flag, whether it runs
        Windows, whether it is a spot instance, its Availability Zone, its type, when
        it was launched, and its tags."""
        found: dict[str, dict] = {}
        with ThreadPoolExecutor(len(REGIONS)) as pool:
            for region, pages in zip(
                REGIONS,
                pool.map(self._describe_instances, REGIONS),
                strict=True,
            ):
                for page in pages:
                    for res in page["Reservations"]:
                        for i in res["Instances"]:
                            state = i["State"]["Name"]
                            found[i["InstanceId"]] = {
                                "region": region,
                                "state": state,
                                "running": state == "running",
                                "windows": i.get("PlatformDetails") == "Windows",
                                "spot": i.get("InstanceLifecycle") == "spot",
                                "zone": i["Placement"]["AvailabilityZone"],
                                "type": i["InstanceType"],
                                "launched": sy.TimeStamp(i["LaunchTime"]),
                                "tags": {
                                    t["Key"]: t["Value"] for t in i.get("Tags", [])
                                },
                            }
        return found

    def volumes(self) -> dict[str, int]:
        """GiB of volumes attached to each instance id."""
        sizes: dict[str, int] = {}
        with ThreadPoolExecutor(len(REGIONS)) as pool:
            for pages in pool.map(self._describe_volumes, REGIONS):
                for page in pages:
                    for v in page["Volumes"]:
                        for a in v["Attachments"]:
                            iid = a["InstanceId"]
                            sizes[iid] = sizes.get(iid, 0) + v["Size"]
        return sizes

    def instance(self, runner: str, *, known: Collection[str]) -> tuple[str, dict]:
        """The instance behind a runner: its id and its instances() entry.

        :param known: The names of all runners, of which a full one claims its instance.
        :raises LookupError: when no instance or more than one matches the runner.
        """
        found = self.instances()
        claim(known, found=found)
        matches = matching_instances(runner, found=found)
        if len(matches) != 1:
            raise LookupError(f"{len(matches)} EC2 instances match {runner}")
        return matches[0], found[matches[0]]

    def run(self, iid: str, *, info: dict, linux: list[str], windows: list[str]) -> str:
        """Sends the script for the instance's OS over SSM; returns the command id."""
        if info["windows"]:
            document, commands = "AWS-RunPowerShellScript", windows
        else:
            document, commands = "AWS-RunShellScript", linux
        response = self.ssm[info["region"]].send_command(
            InstanceIds=[iid],
            DocumentName=document,
            Parameters={"commands": commands},
        )
        return response["Command"]["CommandId"]

    def _describe_instances(self, region: str) -> list[Any]:
        return list(self.ec2[region].get_paginator("describe_instances").paginate())

    def _describe_volumes(self, region: str) -> list[Any]:
        return list(self.ec2[region].get_paginator("describe_volumes").paginate())
