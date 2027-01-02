#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Polls GitHub and EC2 every --interval and writes the fleet's state to Synnax.
Also runs the scaler, the gate, and the cost fetch, and creates every channel below
plus the agents' channels, for each new runner too, unless --no-create-channels.

Per-runner channels, written on change:

    <runner>_gh            int8 on gh_time:
                               -1  channel exists but neither GitHub nor EC2 lists the
                                   runner
                                0  offline, or deleted from GitHub by the scaler
                                1  online and idle
                                2  online and busy
    <runner>_ec2           bool on ec2_time: instance running
    <runner>_state_uptime  int32 on state_uptime_time: seconds idle or busy, else
                           since the instance launched
    <runner>_events        string on its own index, written only on job and step
                           transitions
    <runner>_ec2_cmd       bool on its own index, for dispatch.py
    <runner>_gh_cmd        same
    <runner>_gh_state      bool on gh_state_time: the last gh_cmd sent

Pool channels (pools.py), int32, written on change. <pool> is one of ubuntu_build,
ubuntu_cpp, ubuntu_test, win_build, win_test, macos_build, and total. On
runner_pool_time:

    runner_<pool>_queued      jobs waiting
    runner_<pool>_busy        runners on a job
    runner_<pool>_idle        runners online with no job
    runner_<pool>_starting    instances on their way up
    runner_<pool>_offline     the rest of the pool

On runner_pool_wait_time:

    runner_<pool>_queue_wait  seconds the oldest waiting job has waited

Cost channels (cost.py), float32 on the cost_query_time index. The totals come
from a fetch every 6 h; every channel is written each minute, with live runner rates:

    cost_<window>                     the account, <window> one of 1d, 7d, mtd, 30d,
                                      90d, lm (last month), ytd, 365d
    cost_<region>_<window>            per region: use1, use2, global
    cost_<region>_<service>_<window>  per service: ec2, ec2_other, s3, ssm,
                                      cloudwatch, other
    cost_<type>_<window>              per instance type seen in the account
    <any of the above>_net            the same with credits applied
    hours_<region>_<window>           EC2 instance hours
    cost_month_remaining_forecast     AWS's forecast, today to month end
    month_hours_remaining             hours from the write to month end
    cost_fetched_at                   timestamp of the last fetch
    <runner>_cost_per_hour            list price plus volumes, 0 while stopped, live
    <runner>_ebs_cost_per_hour        the volume share
    <runner>_cost_1d_est              price times hours ran yesterday
    <runner>_cost_mtd_est             the same for the month through yesterday

Sums, errors, and month projections are calculated channels, see cost.calculated().

Job starts and finishes arrive as workflow_job webhooks on --webhook-port (9091),
checked against GH_WEBHOOK_SECRET; steps are polled from five running runs per
cycle, and the queue is rebuilt from the API every 5 minutes. Runner names and labels
persist in registry.json so a removed runner keeps reporting.

Scaler (scaler.py): starts stopped runners when jobs wait 15 s in their pool, deletes
the GitHub registration of runners idle past --idle-cooldown (1 min) and drains them,
and once a drained runner is offline, deletes its registration again and stops its
instance.
An offline runner counts as idle when it is drained or its instance is up longer than
--boot-grace (4 min). --scale sets the start state (enabled); runner_scaler_cmd switches
it at runtime, runner_scaler_enabled beats the state, runner_scaler_history stores its
log on runner_scaler_history_time.

Reruns (reruns.py): when the instance of a scaled runner stops during its job without
a stop from the scaler, such as by a spot interruption, reruns the failed jobs of the
run once it completes, on its first attempt only and never for a merge group run. Logs
to runner_scaler_history.

Fail fast (fail_fast.py): cancels a merge group's CI run on its first failed job, and
starts Merge - Rerun on the first attempt. Logs to runner_scaler_history.

