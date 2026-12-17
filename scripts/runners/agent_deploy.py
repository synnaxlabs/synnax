#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Stops the agent on every running runner, or installs it and the GitHub runner's start
script at a commit on every runner, over SSM. The install also gives a host with the
USAGE_TAG tag the agent alone.

    uv run agent_deploy.py stop
    uv run agent_deploy.py install --commit <sha> --username controller --secure \
        --ca-cert <path>

Run on Sandbox-Windows by the Deploy - Runners workflow. The install starts each stopped
runner and leaves it up. It keeps the scaler off until it ends, so the scaler stops no
runner before its install, and stops the idle ones after. A stopped spot runner that AWS
has no capacity to start is skipped with a warning: agent_boot.py updates its agent when
it starts, but only a later install updates its start scripts and services.
"""

import argparse
import base64
import re
from collections.abc import Callable, Iterator, Mapping
from contextlib import contextmanager
from pathlib import Path
from typing import Protocol, TypedDict
from urllib.request import Request, urlopen

import synnax as sy
from botocore.exceptions import ClientError
from mypy_boto3_ssm.type_defs import CommandInvocationTypeDef

from agent_log import WINDOWS_RUNNER_DIRS
from aws import AWS
from common import Samples, Writes, add_connection_args, connect, parameter_store
from scaler import BEAT_WINDOW, SCALER_CMD, SCALER_ENABLED

SOURCE = "https://raw.githubusercontent.com/synnaxlabs/synnax/{}/scripts/runners"
IMDS = "http://169.254.169.254/latest"
POLL = 5 * sy.TimeSpan.SECOND
# Long enough for a stopped Windows runner to boot and take the commands.
TIMEOUT = 15 * sy.TimeSpan.MINUTE
UNFINISHED = {"Pending", "InProgress", "Delayed"}
GONE = {"shutting-down", "terminated"}
NO_CAPACITY = "InsufficientInstanceCapacity"
# Tags a host that has no GitHub runner with the name its agent reports under.
USAGE_TAG = "RunnerAgent"
NAME = re.compile(r"[A-Za-z0-9_]+")
SWITCH_TIMEOUT = 1 * sy.TimeSpan.MINUTE

# The runner name prefix and the labels each pool's runners register with, by the Name
# tag of their instances. The build bots also take C++ jobs, which wait on a full C++
# pool. Only the C++ bots take the Driver tests, which a build bot cannot build cold in
# time.
STARTS = {
    "ubuntu-build-new": (
        "ubuntu-build-bot",
        "self-hosted,linux,x64,ubuntu-build-bot,ubuntu-cpp-bot",
    ),
    "ubuntu-cpp-new": (
        "ubuntu-cpp-bot",
        "self-hosted,linux,x64,ubuntu-cpp-bot,ubuntu-driver-bot",
    ),
    "ubuntu": (
        "ubuntu-tester",
        "self-hosted,linux,x64,ubuntu-test-bot",
    ),
    "windows-build-new": (
        "windows-build-bot",
        "self-hosted,Windows,X64,windows-build-bot",
    ),
    "windows-tester-new": (
        "windows-tester",
        "self-hosted,Windows,X64,windows-test-bot",
    ),
}

STOP_LINUX = [
    "if systemctl cat runner-agent.service > /dev/null 2>&1; then "
    "systemctl stop runner-agent.service; fi"
]
# Stopping the task alone leaves the agent processes up.
STOP_WINDOWS = [
    "Stop-ScheduledTask -TaskName 'RunnerAgent' -ErrorAction Ignore",
    "$agent = 'runner-telemetry\\\\agent\\.py|[ \"]agent(_boot)?\\.py'",
    "Get-CimInstance Win32_Process | Where-Object { "
    "$_.Name -match 'python|uv|cmd' -and $_.CommandLine -match $agent } | "
    "ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction Ignore }",
]


def metadata(request: Request) -> bytes:
    with urlopen(request, timeout=5) as response:
        return bytes(response.read())


def public_hostname(fetch: Callable[[Request], bytes]) -> str:
    """The public DNS name of this instance, where the agents reach the Core."""
    token = fetch(
        Request(
            f"{IMDS}/api/token",
            method="PUT",
            headers={"X-aws-ec2-metadata-token-ttl-seconds": "60"},
        )
    ).decode()
    name = fetch(
        Request(
            f"{IMDS}/meta-data/public-hostname",
            headers={"X-aws-ec2-metadata-token": token},
        )
    )
    return name.decode().strip()


def check_pools(found: dict[str, dict]) -> None:
    """Checks that STARTS has a pool for every runner instance, before a deploy changes
    any of them.

    :raises LookupError: naming each runner instance whose Name tag has no pool.
    """
    unknown = sorted(
        f"{iid} ({info['tags'].get('Name', '')!r})"
        for iid, info in found.items()
        if "RunnerOS" in info["tags"]
        and info["state"] not in GONE
        and info["tags"].get("Name") not in STARTS
    )
    if unknown:
        raise LookupError(f"no runner pool for {', '.join(unknown)}")


def check_names(found: dict[str, dict]) -> None:
    """Checks that the USAGE_TAG value of every host is a name the install can pass on.

    :raises ValueError: naming each host whose tag value is not a name.
    """
    unnamed = sorted(
        f"{iid} ({info['tags'][USAGE_TAG]!r})"
        for iid, info in found.items()
        if USAGE_TAG in info["tags"]
        and info["state"] not in GONE
        and not NAME.fullmatch(info["tags"][USAGE_TAG])
    )
    if unnamed:
        raise ValueError(f"{USAGE_TAG} is not a name on {', '.join(unnamed)}")


def install_commands(
    *, commit: str, host: str, ca: str, info: dict
) -> tuple[list[str], list[str]]:
    """The Linux and Windows commands that run the install script of the commit on the
    instance info describes, which check_pools accepted. ca is the certificate of the
    Core in base64."""
    tags = info["tags"]
    source = SOURCE.format(commit)
    fetch = f"curl -fsSL -o /tmp/agent_install.sh {source}/agent_install.sh"
    install = f"bash /tmp/agent_install.sh {commit} {host} {ca}"
    if USAGE_TAG in tags:
        return [f"{fetch} && {install} --no-runner {tags[USAGE_TAG]}"], [
            "Write-Output 'No agent install for a Windows host with no runner'; exit 1"
        ]
    prefix, labels = STARTS[tags["Name"]]
    runners = ", ".join(f"'{d}'" for d in WINDOWS_RUNNER_DIRS)
    linux = [f"{fetch} && {install} {prefix} {labels}"]
    windows = [
        "[Net.ServicePointManager]::SecurityProtocol = "
        "[Net.SecurityProtocolType]::Tls12",
        "try { $install = (Invoke-WebRequest "
        f"'{source}/agent_install.ps1' -UseBasicParsing).Content; "
        f"& ([scriptblock]::Create($install)) -Commit '{commit}' -CoreHost '{host}' "
        f"-Ca '{ca}' -Prefix '{prefix}' -Labels '{labels}' "
        f"-Runners {runners} }} "
        "catch { Write-Output $_; exit 1 }",
    ]
    return linux, windows


class Invocations(TypedDict):
    CommandInvocations: list[CommandInvocationTypeDef]


class Commands(Protocol):
    def list_command_invocations(
        self, *, CommandId: str, InstanceId: str, Details: bool
    ) -> Invocations: ...


class Starter(Protocol):
    def start_instances(self, *, InstanceIds: list[str]) -> object: ...


class Fleet(Protocol):
    """The AWS calls run() makes, as aws.AWS has them."""

    @property
    def ec2(self) -> Mapping[str, Starter]: ...

    @property
    def ssm(self) -> Mapping[str, Commands]: ...

    def instances(self) -> dict[str, dict]: ...

    def run(
        self, iid: str, *, info: dict, linux: list[str], windows: list[str]
    ) -> str: ...


def invocation(aws: Fleet, *, region: str, command: str, iid: str) -> tuple[str, str]:
    """The status and the output of a command on an instance."""
    found = aws.ssm[region].list_command_invocations(
        CommandId=command, InstanceId=iid, Details=True
    )["CommandInvocations"]
    # SSM lists no invocation until the command reaches the instance.
    if not found:
        return "Pending", ""
    plugins = found[0]["CommandPlugins"]
    return found[0]["Status"], plugins[0]["Output"].strip() if plugins else ""


def reason(e: Exception) -> str:
    """The AWS error code of an error, or its type when AWS did not send it."""
    if isinstance(e, ClientError):
        return e.response["Error"]["Code"]
    return type(e).__name__


def run(
    aws: Fleet,
    *,
    commands: Callable[[dict], tuple[list[str], list[str]]],
    start_stopped: bool = False,
    usage_hosts: bool = False,
) -> bool:
    """Runs the Linux and Windows commands that commands gives for each runner's
    instance info on every running runner, and prints a line for each runner. With
    start_stopped, it first starts each stopped runner and leaves it up, and skips a
    spot runner that AWS has no capacity for with a warning on the workflow run. With
    usage_hosts, it also covers each host that has USAGE_TAG, and never starts one.

    :returns: whether the commands succeeded on every runner they were meant for.
    """
    results: dict[str, str] = {}
    outputs: dict[str, str] = {}
    sent: dict[str, str] = {}
    started: set[str] = set()
    skipped: set[str] = set()
    no_capacity: list[str] = []
    timer = sy.Timer()
    while True:
        runners = {
            i: r
            for i, r in aws.instances().items()
            if "RunnerOS" in r["tags"] or (usage_hosts and USAGE_TAG in r["tags"])
        }
        late = timer.elapsed() >= TIMEOUT
        for iid, info in runners.items():
            if iid in results:
                continue
            if iid in sent:
                status, output = invocation(
                    aws, region=info["region"], command=sent[iid], iid=iid
                )
                if status not in UNFINISHED or late:
                    results[iid], outputs[iid] = status, output
            elif info["running"]:
                linux, windows = commands(info)
                try:
                    sent[iid] = aws.run(iid, info=info, linux=linux, windows=windows)
                # SSM rejects an instance until its SSM agent is up.
                except Exception as e:
                    if late:
                        results[iid] = f"not sent, {reason(e)}"
            elif (
                not start_stopped or info["state"] in GONE or USAGE_TAG in info["tags"]
            ):
                results[iid] = info["state"]
                skipped.add(iid)
            elif info["state"] == "stopped" and iid not in started:
                try:
                    aws.ec2[info["region"]].start_instances(InstanceIds=[iid])
                    started.add(iid)
                except Exception as e:
                    results[iid] = f"not started, {reason(e)}"
                    if info["spot"] and reason(e) == NO_CAPACITY:
                        skipped.add(iid)
                        no_capacity.append(iid)
            elif late:
                results[iid] = info["state"]
        if all(iid in results for iid in runners):
            break
        sy.sleep(POLL)
    for iid in sorted(runners):
        print(f"{iid} {runners[iid]['tags'].get('Name', '')}: {results[iid]}")
        if results[iid] != "Success" and outputs.get(iid):
            print(outputs[iid])
    if started:
        print(f"Started {len(started)} runners. The scaler stops the idle ones.")
    if no_capacity:
        print(
            f"::warning::AWS has no spot capacity to start {', '.join(no_capacity)}. "
            "Each one updates its agent when it starts, but keeps its old start "
            "scripts and services. Deploy the agents again once they can start."
        )
    return all(results[i] == "Success" for i in runners if i not in skipped)


class Core(Writes, Protocol):
    """The part of the Core that switches the scaler and reads its state."""

    def read(self, tr: sy.TimeRange, channel: str, /) -> Samples: ...


def scaler_enabled(client: Core) -> bool | None:
    """The scaler state that the controller last reported, or None when the controller
    does not run."""
    now = sy.TimeStamp.now()
    beats = client.read(sy.TimeRange(now - BEAT_WINDOW, now), SCALER_ENABLED)
    return bool(beats[-1]) if len(beats) else None


def switch_scaler(client: Core, *, enabled: bool) -> None:
    writer = client.open_writer(sy.TimeStamp.now(), [SCALER_CMD])
    try:
        writer.write({SCALER_CMD: enabled})
    finally:
        writer.close()


@contextmanager
def scaler_paused(client: Core) -> Iterator[None]:
    """Keeps a scaler that is on turned off inside the block, then turns it on again.

    :raises TimeoutError: if the controller does not turn the scaler off.
    """
    enabled = scaler_enabled(client)
    if enabled is False:
        print(
            "The scaler was off before the deploy and stays off after it. Turn it on "
            f"with {SCALER_CMD}.",
            flush=True,
        )
    if not enabled:
        yield
        return
    switch_scaler(client, enabled=False)
    try:
        timer = sy.Timer()
        while scaler_enabled(client):
            if timer.elapsed() >= SWITCH_TIMEOUT:
                raise TimeoutError("The controller did not turn the scaler off")
            sy.sleep(sy.TimeSpan.SECOND)
        yield
    finally:
        switch_scaler(client, enabled=True)


def main() -> int:
    p = argparse.ArgumentParser(description=(__doc__ or "").split("\n", 1)[0])
    actions = p.add_subparsers(dest="action", required=True)
    actions.add_parser("stop")
    install = actions.add_parser("install")
    install.add_argument("--commit", required=True)
    add_connection_args(install)
    args = p.parse_args()
    aws = AWS()
    # Before the stop too, which the workflow runs ahead of the install.
    found = aws.instances()
    check_pools(found)
    check_names(found)
    if args.action == "stop":
        stop = (STOP_LINUX, STOP_WINDOWS)
        return 0 if run(aws, commands=lambda _: stop) else 1
    host = public_hostname(metadata)
    ca = base64.b64encode(Path(args.ca_cert).read_bytes()).decode()

    def install_on(info: dict) -> tuple[list[str], list[str]]:
        return install_commands(commit=args.commit, host=host, ca=ca, info=info)

    client = connect(args, store=parameter_store())
    try:
        with scaler_paused(client):
            passed = run(aws, commands=install_on, start_stopped=True, usage_hosts=True)
    finally:
        client.close()
    return 0 if passed else 1


if __name__ == "__main__":
    raise SystemExit(main())
