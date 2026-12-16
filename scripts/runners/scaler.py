#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Pure-demand pool scaling, driven by controller.py's poll cycle. Queued self-hosted
jobs beyond a pool's idle runners start its offline instances, and once all its
instances are up, the offline instances of other pools whose runners carry its label.
Once no pool whose label a runner carries has queued jobs, a runner idle past the
cooldown is unregistered from GitHub, drained, then stopped. A drain writes false to
<runner>_gh_cmd for agent.py to act on, and a start or a stop writes <runner>_ec2_cmd
for dispatch.py to act on."""

import synnax as sy

from commander import Commander
from common import BUSY, IDLE, OFFLINE, RECOMMAND_DELAY, Writes, instance_for
from gate import Gate
from github import GitHub
from log import Log
from pools import POOLS, Pool, pool_of

# Writing false to this virtual boolean channel disables scaling, true enables it.
SCALER_CMD = "runner_scaler_cmd"
# Beats the scaler's current state every heartbeat interval;
SCALER_ENABLED = "runner_scaler_enabled"
SCALER_ENABLED_INDEX = "runner_scaler_enabled_time"
# A controller that beat no state for this long does not run.
BEAT_WINDOW = 30 * sy.TimeSpan.SECOND
# Every line the scaler logs, one sample per line, stored on runner_scaler_history_time.
SCALER_LOG = "runner_scaler_history"
# A runner whose instance did not start is skipped for this long. A spot instance
# refuses a start for about a minute after a stop, or while it has no capacity.
START_HOLD = 5 * sy.TimeSpan.MINUTE
# A queued job counts toward a start only after it waited this long. A runner that ends
# a job takes the next queued job within seconds, well before a started instance boots.
START_GRACE = 15 * sy.TimeSpan.SECOND


class Scaler:
    """Busy runners, runners with a job in progress, and instances up less than
    boot_grace whose runner is offline and not drained are never touched. Instances
    still booting, and runners just commanded to start, count toward a pool's demand. An
    instance stops only after its runner is drained and offline: the agent holds a drain
    while a job runs, so a runner that takes a job after the decision keeps its
    instance. A pool whose instances are all up, none of them on its way down, starts
    the stopped instances of other pools whose runners carry its label, and an idle
    runner stays up while a pool whose label it carries has jobs. The idle and booting
    runners of other pools that carry a pool's label count toward its demand once they
    cover the jobs of their own pool. The runner's GitHub registration is deleted before
    each drain and before the stop, so GitHub cannot assign a job to a runner that is
    going down: a drain that stops the runner between two jobs drops the second one. A
    runner GitHub still has a job for is not drained, keeps its instance, and is enabled
    again to take the job. The caller reports a runner GitHub does not list as offline,
    and its start registers it again. A drain is sent again each RECOMMAND_DELAY while
    the runner stays online. Once the instance is stopped, the runner is enabled again
    for its next start, unless the gate is closed. While disabled, the writer is closed
    and no drain, start, stop, or delete is sent, but idle time keeps accruing and each
    decision is logged once, marked [DISABLED], so enabling clears whatever backlog
    built up. A runner this scaler drained is enabled again while disabled, so no drain
    outlives the switch. A pool starts its on-demand instances before its spot ones, so
    a spot instance takes only the jobs the on-demand ones cannot. A runner whose
    instance is still stopped RECOMMAND_DELAY after its start is not started again for
    START_HOLD, so the pool starts its other instances. A queued job starts an instance
    only once it waited START_GRACE, so a runner that ends its job can take it first.

    :param gate: Sends the runner commands, and holds the last one of each runner.
    :param github: Deletes runner registrations.
    """

    def __init__(
        self,
        *,
        client: Writes,
        cooldown: sy.TimeSpan,
        boot_grace: sy.TimeSpan,
        log: Log,
        gate: Gate,
        github: GitHub,
        enabled: bool = True,
    ) -> None:
        self.commander = Commander(
            client=client,
            command="ec2_cmd",
            name="EC2 Scaler",
            log=log,
            describe=self.describe,
        )
        self.log = log
        self.gate = gate
        self.github = github
        self.cooldown = cooldown
        self.boot_grace = boot_grace
        self.enabled = enabled
        self.idle_since: dict[str, sy.TimeStamp] = {}
        # The runners this scaler drained that are still drained.
        self.drains: set[str] = set()
        # The decisions logged while disabled, by command channel.
        self.logged: dict[str, bool] = {}
        self.announced: dict[Pool, str] = {}
        # The time of the start each runner was last logged online after.
        self.online: dict[str, sy.TimeStamp] = {}
        # Runners whose start did not take: the time of that start, and the end of
        # the hold.
        self.held: dict[str, tuple[sy.TimeStamp, sy.TimeStamp]] = {}

    def refresh_writer(self, known: set[str]) -> None:
        if self.enabled:
            self.commander.refresh_writer(known)
        else:
            self.commander.commands.close()

    def step(
        self,
        *,
        known: set[str],
        status: dict[str, int],
        labels: dict[str, set[str]],
        queued: dict[Pool, int],
        found: dict[str, dict],
        running: set[str],
        due: dict[Pool, int] | None = None,
        stops: bool = True,
    ) -> set[str]:
        """Starts instances for the due jobs and, when stops is set, drains idle
        runners past their cooldown and stops the instances of the drained ones.
        Returns the runners on their way up.

        :param queued: Queued jobs per pool, which keep the idle runners that carry
            the pool's label up.
        :param due: The queued jobs per pool that waited past START_GRACE, which
            start instances. Defaults to queued."""
        if due is None:
            due = queued
        self.refresh_writer(known)
        # After the command writer opens, so commands land after its start.
        now = sy.TimeStamp.now()
        self.log_online(status, now=now)

        def idle_on(r: str) -> bool:
            iid = instance_for(r, found=found)
            # A job in progress outranks a runner status that says offline.
            if iid is None or not found[iid]["running"] or r in running:
                return False
            if status.get(r) == IDLE:
                return True
            # A drained runner does not come online, so it gets no time to boot.
            return status.get(r) == OFFLINE and (
                self.drained(r) or now.span(found[iid]["launched"]) >= self.boot_grace
            )

        for r in known:
            if idle_on(r):
                self.idle_since.setdefault(r, now)
            else:
                self.idle_since.pop(r, None)
        idle: dict[Pool, list[str]] = {}
        offline: dict[Pool, list[str]] = {}
        # Instances on their way up, which take a queued job once their runner
        # connects.
        booting: dict[Pool, list[str]] = {}
        # Offline-past-grace runners are stoppable but cannot take a job.
        stoppable: dict[Pool, list[str]] = {}
        # Drained runners and stopping instances, which go offline soon.
        leaving: dict[Pool, list[str]] = {}
        # Recently commanded runners still count, they just cannot be commanded again.
        ready = self.commander.ready(known, now=now)
        spot: set[str] = set()
        for r in sorted(known):
            pool = pool_of(labels.get(r, set()))
            iid = instance_for(r, found=found)
            if pool is None or iid is None:
                continue
            if found[iid].get("spot"):
                spot.add(r)
            state = found[iid]["state"]
            last = self.commander.commanded.get(r)
            if state == "stopped" and last is not None and last[1] and r in ready:
                self.hold(r, started=last[0], now=now)
            if state == "stopped" and (r in ready or last is None or not last[1]):
                offline.setdefault(pool, []).append(r)
            elif r in self.idle_since:
                stoppable.setdefault(pool, []).append(r)
                # A drained runner is on its way down, so it covers no queued job.
                if self.drained(r):
                    leaving.setdefault(pool, []).append(r)
                elif status.get(r) == IDLE:
                    idle.setdefault(pool, []).append(r)
            elif state in ("stopped", "pending") or (
                state == "running"
                and status.get(r) == OFFLINE
                and r not in running
                and not self.went_offline(r)
            ):
                booting.setdefault(pool, []).append(r)
            elif state == "stopping":
                leaving.setdefault(pool, []).append(r)

        def surplus(pool: Pool) -> int:
            """The idle and booting runners of other pools that carry the label of
            pool, beyond the jobs of their own pool."""
            n = 0
            for other in POOLS.keys() - {pool}:
                up = idle.get(other, []) + booting.get(other, [])
                carriers = sum(pool in labels.get(r, set()) for r in up)
                n += min(carriers, max(len(up) - queued.get(other, 0), 0))
            return n

        commands: dict[str, bool] = {}
        demand: list[tuple[Pool, int, int, int, list[str], list[str]]] = []
        for pool, waiting in queued.items():
            if not POOLS[pool].scaled:
                continue
            n = due.get(pool, 0)
            spare = offline.get(pool, [])
            startable = sorted(
                (r for r in spare if r in ready and not self.holding(r, now=now)),
                key=lambda r: r in spot,
            )
            covered = (
                len(idle.get(pool, [])) + len(booting.get(pool, [])) + surplus(pool)
            )
            starting = startable[: max(n - covered, 0)]
            commands.update(dict.fromkeys(starting, True))
            demand.append((pool, waiting, n, covered, spare, starting))
        # After every pool starts its own instances, so none is borrowed twice.
        for pool, waiting, n, covered, spare, starting in demand:
            borrowed: list[str] = []
            # A held spare cannot start, so it does not stop the pool from borrowing.
            own = [r for r in spare if not self.holding(r, now=now)]
            if not own and not leaving.get(pool) and n > covered:
                borrowed = sorted(
                    (
                        r
                        for other in POOLS
                        if other != pool
                        for r in offline.get(other, [])
                        if r in ready
                        and r not in commands
                        and not self.holding(r, now=now)
                        and pool in labels.get(r, set())
                    ),
                    key=lambda r: r in spot,
                )[: n - covered]
                commands.update(dict.fromkeys(borrowed, True))
            self.announce(
                pool,
                queued=waiting,
                due=n,
                covered=covered,
                spare=len(spare),
                starting=starting,
                borrowed=borrowed,
            )
        # A closed gate hides the queue, which still waits.
        ended = [p for p in self.announced if p not in queued and self.gate.enabled]
        for pool in ended:
            del self.announced[pool]
            self.log(f"{POOLS[pool].title}: 0 jobs queued")
        runners_ready = self.gate.commander.ready(known, now=now)
        drains: dict[str, bool] = {}
        for pool, runners in stoppable.items():
            if not POOLS[pool].scaled or not stops:
                continue
            for r in runners:
                if now.span(self.idle_since[r]) < self.cooldown:
                    continue
                down = status.get(r) == OFFLINE
                if down and self.drained(r):
                    if r in ready:
                        commands[r] = False
                # An online runner stays up to take a queued job of a pool whose
                # label it carries.
                elif (
                    down or not any(queued.get(p) for p in labels.get(r, set()))
                ) and (not self.drained(r) or r in runners_ready):
                    drains[r] = False
        # Runners GitHub refused to delete because it bound a job to them.
        bound: set[str] = set()
        if self.enabled:
            for r in [*drains, *(r for r, start in commands.items() if not start)]:
                if not self.github.delete(r):
                    drains.pop(r, None)
                    commands.pop(r, None)
                    bound.add(r)
                    # A fresh cooldown gives the runner time to take the job.
                    self.idle_since.pop(r, None)
                    self.log(f"{r} has a job, keeping its runner on to take it")
        self.drains = {r for r in self.drains if self.drained(r)}
        enables: dict[str, bool] = {}
        for r in known if self.gate.enabled else ():
            iid = instance_for(r, found=found)
            if iid is None or not self.drained(r):
                continue
            state = found[iid]["state"]
            if self.enabled:
                enabling = state == "stopped"
            else:
                # A running instance whose stop was just commanded can still go down,
                # and a runner enabled on it could take a job.
                enabling = r in self.drains and (
                    state == "stopped" or (state == "running" and r in ready)
                )
            if enabling or r in bound:
                enables[r] = True
        if enables:
            self.gate.commander.command(enables, now=now)
        if drains:
            self.command(drains, commander=self.gate.commander, now=now)
            self.drains |= {r for r in drains if self.drained(r)}
        if commands:
            self.command(commands, commander=self.commander, now=now)
        return {r for runners in booting.values() for r in runners}

    def hold(self, runner: str, *, started: sy.TimeStamp, now: sy.TimeStamp) -> None:
        """Holds a runner whose instance is stopped although its last command was the
        start at started, once per start. It either never started, or it ran and
        stopped outside the scaler, such as by a spot interruption, which only EC2 can
        start again."""
        if (held := self.held.get(runner)) is not None and held[0] == started:
            return
        self.held[runner] = (started, now + START_HOLD)
        if self.online.get(runner) == started:
            why = "stopped outside the scaler after its start"
        else:
            why = f"still stopped {RECOMMAND_DELAY} after its start"
        self.log(f"{runner} {why}, skipping it for {START_HOLD}")

    def holding(self, runner: str, *, now: sy.TimeStamp) -> bool:
        return (held := self.held.get(runner)) is not None and now < held[1]

    def went_offline(self, runner: str) -> bool:
        """Whether the runner came online after its last start, so an offline status
        means it stopped, such as on a spot interruption notice, and is not booting."""
        last = self.commander.commanded.get(runner)
        return last is not None and last[1] and self.online.get(runner) == last[0]

    def drained(self, runner: str) -> bool:
        last = self.gate.commander.commanded.get(runner)
        return last is not None and not last[1]

    def log_online(self, status: dict[str, int], *, now: sy.TimeStamp) -> None:
        """Logs each runner that came online since its last start."""
        for r, (at, start) in sorted(self.commander.commanded.items()):
            if start and status.get(r) in (IDLE, BUSY) and self.online.get(r) != at:
                self.online[r] = at
                span = now.span(at).trunc(sy.TimeSpan.SECOND)
                self.log(f"{r} online {span} after its start")

    def announce(
        self,
        pool: Pool,
        *,
        queued: int,
        due: int,
        covered: int,
        spare: int,
        starting: list[str],
        borrowed: list[str],
    ) -> None:
        """Logs a pool's demand once per distinct message, so a queue that sits for
        several polls does not repeat itself."""
        if starting:
            action = f"starting {', '.join(starting)}"
        elif borrowed:
            action = f"borrowing {', '.join(borrowed)}"
        elif queued <= covered:
            action = "none needed"
        elif due <= covered:
            action = f"waiting out the {START_GRACE} start grace"
        else:
            action = "none ready to start" if spare else "none to start"
        title = POOLS[pool].title
        line = (
            f"{title}: {queued} jobs queued, {covered} runners idle or booting, "
            f"{spare} instances offline, {action}"
        )
        if self.announced.get(pool) != line:
            self.announced[pool] = line
            self.log(line)

    def describe(self, runner: str, *, value: bool, now: sy.TimeStamp) -> str:
        name = self.commander.channel(runner)
        if value:
            return f"{name}=True"
        since = self.idle_since.get(runner)
        if since is None:
            return f"{name}=False (idle)"
        return f"{name}=False (idle {now.span(since).trunc(sy.TimeSpan.SECOND)})"

    def command(
        self, commands: dict[str, bool], *, commander: Commander, now: sy.TimeStamp
    ) -> None:
        if not self.enabled:
            # Log each decision once, and leave commanded alone so enabling acts
            # on the backlog without waiting out RECOMMAND_DELAY.
            fresh = {
                r: v
                for r, v in commands.items()
                if self.logged.get(commander.channel(r)) != v
            }
            if fresh:
                self.logged.update({commander.channel(r): v for r, v in fresh.items()})
                self.log(f"[DISABLED] {commander.lines(fresh, now=now)}")
            return
        self.logged.clear()
        commander.command(commands, now=now)

    def close(self) -> None:
        self.commander.close()
