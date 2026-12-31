#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Starts the EC2 instance behind a runner.

    uv run ec2_on.py windows-build-bot-i-0f44

dispatch.py calls run() when 1 is written to <runner>_ec2_cmd.
"""

import argparse
from collections.abc import Callable, Collection
from pathlib import Path

from aws import AWS
from registry import STATE_FILE, known_runners


def run(runner: str, *, aws: AWS, known: Collection[str]) -> None:
    iid, info = aws.instance(runner, known=known)
    aws.ec2[info["region"]].start_instances(InstanceIds=[iid])


def main(*, create_aws: Callable[[], AWS] = AWS, registry: Path = STATE_FILE) -> None:
    p = argparse.ArgumentParser(description=(__doc__ or "").split("\n", 1)[0])
    p.add_argument("runner", help="runner name, e.g. windows-build-bot-i-0f44")
    runner = p.parse_args().runner
    run(runner, aws=create_aws(), known=known_runners(registry))


if __name__ == "__main__":
    main()