Seats (seats.py): starts a stopped agent, review, or issue seat when a job that asks for
its labels queues, or when such a job waits FULL_AFTER while every up seat is busy, on a
login it picks (logins.py). The scaler switch holds these starts too, and they log to
runner_scaler_history.

Gate (gate.py): fans global_gh_cmd out to every <runner>_gh_cmd, disconnecting the
fleet from GitHub without stopping instances. --gh sets the start state (enabled);
runner_gh_global_set and runner_gh_log as above.

Both write commands at authority 254 for the instant of a write, so the Console
(255) always wins.

Own channels: runner_controller_heartbeat (true every 5 s, false on clean exit and
while the last 3 polls all failed), runner_controller_log (every line logged here).

Reads the GH_APP_ID, GH_APP_KEY, GH_WEBHOOK_SECRET, and SYNNAX_PASSWORD secrets (see
common.secret).
Needs AWS credentials from the boto3 chain that may DescribeInstances, DescribeVolumes,
DescribeSpotPriceHistory, StartInstances and tag the seats, cloudwatch:GetMetricData,
ce:GetCostAndUsage, ce:GetCostForecast, pricing:GetProducts, ssm:GetParameter on
/runners/*, iam:GetRole on the seat role, and list and tag the logins in Secrets
Manager.
"""

import argparse
import os
from collections.abc import Callable
from concurrent.futures import Future, ThreadPoolExecutor, wait as futures_wait
from pathlib import Path
from typing import Protocol

import synnax as sy

from aws import AWS
from common import (
    BUSY,
    IDLE,
    MISSING,
    OFFLINE,
    ChannelCreateError,
    Channels,
    Creator,
    ReadsLatest,
    Streams,
    Writes,
    add_connection_args,
    channel_name,
    command_channels,
    connect,
    ec2_channels,
    gh_channels,
    instance_for,
    instance_status,
    matching_instances,
    parameter_store,
    seconds,
    secret,
    shield,
)
from cost import QUERY_TIME, Cost, Lister
from events import Events
from fail_fast import FailFast
from gate import (
    DRAIN_TIMEOUT,
    GATE_CMD,
    GATE_ENABLED,
    GATE_ENABLED_TIME,
    GATE_LOG,
    Gate,
)
from github import GitHub, Send, send
from heartbeat import Heartbeat
from jobs import Jobs
from log import Log
from logins import SEAT_ROLE, Logins
from pools import (
    POOL_TIME,
    POOLS,
    WAIT_TIME,
    PoolReport,
    count_channels,
    pool_counts,
    pool_of,
    pool_waits,
    wait_channels,
)
from publisher import Publisher, Stamped, on_change
from registry import STATE_FILE, RunnerRegistry
from reruns import STATE_FILE as RERUNS_FILE, Reruns
from scaler import (
    SCALER_CMD,
    SCALER_ENABLED,
    SCALER_ENABLED_TIME,
    SCALER_LOG,
    START_GRACE,
    Scaler,
)
from seats import FULL_AFTER, Seats
from subscription import Subscription
from uptime import Uptime
from webhook import Webhook

GH_TIME = "gh_time"
EC2_TIME = "ec2_time"
HEARTBEAT = "runner_controller_heartbeat"
LOG = "runner_controller_log"
WEBHOOK_PORT = 9091
FAILED_POLLS = 3

# A runtime switch: what a command channel enables, its heartbeat, its log name.
Toggle = tuple[Scaler | Gate, Heartbeat, str]


def resolve(futures: list[Future]) -> list:
    """Waits for the futures in short slices so Ctrl+C can land on Windows, where an
    unbounded wait defers the interrupt until the work finishes."""
    while not all(f.done() for f in futures):
        futures_wait(futures, timeout=0.25)
    return [f.result() for f in futures]


def scaled_states(
    runners: set[str], *, labels: dict[str, set[str]], found: dict[str, dict]
) -> dict[str, str]:
    """The EC2 state of the instance of each runner in a pool the scaler scales."""
    states: dict[str, str] = {}
    for r in runners:
        pool = pool_of(labels.get(r, set()))
        iid = instance_for(r, found=found)
        if pool is not None and POOLS[pool].scaled and iid is not None:
            states[r] = found[iid]["state"]
    return states


def fleet_status(
    listed: dict[str, int], *, labels: dict[str, set[str]], found: dict[str, dict]
) -> dict[str, int]:
    """The status GitHub lists for each runner, and offline for a runner GitHub does not
    list that has an EC2 instance, such as one whose registration the scaler deleted."""
    return {
        r: OFFLINE for r in labels if instance_for(r, found=found) is not None
    } | listed


class Core(Writes, Streams, Protocol):
    """The part of the Core that the controller writes and streams."""


class Controller:
    """One poll cycle: fetch GitHub and EC2 concurrently, refresh channels when the
    runner set changes, publish status and events, and let the gate and the scaler
    act. Owns the status writer, the events writer, and the switch subscription;
    after reset() the next cycle reopens them."""

    def __init__(
        self,
        *,
        client: Core,
        channels: Channels,
        github: GitHub,
        aws: AWS,
        runners: RunnerRegistry,
        jobs: Jobs,
        cost: Cost,
        scaler: Scaler,
        seats: Seats,
        gate: Gate,
        log: Log,
        webhook: Webhook,
        reruns: Reruns,
        fail_fast: FailFast,
    ) -> None:
        self.channels = channels
        self.github = github
        self.aws = aws
        self.runners = runners
        self.jobs = jobs
        self.cost = cost
        self.scaler = scaler
        self.seats = seats
        self.gate = gate
        self.log = log
        self.webhook = webhook
        self.reruns = reruns
        self.fail_fast = fail_fast
        self.pool = ThreadPoolExecutor(8)
        self.known: set[str] = set()
        # Runners whose short name matches more than one instance.
        self.clashing: set[str] = set()
        # What the writer carries, so a fetch that adds a type retargets first.
        self.cost_channels: set[str] = set()
        self.uptime = Uptime(client=client, channels=channels, report=log.error)
        self.status = Publisher(
            client=client, name="Controller", channels=[], report=log.error
        )
        self.last_gh: dict[str, int] = {}
        self.last_ec2: dict[str, bool] = {}
        self.pool_report = PoolReport(publisher=self.status)
        self.cost_pending: dict[str, float] = {}
        self.events = Events(
            client=client, channels=channels, runners=set(), report=log.error
        )
        self.commands = Subscription(
            client=client,
            name="switches",
            channels=[SCALER_CMD, GATE_CMD],
            report=log.error,
        )

    def start_seats(self, found: dict[str, dict]) -> None:
        """Starts the seats that the queued jobs wait for, given the instances found."""
        self.seats.step(
            queued=[job.labels for job in self.jobs.queued.values()],
            found=found,
            enabled=self.scaler.enabled,
            stuck=self.jobs.stuck(after=FULL_AFTER),
            connected=self.gate.enabled,
        )

    def report_clashes(self, found: dict[str, dict]) -> None:
        """Logs each runner that starts to match more than one instance. Such a runner
        is not started or stopped until one instance is left."""
        clashing = {
            r
            for r in self.runners.snapshot()
            if len(matching_instances(r, found=found)) > 1
        }
        for r in sorted(clashing - self.clashing):
            self.log(f"[ERROR] {r} matches more than one EC2 instance, not scaling it")
        self.clashing = clashing

    def cycle(self, timer: sy.Timer) -> None:
        # An instance the read finds running still ran at the start of the read.
        found_at = sy.TimeStamp.now()
        (listed, labels), found = self.fetch()
        self.runners.add(labels, found=found)
        labels = self.runners.labels()
        self.report_clashes(found)
        status = fleet_status(listed, labels=labels, found=found)
        cost = self.cost.step(
            sy.TimeStamp.now(), known=self.runners.snapshot(), found=found
        )
        if (
            self.runners.snapshot() != self.known
            or not cost.keys() <= self.cost_channels
        ):
            self.refresh_channels(found)
        deliveries = self.webhook.drain()
        events = self.jobs.apply(deliveries)
        self.jobs.resync(sy.TimeStamp.now())
        # Ahead of the steps that can raise, because the next cycle does not get these
        # jobs again.
        self.fail_fast.step(
            [
                *(
                    d["workflow_job"]
                    for d in deliveries
                    if d.get("action") == "completed"
                ),
                *self.jobs.drain_unsuccessful(),
            ],
            now=sy.TimeStamp.now(),
        )
        for runner, lines in self.jobs.poll().items():
            events.setdefault(runner, []).extend(lines)
        events = {r: lines for r, lines in events.items() if r in self.known}
        queued = self.jobs.counts()
        # Stamped once every call that can block is done, so the samples cannot land
        # before the writer this frame opens.
        now = sy.TimeStamp.now()
        states = {r: status.get(r, MISSING) for r in self.known}
        values = {channel_name("gh", runner=r): v for r, v in states.items()}
        counts = {v: list(states.values()).count(v) for v in states.values()}
        ec2_values = {
            channel_name("ec2", runner=r): v
            for r, v in instance_status(self.known, found=found).items()
        }
        self.uptime.update(states, found=found, now=now)
        samples = [
            *on_change(GH_TIME, last=self.last_gh, current=values, now=now),
            *on_change(EC2_TIME, last=self.last_ec2, current=ec2_values, now=now),
        ]
        if cost:
            self.cost_pending = cost
        if self.cost_pending:
            samples.append(Stamped(QUERY_TIME, at=now, values=self.cost_pending))
        if samples and self.status.write_stamped(samples):
            self.last_gh, self.last_ec2, self.cost_pending = values, ec2_values, {}
        self.events.write(events)
        self.gate.step(self.known)
        # A closed gate would disconnect whatever the scaler started.
        booting = self.scaler.step(
            known=self.known,
            status=status,
            labels=labels,
            queued=queued if self.gate.enabled else {},
            due=(
                self.jobs.counts(now=sy.TimeStamp.now(), waited=START_GRACE)
                if self.gate.enabled
                else {}
            ),
            found=found,
            running=set(self.jobs.active),
            # An unread queue looks empty, which would stop runners jobs wait for.
            stops=self.jobs.ready,
        )
        self.start_seats(found)
        now = sy.TimeStamp.now()
        self.reruns.step(
            cut=self.jobs.cut_short(now),
            states=scaled_states(self.known, labels=labels, found=found),
            found_at=found_at,
            commanded=self.scaler.commander.commanded,
            now=now,
        )
        self.pool_report.step(
            ready=self.jobs.ready,
            counts=pool_counts(
                status=status, labels=labels, queued=queued, booting=booting
            ),
            waits=pool_waits(self.jobs.waits(now)),
            now=now,
        )
        self.log(
            f"busy={counts.get(BUSY, 0)} "
            f"idle={counts.get(IDLE, 0)} offline={counts.get(OFFLINE, 0)} "
            f"missing={counts.get(MISSING, 0)} "
            f"ec2_running={sum(ec2_values.values())} "
            f"queued={sum(queued.values())} "
            f"events={sum(len(v) for v in events.values())} "
            f"hooks={self.webhook.received} "
            f"poll={timer.elapsed().seconds:.2f}s"
        )

    def fetch(self) -> list:
        """GitHub runner status and EC2 instances, queried concurrently."""
        return resolve(
            [
                self.pool.submit(self.github.runner_status),
                self.pool.submit(self.aws.instances),
            ]
        )

    def refresh_channels(self, found: dict[str, dict]) -> None:
        """Creates the per-runner channels and moves the writers onto the current
        runner set."""
        self.known = self.runners.snapshot()
        cost = self.cost.channels()
        self.cost_channels = set(cost)
        groups = {
            GH_TIME: gh_channels(self.known),
            EC2_TIME: ec2_channels(self.known),
            QUERY_TIME: cost,
            POOL_TIME: count_channels(),
            WAIT_TIME: wait_channels(),
        }
        for time, channels in groups.items():
            self.channels.timed(time, channels=channels)
        for name, expression in self.cost.calculated(found).items():
            self.channels.calculated(name, expression=expression)
        self.uptime.retarget(self.known)
        for name in command_channels(self.known):
            self.channels.timed(f"{name}_time", channels={name: sy.DataType.BOOLEAN})
        self.channels.agent(self.known)
        self.status.retarget_timed(groups)
        self.events.retarget(self.known)

    def reset(self) -> None:
        """Closes the cycle's resources after a failure; the next cycle reopens
        them."""
        for r in (self.status, self.events, self.commands):
            r.close()

    def close(self) -> None:
        self.pool.shutdown(wait=False)
        self.cost.close()
        self.uptime.stop()
        self.scaler.close()
        self.gate.close()
        self.webhook.close()
        self.reset()


class Health:
    """Whether the polls work: false once FAILED_POLLS fail in a row, until one
    succeeds."""

    def __init__(self) -> None:
        self.failures = 0

    def record(self, *, failed: bool) -> None:
        self.failures = self.failures + 1 if failed else 0

    def healthy(self) -> bool:
        return self.failures < FAILED_POLLS


def wait_for_cmds(
    commands: Subscription, *, remaining: sy.TimeSpan, toggles: dict[str, Toggle]
) -> None:
    """Sleeps out the rest of the poll interval reading the switch subscription,
    applying toggle writes as they arrive. Drains pending writes even when no time
    remains, so slow polls cannot lock out the switches. Short reads keep Ctrl+C
    responsive on Windows."""
    timer = sy.Timer()
    while True:
        left = remaining - timer.elapsed()
        frame = commands.read(timeout=max(min(left, sy.TimeSpan.SECOND), DRAIN_TIMEOUT))
        if frame is None:
            if left <= DRAIN_TIMEOUT:
                return
            continue
        for channel, (target, enabled, name) in toggles.items():
            series = frame.get(channel)
            if series is None or len(series) == 0:
                continue
            state = bool(series[-1])
            if state != target.enabled:
                target.enabled = state
                target.log(f"{name} enabled" if state else f"{name} disabled")
                enabled.beat()


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description=(__doc__ or "").split("\n", 1)[0])
    add_connection_args(p)
    p.add_argument(
        "--interval",
        type=seconds,
        default=5 * sy.TimeSpan.SECOND,
        help="seconds between polls",
    )
    p.add_argument(
        "--scale",
        choices=("disabled", "enabled"),
        default="enabled",
        help="scaler start state; while disabled, decisions print without writing",
    )
    p.add_argument(
        "--idle-cooldown",
        type=seconds,
        default=1 * sy.TimeSpan.MINUTE,
        help="idle seconds before the scaler stops a runner",
    )
    p.add_argument(
        "--boot-grace",
        type=seconds,
        default=4 * sy.TimeSpan.MINUTE,
        help="seconds after launch before an offline runner counts as idle",
    )
    p.add_argument(
        "--gh",
        choices=("disabled", "enabled"),
        default="enabled",
        help="gate start state; while disabled, runners are disconnected from GitHub",
    )
    p.add_argument(
        "--webhook-port",
        type=int,
        default=WEBHOOK_PORT,
        help="port the workflow_job listener serves on",
    )
    return p.parse_args()


class Store(Creator, Lister, Protocol):
    """The channel calls that main() and what it builds make."""


class Connection(Core, ReadsLatest, Protocol):
    """The part of the Core that main() and what it builds use."""

    @property
    def channels(self) -> Store: ...

    def close(self) -> object: ...


def main(
    *,
    connect: Callable[..., Connection] = connect,
    create_aws: Callable[[], AWS] = AWS,
    send: Send = send,
    registry: Path = STATE_FILE,
    reruns: Path = RERUNS_FILE,
) -> None:
    args = parse_args()
    store = parameter_store()
    github = GitHub(
        secret("GH_APP_ID", store=store), secret("GH_APP_KEY", store=store), send=send
    )
    client = connect(args, store=store)
    channels = Channels(client=client, enabled=args.create_channels)
    log = Log(client=client, channels=channels, channel=LOG)
    health = Health()
    alive = Heartbeat(
        client=client, channels=channels, name=HEARTBEAT, value=health.healthy
    )
    channels.virtual(SCALER_CMD, data_type=sy.DataType.BOOLEAN)
    channels.timed(f"{GATE_CMD}_time", channels={GATE_CMD: sy.DataType.BOOLEAN})
    gate = Gate(
        client=client,
        channels=channels,
        log=Log(client=client, channels=channels, channel=GATE_LOG),
        enabled=args.gh == "enabled",
    )
    scaler_log = Log(
        client=client, channels=channels, channel=SCALER_LOG, persisted=True
    )
    scaler = Scaler(
        client=client,
        cooldown=args.idle_cooldown,
        boot_grace=args.boot_grace,
        log=scaler_log,
        gate=gate,
        github=github,
        enabled=args.scale == "enabled",
    )
    toggles: dict[str, Toggle] = {
        SCALER_CMD: (
            scaler,
            Heartbeat(
                client=client,
                channels=channels,
                name=SCALER_ENABLED,
                value=lambda: scaler.enabled,
                time=SCALER_ENABLED_TIME,
            ),
            "scaler",
        ),
        GATE_CMD: (
            gate,
            Heartbeat(
                client=client,
                channels=channels,
                name=GATE_ENABLED,
                value=lambda: gate.enabled,
                time=GATE_ENABLED_TIME,
            ),
            "gate",
        ),
    }
    # Required, so a misconfigured deploy fails at startup instead of serving a
    # listener that accepts unsigned posts.
    webhook = Webhook(
        secret=secret("GH_WEBHOOK_SECRET", store=store),
        port=args.webhook_port,
        report=log.error,
    )
    aws = create_aws()
    runners = RunnerRegistry(registry)
    runners.add(github.runner_status()[1], found=aws.instances())
    cost = Cost(log=log, aws=aws)
    cost.create_state(client, known=runners.snapshot())
    resync_pool = ThreadPoolExecutor(1)
    controller = Controller(
        client=client,
        channels=channels,
        github=github,
        aws=aws,
        runners=runners,
        jobs=Jobs(github=github, log=log, pool=resync_pool),
        cost=cost,
        scaler=scaler,
        seats=Seats(
            aws=aws,
            logins=Logins(
                secrets=aws.secrets,
                role=aws.iam.get_role(RoleName=SEAT_ROLE)["Role"]["RoleId"],
            ),
            log=scaler_log,
        ),
        gate=gate,
        log=log,
        webhook=webhook,
        reruns=Reruns(github=github, log=scaler_log, path=reruns),
        fail_fast=FailFast(github=github, log=scaler_log),
    )
    try:
        while True:
            timer = sy.Timer()
            try:
                controller.cycle(timer)
            except ChannelCreateError:
                raise
            except Exception as e:
                log.error("poll", e)
                controller.reset()
                health.record(failed=True)
            else:
                health.record(failed=False)
            wait_for_cmds(
                controller.commands,
                remaining=args.interval - timer.elapsed(),
                toggles=toggles,
            )
    finally:
        shield()
        resync_pool.shutdown(wait=False)
        controller.close()
        for _, enabled, _ in toggles.values():
            enabled.stop()
        alive.stop()
        log.close()
        client.close()


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        # Skips joining pool threads stuck in network waits; the heartbeat 0 and the
        # writer closes already ran in main's finally.
        os._exit(130)
