#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import ast
import os
import re
import subprocess
import time
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[3] / "deploy" / "preview" / "preview.sh"

# A notice time, as the host writes it.
AT = "2026-11-22T10:00:00Z"

# Logs each call with the license it sees. A Core answers its readiness check only once
# the file "ready" exists, and ps lists the file "containers". lego writes a new
# certificate when the file "renews" exists. A devices image has the simulator label in
# the file "devices_label". A simulator container has the state and limits in the file
# "sim", and ps lists the simulator containers in the file "sims". A Core logs its
# secrets, and Docker restarted it once the file "core_stopped" exists. The sample and
# the seed stop it when the file "sample_stops_core" or "seed_stops_core" exists.
FAKE_DOCKER = """#!/usr/bin/env bash
echo "docker $* | license=${SYNNAX_LICENSE_KEY:-}" >> "$FAKE_DIR/calls"
if [[ $* == *"--env SYNNAX_PASSWORD "* ]]; then
    echo "${SYNNAX_PASSWORD:-}" >> "$FAKE_DIR/passwords"
fi
case "$1 $2" in
    "exec synnax-"*) [[ -f "$FAKE_DIR/ready" ]] || exit 7 ;;
    "events "*)
        [[ ! -f "$FAKE_DIR/core_stopped" ]] || printf '%s\\n' \\
            "1798731243000000001 oom " "1798731243000000002 die 137" \\
            "1798731249000000003 die 2"
        ;;
    "logs "*) echo "panic: $SYNNAX_PASSWORD $SYNNAX_LICENSE_KEY" >&2 ;;
    "pull "*) [[ ! -f "$FAKE_DIR/pull_fails" ]] || exit 1 ;;
    "image inspect") cat "$FAKE_DIR/devices_label" ;;
    "inspect "*)
        if [[ $* == *synnax-pr-* ]]; then
            [[ -f "$FAKE_DIR/core_stopped" ]] && count=2 || count=0
            [[ $* != *.Created* ]] || echo -n "2026-12-31T15:00:00.5Z "
            echo "$count"
        elif [[ $* == *preview-sim* ]]; then
            cat "$FAKE_DIR/sim" 2> /dev/null || exit 1
        else
            cat "$FAKE_DIR/caddy_container" 2> /dev/null || exit 1
        fi
        ;;
    "run --rm")
        if [[ $* == *devices/seed.py* ]]; then
            [[ ! -f "$FAKE_DIR/seed_stops_core" ]] || touch "$FAKE_DIR/core_stopped"
            [[ ! -f "$FAKE_DIR/seed_fails" ]] || exit 1
        elif [[ $* != *goacme/lego* ]]; then
            [[ ! -f "$FAKE_DIR/sample_stops_core" ]] || touch "$FAKE_DIR/core_stopped"
            [[ ! -f "$FAKE_DIR/sample_fails" ]] || exit 1
            exit 0
        fi
        [[ ! -f "$FAKE_DIR/lego_fails" ]] || exit 1
        if [[ -f "$FAKE_DIR/renews" ]]; then
            mkdir -p "$FAKE_DIR/acme/certificates"
            date +%s%N > "$FAKE_DIR/acme/certificates/_.preview.example.com.crt"
        fi
        ;;
    "ps "*)
        [[ ! -f "$FAKE_DIR/ps_fails" ]] || exit 1
        if [[ $* == *preview.sim.limits* ]]; then
            cat "$FAKE_DIR/sims" 2> /dev/null || true
        elif [[ $* == *--quiet* ]]; then
            awk '{ print "synnax-pr-" $1 }' "$FAKE_DIR/containers"
        else
            cat "$FAKE_DIR/containers"
        fi
        ;;
esac
"""

FAKE_AWS = """#!/usr/bin/env bash
echo "aws $*" >> "$FAKE_DIR/calls"
[[ -f "$FAKE_DIR/aws_fails" ]] && exit 254
echo license-key
"""

# With the file "no_turn", the lock of the commands fails, so a command stops there.
FAKE_FLOCK = """#!/usr/bin/env bash
echo "flock $*" >> "$FAKE_DIR/calls"
[[ $1 != 9 || ! -f "$FAKE_DIR/no_turn" ]]
"""

FAKE_SYSTEMD_RUN = """#!/usr/bin/env bash
echo "systemd-run $*" >> "$FAKE_DIR/calls"
"""

# The settings template that the SSM agent ships, cut to the lines that matter.
AGENT_TEMPLATE = """{
    "Mds": {
        "CommandWorkersLimit" : 5,
        "CommandWorkerBufferLimit" : 5,
        "StopTimeoutMillis" : 20000
    }
}
"""


class Host:
    """A fake preview host with Docker, the AWS CLI, and flock on PATH."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self.sites = path / "sites"
        self.logs = path / "logs"
        self.logs.mkdir()
        self.sites.mkdir()
        stubs = {
            "docker": FAKE_DOCKER,
            "aws": FAKE_AWS,
            "flock": FAKE_FLOCK,
            "systemd-run": FAKE_SYSTEMD_RUN,
            "sleep": "#!/bin/sh\n",
        }
        bin_dir = write_stubs(path / "bin", stubs)
        (path / "calls").touch()
        (path / "containers").touch()
        self.agent_config = path / "amazon-ssm-agent.json"
        Path(f"{self.agent_config}.template").write_text(AGENT_TEMPLATE)
        env_file = path / "preview.env"
        env_file.write_text(
            "PREVIEW_DOMAIN=preview.example.com\n"
            "PREVIEW_ZONE_ID=Z123\n"
            "PREVIEW_LOGIN_PARAMETERS=/synnax-preview/oauth2-proxy\n"
            "PREVIEW_GITHUB_ORG=synnaxlabs\n"
            f"PREVIEW_ACME={path / 'acme'}\n"
            f"PREVIEW_SITES={self.sites}\n"
            "PREVIEW_TTL_DAYS=7\n"
            "PREVIEW_LICENSE_PARAMETER=/synnax-preview/license-key\n"
            "PREVIEW_REGION=us-east-1\n"
            "PREVIEW_MAX=2\n"
            "PREVIEW_CPUS=0.25\n"
            "PREVIEW_MEMORY=1g\n"
            "PREVIEW_GO_MEMORY=800MiB\n"
            "PREVIEW_SIM_CPUS=0.5\n"
            "PREVIEW_SIM_MEMORY=512m\n"
            "PREVIEW_DEVICES_MEMORY=2g\n"
            f"PREVIEW_LOGS={self.logs}\n"
        )
        self.env = stub_env(
            bin_dir,
            FAKE_DIR=str(path),
            PREVIEW_ENV=str(env_file),
            PREVIEW_AGENT_CONFIG=str(self.agent_config),
            # The specs mark with small times, which a real deploy never sends.
            PREVIEW_STALE_SECONDS=str(10**10),
        )

    def notices(self) -> list[str]:
        path = self.sites / "notices"
        lines = path.read_text().splitlines() if path.exists() else []
        for ln in lines:
            assert re.fullmatch(
                r"\d+ \d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ (evicted \d+|expired)", ln
            )
        # The time varies, so it is left out.
        return [" ".join([ln.split()[0], *ln.split()[2:]]) for ln in lines]

    def run(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), *args], env=self.env, capture_output=True, text=True
        )

    def ready(self) -> None:
        (self.path / "ready").touch()

    def block_turns(self, blocked: bool) -> None:
        if blocked:
            (self.path / "no_turn").touch()
        else:
            (self.path / "no_turn").unlink()

    def containers(self, *rows: tuple[int, int]) -> None:
        text = "".join(f"{pr} {deployed}\n" for pr, deployed in rows)
        (self.path / "containers").write_text(text)

    def viewed(self, pr: int, at: int) -> None:
        log = self.logs / f"pr-{pr}.log"
        log.touch()
        os.utime(log, (at, at))

    def calls(self) -> list[str]:
        return (self.path / "calls").read_text().splitlines()

    def docker(self) -> list[str]:
        return [c.split(" | ")[0] for c in self.calls() if c.startswith("docker ")]

    def mark(self, pr: int) -> Path:
        return self.sites / f"pr-{pr}.human"

    def human(self, pr: int) -> bool:
        path = self.mark(pr)
        return path.exists() and path.read_text().split()[1] == "human"

    def password(self, pr: int) -> Path:
        return self.sites / f"pr-{pr}.password"

    def passwords(self) -> list[str]:
        """Returns the password that each container with one got."""
        return (self.path / "passwords").read_text().splitlines()

    def site(self, pr: int) -> Path:
        return self.sites / f"pr-{pr}.caddy"


@pytest.fixture
def host(tmp_path: Path) -> Host:
    return Host(tmp_path)


# The last command of each up that started a Core.
UPDATE = "docker update --cpu-shares 2 synnax-pr-12"
# The report of a Core that stopped twice.
STOPS = """Core for pull request 12: 2 restarts. Stops (time, event, exit code):
1798731243000000001 oom 
1798731243000000002 die 137
1798731249000000003 die 2
panic: *** ***
"""


class TestUp:
    """Tests for starting or replacing the Core for a pull request."""

    def test_should_start_the_core_and_route_to_it(self, host: Host) -> None:
        host.ready()
        result = host.run(
            "up", "12", "registry/synnax-preview:pr-12", "registry/sample:pr-12"
        )
        assert result.returncode == 0, result.stderr
        docker = [c for c in host.docker() if not c.startswith("docker ps")]
        assert docker[0] == "docker pull --quiet registry/synnax-preview:pr-12"
        assert docker[1] == "docker rm --force synnax-pr-12"
        run = docker[2]
        assert run.startswith("docker run --detach --name synnax-pr-12")
        assert "--label synnax.preview=12" in run
        assert "--env SYNNAX_LICENSE_KEY" in run
        assert "--memory 1g --memory-swap 1g --cpus 0.25" in run
        assert "--env GOMEMLIMIT=800MiB" in run
        assert "--env SYNNAX_PASSWORD " in run
        assert run.endswith(
            "registry/synnax-preview:pr-12 --listen 0.0.0.0:9090 --insecure --mem "
            "--no-driver"
        )
        assert docker[3] == "docker image prune --all --force"
        assert docker[-4:] == [
            "docker exec caddy caddy reload --config /etc/caddy/Caddyfile",
            "docker run --rm --network preview --memory 1g --cpus 0.25 "
            "--env SYNNAX_PASSWORD "
            "registry/sample:pr-12 http://synnax-pr-12:9090",
            "docker inspect -f {{.RestartCount}} synnax-pr-12",
            UPDATE,
        ]
        cert = host.path / "acme" / "certificates" / "_.preview.example.com"
        assert host.site(12).read_text() == (
            "pr-12.preview.example.com {\n"
            f"    tls {cert}.crt {cert}.key\n"
            "    log {\n"
            f"        output file {host.logs}/pr-12.log\n"
            "    }\n"
            "    forward_auth login:4180 {\n"
            "        uri /oauth2/auth\n"
            "        @signed_out status 401\n"
            "        handle_response @signed_out {\n"
            "            redir * https://auth.preview.example.com/oauth2/start"
            "?rd={scheme}://{host}{uri}\n"
            "        }\n"
            "    }\n"
            "    handle /preview-login {\n"
            "        header Cache-Control no-store\n"
            '        respond "Username: synnax\n'
            f"Password: {{file.{host.password(12)}}}\n"
            "\n"
            'The test users have the same password."\n'
            "    }\n"
            "    reverse_proxy synnax-pr-12:9090 {\n"
            "        stream_close_delay 1h\n"
            "    }\n"
            "}\n"
        )

    def test_should_make_a_new_password_for_each_deploy(self, host: Host) -> None:
        host.ready()
        assert host.run("up", "12", "image", "sample").returncode == 0
        first = host.password(12).read_text()
        assert re.fullmatch(r"[0-9a-f]{32}", first)
        assert host.password(12).stat().st_mode & 0o777 == 0o600
        assert host.run("up", "12", "image", "sample").returncode == 0
        second = host.password(12).read_text()
        assert second != first
        # The Core and the sample of each deploy.
        assert host.passwords() == [first, first, second, second]

    def test_should_never_print_the_password(self, host: Host) -> None:
        for ready in (False, True):
            if ready:
                host.ready()
            result = host.run("up", "12", "image", "sample")
            password = host.password(12).read_text()
            assert password not in result.stdout + result.stderr
            assert not [c for c in host.calls() if password in c]

    def test_should_pass_the_license_to_the_core(self, host: Host) -> None:
        host.ready()
        host.run("up", "12", "image", "sample")
        run = next(c for c in host.calls() if c.startswith("docker run"))
        assert run.endswith("| license=license-key")
        get = next(c for c in host.calls() if c.startswith("aws "))
        assert "--name /synnax-preview/license-key" in get
        assert "--region us-east-1" in get

    def test_should_keep_the_running_core_when_the_license_fails(
        self, host: Host
    ) -> None:
        (host.path / "aws_fails").touch()
        result = host.run("up", "12", "image", "sample")
        assert result.returncode != 0
        assert host.docker() == []

    def test_should_skip_a_deploy_ci_stopped_waiting_for(self, host: Host) -> None:
        host.ready()
        del host.env["PREVIEW_STALE_SECONDS"]
        at = str(int(time.time()) - 1600)
        result = host.run("up", "12", "image", "sample", "none", at)
        assert result.returncode != 0
        assert "stale" in result.stderr
        assert host.docker() == []
        assert not host.mark(12).exists()

    def test_should_skip_a_deploy_older_than_the_last(self, host: Host) -> None:
        host.ready()
        assert host.run("up", "12", "image-b", "sample", "none", "200").returncode == 0
        result = host.run("up", "12", "image-a", "sample", "none", "100")
        assert result.returncode != 0
        assert "newer run" in result.stderr
        assert "docker pull --quiet image-a" not in host.docker()

    def test_should_skip_a_deploy_older_than_a_down(self, host: Host) -> None:
        host.ready()
        assert host.run("down", "12", "200").returncode == 0
        result = host.run("up", "12", "image", "sample", "none", "100")
        assert result.returncode != 0
        assert "removes" in result.stderr

    @pytest.mark.parametrize(
        "newer",
        [("up", "12", "image-b", "sample", "none", "200"), ("down", "12", "200")],
    )
    def test_should_skip_a_deploy_when_a_newer_command_waits(
        self, host: Host, newer: tuple[str, ...]
    ) -> None:
        host.ready()
        # The newer command never gets its turn, as if it still waits.
        host.block_turns(True)
        assert host.run(*newer).returncode != 0
        host.block_turns(False)
        result = host.run("up", "12", "image-a", "sample", "none", "100")
        assert result.returncode != 0
        assert "newer run" in result.stderr
        assert host.docker() == []

    def test_should_deploy_when_an_older_command_waits(self, host: Host) -> None:
        host.ready()
        host.block_turns(True)
        assert host.run("down", "12", "100").returncode != 0
        host.block_turns(False)
        result = host.run("up", "12", "image", "sample", "none", "200")
        assert result.returncode == 0, result.stderr

    def test_should_deploy_within_the_wait_of_ci(self, host: Host) -> None:
        host.ready()
        del host.env["PREVIEW_STALE_SECONDS"]
        at = str(int(time.time()) - 1400)
        result = host.run("up", "12", "image", "sample", "none", at)
        assert result.returncode == 0, result.stderr

    def test_should_take_the_lock_first(self, host: Host) -> None:
        host.ready()
        host.run("up", "12", "image", "sample")
        calls = host.calls()
        assert calls[:2] == ["flock 8", "flock 9"]
        assert "flock 9" not in calls[2:]

    def test_should_hold_the_lock_through_the_sample(self, host: Host) -> None:
        host.ready()
        assert host.run("up", "12", "image", "sample").returncode == 0
        assert "flock --unlock 9" not in host.calls()

    def test_should_fail_when_the_sample_fails(self, host: Host) -> None:
        host.ready()
        (host.path / "sample_fails").touch()
        result = host.run("up", "12", "image", "sample")
        assert result.returncode != 0
        assert host.site(12).exists()
        assert "panic: " in result.stdout
        assert host.docker()[-1] == UPDATE

    @pytest.mark.parametrize("sample_fails", [False, True])
    def test_should_keep_restarts_on_during_the_whole_deploy(
        self, host: Host, sample_fails: bool
    ) -> None:
        host.ready()
        if sample_fails:
            (host.path / "sample_fails").touch()
        host.run("up", "12", "image", "sample")
        run = next(c for c in host.docker() if c.startswith("docker run --detach"))
        assert "--restart unless-stopped " in run
        assert [c for c in host.docker() if c.startswith("docker update")] == [UPDATE]

    @pytest.mark.parametrize("sample_fails", [False, True])
    def test_should_show_why_the_core_stopped_during_the_sample(
        self, host: Host, sample_fails: bool
    ) -> None:
        host.ready()
        (host.path / "sample_stops_core").touch()
        if sample_fails:
            (host.path / "sample_fails").touch()
        result = host.run("up", "12", "image", "sample")
        assert result.returncode == 1
        assert STOPS in result.stdout
        # A restart adds its own lines after the ones of the stop.
        assert host.docker()[-2:] == [
            "docker logs --until 1798731243.000000002 synnax-pr-12",
            UPDATE,
        ]

    def test_should_not_print_the_core_log_when_the_deploy_passes(
        self, host: Host
    ) -> None:
        host.ready()
        assert "panic: " not in host.run("up", "12", "image", "sample").stdout

    def test_should_stop_waiting_for_a_core_that_stopped(self, host: Host) -> None:
        (host.path / "core_stopped").touch()
        result = host.run("up", "12", "image", "sample")
        assert result.returncode == 1
        assert "did not start" in result.stderr
        assert "panic: " in result.stdout
        assert len([c for c in host.docker() if "connectivity/check" in c]) == 1

    def test_should_fail_when_the_core_never_starts(self, host: Host) -> None:
        result = host.run("up", "12", "image", "sample")
        assert result.returncode == 1
        assert "did not start" in result.stderr
        assert "0 restarts" in result.stdout
        assert "none\npanic: *** ***" in result.stdout
        assert "docker logs synnax-pr-12" in host.docker()
        assert not host.site(12).exists()


HASH = "0123456789abcdef"
SIM = "preview-sim-0123456789ab"


class TestDevices:
    """Tests for the embedded Driver and the simulated devices of a preview."""

    def up(
        self, host: Host, pr: int = 12, label: str = HASH
    ) -> subprocess.CompletedProcess[str]:
        host.ready()
        (host.path / "devices_label").write_text(f"{label}\n")
        return host.run("up", str(pr), "image", "sample", "none", "100", "devices")

    def sim_runs(self, host: Host) -> list[str]:
        return [
            c for c in host.docker() if c.startswith("docker run --detach --name pr")
        ]

    def test_should_run_no_driver_and_no_simulators_without_a_devices_image(
        self, host: Host
    ) -> None:
        host.ready()
        assert host.run("up", "12", "image", "sample", "none", "100").returncode == 0
        docker = host.docker()
        run = next(c for c in docker if c.startswith("docker run --detach"))
        assert run.endswith("--mem --no-driver")
        assert not [c for c in docker if "devices" in c or "--name preview-sim" in c]
        assert not (host.path / "sites" / "pr-12.sim").exists()

    def test_should_run_the_embedded_driver(self, host: Host) -> None:
        result = self.up(host)
        assert result.returncode == 0, result.stderr
        run = next(c for c in host.docker() if c.startswith("docker run --detach"))
        assert run.endswith("image --listen 0.0.0.0:9090 --insecure --mem")

    def test_should_give_the_core_the_devices_memory_limit(self, host: Host) -> None:
        assert self.up(host).returncode == 0
        run = next(c for c in host.docker() if c.startswith("docker run --detach"))
        assert "--memory 2g --memory-swap 2g --cpus 0.25" in run

    def test_should_fail_without_the_devices_memory_limit(self, host: Host) -> None:
        env = host.env["PREVIEW_ENV"]
        text = Path(env).read_text().replace("PREVIEW_DEVICES_MEMORY=2g\n", "")
        Path(env).write_text(text)
        result = self.up(host)
        assert result.returncode != 0
        assert "PREVIEW_DEVICES_MEMORY" in result.stderr
        assert host.docker() == []

    def test_should_pull_the_devices_image_after_the_prune(self, host: Host) -> None:
        assert self.up(host).returncode == 0
        docker = host.docker()
        prune = docker.index("docker image prune --all --force")
        assert docker.index("docker pull --quiet devices") > prune

    def test_should_start_the_simulators_of_the_image_version(self, host: Host) -> None:
        result = self.up(host)
        assert result.returncode == 0, result.stderr
        docker = host.docker()
        assert f"docker rm --force {SIM}" in docker
        assert self.sim_runs(host) == [
            f"docker run --detach --name {SIM} --network preview --restart "
            "unless-stopped --memory 512m --memory-swap 512m --cpus 0.5 "
            "--cpu-shares 2 --log-opt max-size=10m --label "
            f"synnax.preview.sim.limits=0.5 512m devices devices/simulate.py {SIM}"
        ]
        assert (host.path / "sites" / "pr-12.sim").read_text() == f"{SIM}\n"

    def test_should_keep_running_simulators_with_the_same_limits(
        self, host: Host
    ) -> None:
        (host.path / "sim").write_text("true 0.5 512m\n")
        assert self.up(host).returncode == 0
        assert not self.sim_runs(host)
        assert f"docker rm --force {SIM}" not in host.docker()

    def test_should_replace_simulators_with_other_limits(self, host: Host) -> None:
        (host.path / "sim").write_text("true 0.25 256m\n")
        assert self.up(host).returncode == 0
        docker = host.docker()
        remove = docker.index(f"docker rm --force {SIM}")
        start = next(i for i, c in enumerate(docker) if f"--name {SIM}" in c)
        assert remove < start

    def test_should_restart_stopped_simulators(self, host: Host) -> None:
        (host.path / "sim").write_text("false 0.5 512m\n")
        assert self.up(host).returncode == 0
        assert self.sim_runs(host)

    def test_should_give_another_simulator_version_its_own_container(
        self, host: Host
    ) -> None:
        (host.path / "sites" / "pr-13.sim").write_text(f"{SIM}\n")
        (host.path / "sims").write_text(f"{SIM}\n")
        result = self.up(host, label="fedcba9876543210")
        assert result.returncode == 0, result.stderr
        assert [c.split()[4] for c in self.sim_runs(host)] == [
            "preview-sim-fedcba987654"
        ]
        assert f"docker rm --force {SIM}" not in host.docker()

    def test_should_remove_simulators_no_preview_uses(self, host: Host) -> None:
        (host.path / "sites" / "pr-12.sim").write_text("preview-sim-old\n")
        (host.path / "sims").write_text(f"preview-sim-old\n{SIM}\n")
        assert self.up(host).returncode == 0
        assert "docker rm --force preview-sim-old" in host.docker()

    def test_should_remove_the_simulators_of_a_removed_preview(
        self, host: Host
    ) -> None:
        (host.path / "sites" / "pr-12.sim").write_text(f"{SIM}\n")
        (host.path / "sims").write_text(f"{SIM}\n")
        assert host.run("down", "12").returncode == 0
        assert f"docker rm --force {SIM}" in host.docker()
        assert not (host.path / "sites" / "pr-12.sim").exists()

    def test_should_fail_on_a_devices_image_with_no_simulator_label(
        self, host: Host
    ) -> None:
        result = self.up(host, label="")
        assert result.returncode != 0
        assert "has no simulator label" in result.stderr
        assert not self.sim_runs(host)

    def test_should_seed_the_core_after_the_sample(self, host: Host) -> None:
        assert self.up(host).returncode == 0
        assert host.passwords() == [host.password(12).read_text()] * 3
        assert host.docker()[-4:-2] == [
            "docker run --rm --network preview --memory 1g --cpus 0.25 "
            "--env SYNNAX_PASSWORD sample "
            "http://synnax-pr-12:9090",
            "docker run --rm --init --network preview --memory 512m --cpus 0.25 "
            "--env SYNNAX_PASSWORD devices devices/seed.py "
            f"http://synnax-pr-12:9090 {SIM}",
        ]

    def test_should_fail_when_the_seed_fails(self, host: Host) -> None:
        (host.path / "seed_fails").touch()
        result = self.up(host)
        assert result.returncode != 0
        assert host.site(12).exists()

    def test_should_fail_when_the_core_stops_during_the_seed(self, host: Host) -> None:
        (host.path / "seed_stops_core").touch()
        result = self.up(host)
        assert result.returncode == 1
        assert STOPS in result.stdout


WORKFLOW = Path(__file__).resolve().parents[2] / "workflows" / "preview.yaml"
# A command sender that prints the command it would send.
SENDER = '#!/usr/bin/env bash\nprintf "%s" "$COMMAND"\n'


class TestWorkflowSwitch:
    """Tests that the Driver and the devices join a deploy only when PREVIEW_DEVICES is
    on or the pull request has the preview/devices label, and a Driver is found."""

    @pytest.fixture
    def jobs(self) -> dict[str, Any]:
        workflow = yaml.safe_load(WORKFLOW.read_text())
        jobs: dict[str, Any] = workflow["jobs"]
        return jobs

    @pytest.fixture
    def build(self, jobs: dict[str, Any]) -> dict[str, Any]:
        job: dict[str, Any] = jobs["build"]
        return job

    @pytest.fixture
    def deploy(self, jobs: dict[str, Any]) -> dict[str, Any]:
        job: dict[str, Any] = jobs["deploy"]
        return job

    def step(self, job: dict[str, Any], match: str) -> dict[str, Any]:
        steps: list[dict[str, Any]] = job["steps"]
        return next(s for s in steps if match in yaml.safe_dump(s))

    def test_should_read_the_switch_from_the_variable_or_the_label(
        self, build: dict[str, Any], deploy: dict[str, Any]
    ) -> None:
        for job in (build, deploy):
            assert " ".join(job["env"]["DEVICES"].split()) == (
                "${{ vars.PREVIEW_DEVICES == 'true' || "
                "contains(github.event.pull_request.labels.*.name, "
                "'preview/devices') }}"
            )

    def test_should_get_the_driver_only_when_on(self, build: dict[str, Any]) -> None:
        step = self.step(build, "preview_driver.sh")
        assert step["if"] == "env.DEVICES == 'true'"

    def test_should_build_the_core_when_on(self, build: dict[str, Any]) -> None:
        step = self.step(build, "Copy the Core image of main")
        assert step["if"].endswith("env.DEVICES != 'true'")

    def test_should_redeploy_when_the_devices_label_changes(
        self, build: dict[str, Any]
    ) -> None:
        condition = " ".join(build["if"].split())
        assert "github.event.action != 'unlabeled' &&" not in condition
        assert "github.event.label.name == 'preview/devices'" in condition
        assert "github.event.pull_request.state == 'open'" in condition
        workflow = yaml.safe_load(WORKFLOW.read_text())
        group = " ".join(workflow["concurrency"]["group"].split())
        assert (
            "!(github.event.pull_request.state == 'open' && "
            "github.event.label.name == 'preview/devices')"
        ) in group

    def test_should_embed_the_driver_only_when_found(
        self, build: dict[str, Any]
    ) -> None:
        found = "${{ steps.driver.outputs.found == 'true' }}"
        assert self.step(build, "docker-build.sh")["env"]["DRIVER_ENABLED"] == found
        step = self.step(build, "core/Dockerfile")
        assert f"DRIVER_ENABLED={found}" in step["with"]["build-args"]

    def test_should_build_the_devices_image_only_when_found(
        self, build: dict[str, Any]
    ) -> None:
        step = self.step(build, "devices.Dockerfile")
        assert step["if"] == "steps.driver.outputs.found == 'true'"

    def test_should_push_the_devices_image_only_when_found(
        self, build: dict[str, Any], deploy: dict[str, Any]
    ) -> None:
        found = "${{ steps.driver.outputs.found }}"
        assert build["outputs"]["driver_found"] == found
        step = self.step(deploy, "push_preview_images.sh")
        assert step["env"]["DRIVER_FOUND"] == "${{ needs.build.outputs.driver_found }}"
        step = self.step(deploy, "run_preview_command.sh")
        assert step["env"]["DRIVER_FOUND"] == "${{ steps.push.outputs.devices }}"

    def test_should_read_registries_with_a_private_docker_config(
        self, build: dict[str, Any]
    ) -> None:
        steps = [yaml.safe_dump(s) for s in build["steps"]]
        private = next(i for i, s in enumerate(steps) if "DOCKER_CONFIG=" in s)
        assert "$RUNNER_TEMP/" in steps[private]
        assert "docker login" not in "".join(steps)
        docker = ("preview_core_image.sh", "docker pull", "docker/", "docker-build.sh")
        first = min(i for i, s in enumerate(steps) if any(d in s for d in docker))
        assert private < first

    def test_should_keep_the_aws_role_off_the_build_bots(
        self, build: dict[str, Any], deploy: dict[str, Any]
    ) -> None:
        assert build["runs-on"] == "ubuntu-build-bot"
        assert "id-token" not in build["permissions"]
        assert not any("aws-actions" in s.get("uses", "") for s in build["steps"])
        assert not any("push: true" in yaml.safe_dump(s) for s in build["steps"])
        assert deploy["runs-on"] == "ubuntu-latest"
        assert deploy["permissions"]["id-token"] == "write"

    def test_should_try_the_registry_login_three_times(
        self, deploy: dict[str, Any]
    ) -> None:
        tries = [s for s in deploy["steps"] if "amazon-ecr-login" in s.get("uses", "")]
        assert [s["id"] for s in tries] == ["ecr", "ecr-again", "ecr-last"]
        assert [s.get("continue-on-error", False) for s in tries] == [True, True, False]
        assert all(s["timeout-minutes"] == 2 for s in tries)
        assert [s["if"] for s in tries] == [
            "needs.build.result == 'success'",
            "steps.ecr.outcome == 'failure'",
            "steps.ecr-again.outcome == 'failure'",
        ]
        registry = self.step(deploy, "push_preview_images.sh")["env"]["REGISTRY"]
        for s in tries:
            assert f"steps.{s['id']}.outputs.registry" in registry

    @staticmethod
    def send(step: dict[str, Any], tmp_path: Path, **values: str) -> str:
        """Runs the step's script with a fake command sender and values added to the
        environment, and returns the command it would send."""
        write_stubs(
            tmp_path / ".github" / "scripts", {"run_preview_command.sh": SENDER}
        )
        result = subprocess.run(
            ["bash", "-euo", "pipefail", "-c", step["run"]],
            cwd=tmp_path,
            env={**os.environ, **values},
            capture_output=True,
            text=True,
            check=True,
        )
        return result.stdout

    def command(self, deploy: dict[str, Any], tmp_path: Path, found: str) -> str:
        """Returns the command the deploy step would send."""
        step = self.step(deploy, "run_preview_command.sh")
        assert "up" in step["run"]
        return self.send(
            step,
            tmp_path,
            PR="12",
            IMAGE=f"{REGISTRY}:pr-12-{'a' * 40}-47723321835-1",
            MARK="human 1764000000",
            DRIVER_FOUND=found,
        )

    def test_should_send_an_up_command_the_document_admits_without_devices(
        self, deploy: dict[str, Any], tmp_path: Path
    ) -> None:
        command = self.command(deploy, tmp_path, "")
        assert not command.endswith(" ")
        assert "-devices" not in command
        assert re.fullmatch(allowed_pattern(), command), command

    def test_should_send_an_up_command_the_document_admits_with_devices(
        self, deploy: dict[str, Any], tmp_path: Path
    ) -> None:
        command = self.command(deploy, tmp_path, "true")
        assert command.endswith("-1-devices")
        assert re.fullmatch(allowed_pattern(), command), command

    def test_should_send_a_down_command_the_document_admits(
        self, jobs: dict[str, Any], tmp_path: Path
    ) -> None:
        step = self.step(jobs["teardown"], "preview down")
        command = self.send(step, tmp_path, PR="12", CLOSED_AT="2026-12-17T22:00:00Z")
        assert command == "/usr/local/bin/preview down 12 1797544800"
        assert re.fullmatch(allowed_pattern(), command)

    def test_should_admit_no_other_argument_after_up(self) -> None:
        image = f"{REGISTRY}:pr-12-{'a' * 40}-1-1"
        up = f"/usr/local/bin/preview up 12 {image} {image}-sample none 1"
        assert re.fullmatch(allowed_pattern(), up)
        assert not re.fullmatch(allowed_pattern(), up + " ")
        assert not re.fullmatch(allowed_pattern(), f"{up} {image}-other")
        assert not re.fullmatch(allowed_pattern(), f"{up} {image}-devices; true")


MAIN_TF = Path(__file__).resolve().parents[3] / "deploy" / "preview" / "main.tf"
REGISTRY = "123456789012.dkr.ecr.us-east-1.amazonaws.com/synnax-preview"


def hcl_strings(block: str) -> list[str]:
    """Returns the string literals of an HCL list, with their escapes undone."""
    return [
        re.sub(r"\\(.)", r"\1", m) for m in re.findall(r'"((?:[^"\\]|\\.)*)"', block)
    ]


def allowed_pattern() -> str:
    """Returns the allowedPattern of the synnax-preview SSM document in main.tf, with
    its locals filled in as terraform fills them."""
    text = MAIN_TF.read_text()
    image_block = re.search(r'image = join\("", \[(.*?)\]\)', text, re.DOTALL)
    assert image_block is not None
    url, tag = hcl_strings(image_block.group(1))[1:]
    assert url == "\\."
    image = re.escape(REGISTRY) + tag
    notice = re.search(r'notice_time = "(.*?)"', text)
    assert notice is not None
    block = re.search(r'allowedPattern = join\("", \[(.*?)\]\)', text, re.DOTALL)
    assert block is not None
    pattern = "".join(hcl_strings(block.group(1)))
    pattern = pattern.replace("${local.image}", image)
    return pattern.replace("${local.notice_time}", notice.group(1))


def tf_default(name: str) -> str:
    """Returns the default of a string variable in main.tf."""
    match = re.search(
        rf'variable "{name}" {{.*?default\s*=\s*"(.*?)"', MAIN_TF.read_text(), re.DOTALL
    )
    assert match is not None
    return match.group(1)


class TestWorkflowMark:
    """Tests for the events that update the review mark of a preview."""

    @pytest.fixture
    def workflow(self) -> dict[Any, Any]:
        workflow: dict[Any, Any] = yaml.safe_load(WORKFLOW.read_text())
        return workflow

    def test_should_run_when_sedosaur_edits_the_body(
        self, workflow: dict[Any, Any]
    ) -> None:
        # YAML 1.1 reads the key "on" as true.
        assert "edited" in workflow[True]["pull_request"]["types"]
        condition = " ".join(workflow["jobs"]["mark"]["if"].split())
        assert (
            "(github.event.action == 'edited' && github.event.sender.login == "
            "'sedosaur[bot]' && "
        ) in condition

    def test_should_not_deploy_on_an_edit(self, workflow: dict[Any, Any]) -> None:
        condition = " ".join(workflow["jobs"]["build"]["if"].split())
        assert "&& github.event.action != 'edited' &&" in condition

    def test_should_not_cancel_a_deploy_on_an_edit(
        self, workflow: dict[Any, Any]
    ) -> None:
        group = " ".join(workflow["concurrency"]["group"].split())
        assert "${{ (github.event.action == 'edited' ||" in group
        assert "format('-{0}', github.run_id)" in group

    @pytest.mark.parametrize("job", ["deploy", "mark"])
    def test_should_let_the_mark_read_the_score(
        self, workflow: dict[Any, Any], job: str
    ) -> None:
        assert workflow["jobs"][job]["permissions"]["checks"] == "read"


class TestHostEnv:
    """Tests for the host env that main.tf writes for preview.sh."""

    def test_should_set_every_variable_the_script_needs(self) -> None:
        needed = set(re.findall(r"\$\{(PREVIEW_\w+):\?\}", SCRIPT.read_text()))
        block = re.search(
            r"host_env = <<-EOT\n(.*?)\n\s*EOT", MAIN_TF.read_text(), re.DOTALL
        )
        assert block is not None
        written = set(re.findall(r"^\s*(PREVIEW_\w+)=", block.group(1), re.MULTILINE))
        assert "PREVIEW_DEVICES_MEMORY" in needed
        assert needed <= written

    def test_should_pass_the_devices_memory_limit(self) -> None:
        assert (
            "PREVIEW_DEVICES_MEMORY=${var.preview_devices_memory}"
            in MAIN_TF.read_text()
        )

    def test_should_give_a_core_with_devices_twice_the_memory(self) -> None:
        assert tf_default("preview_memory") == "320m"
        assert tf_default("preview_devices_memory") == "640m"

    def test_should_give_the_simulators_384_mib(self) -> None:
        assert tf_default("sim_memory") == "384m"


SEED = MAIN_TF.parent / "devices" / "seed.py"


class TestSeed:
    """Tests that the seed saves its read tasks without starting them."""

    def calls(self) -> list[ast.Call]:
        tree = ast.parse(SEED.read_text())
        return [n for n in ast.walk(tree) if isinstance(n, ast.Call)]

    def test_should_configure_each_read_task(self) -> None:
        configured = [
            ast.unparse(c.args[0].func)
            for c in self.calls()
            if ast.unparse(c.func) == "client.tasks.configure"
            and isinstance(c.args[0], ast.Call)
        ]
        assert sorted(configured) == [
            "http.ReadTask",
            "modbus.ReadTask",
            "mqtt.ReadTask",
            "opcua.ReadTask",
            "sy.labjack.ReadTask",
            "sy.ni.AnalogReadTask",
            "sy.ni.DigitalReadTask",
        ]

    def test_should_link_the_password_and_not_show_it(self) -> None:
        steps = yaml.safe_load(WORKFLOW.read_text())["jobs"]["deploy"]["steps"]
        step = next(s for s in steps if s.get("name") == "Comment the preview URL")
        message = step["env"]["MESSAGE"]
        assert "${{ env.URL }}/preview-login" in message
        assert "synnax-test-password" not in message
        assert "seldon" not in message

    def test_should_tell_reviewers_to_start_the_tasks(self) -> None:
        jobs = yaml.safe_load(WORKFLOW.read_text())["jobs"].values()
        step = next(s for j in jobs for s in j["steps"] if s.get("id") == "hardware")
        text = " ".join(step["run"].split())
        assert "Each has a stopped read task" in text
        assert "Start a task from the Console" in text

    def test_should_start_no_task(self) -> None:
        for call in self.calls():
            func = call.func
            assert not (isinstance(func, ast.Attribute) and func.attr == "start")
            for kw in call.keywords:
                assert kw.arg != "auto_start" or (
                    isinstance(kw.value, ast.Constant) and kw.value.value is False
                )


class TestCap:
    """Tests for the limit on previews the host runs at once."""

    def evicted(self, host: Host) -> list[str]:
        return [f"evicted {n.split()[0]}" for n in host.notices() if " evicted " in n]

    def test_should_remove_the_oldest_preview_at_the_cap(self, host: Host) -> None:
        host.ready()
        host.containers((13, 200), (12, 100))
        host.site(12).write_text("route")
        result = host.run("up", "14", "image", "sample")
        assert result.returncode == 0, result.stderr
        assert self.evicted(host) == ["evicted 12"]
        assert "flock 8" in host.calls()
        assert not host.site(12).exists()
        removed = [c for c in host.docker() if c.startswith("docker rm --force")]
        assert removed == [
            "docker rm --force synnax-pr-12",
            "docker rm --force synnax-pr-14",
        ]

    def test_should_prune_images_only_after_the_new_core_starts(
        self, host: Host
    ) -> None:
        host.ready()
        host.containers((13, 200), (12, 100))
        result = host.run("up", "14", "image", "sample")
        assert result.returncode == 0, result.stderr
        docker = [c for c in host.docker() if not c.startswith("docker ps")]
        prune = docker.index("docker image prune --all --force")
        assert docker[prune - 1].startswith("docker run --detach --name synnax-pr-14")
        assert docker.count("docker image prune --all --force") == 1

    def test_should_remove_unmarked_previews_before_human_reviews(
        self, host: Host
    ) -> None:
        host.ready()
        host.containers((12, 100), (13, 200))
        host.mark(12).write_text("50 human\n")
        result = host.run("up", "14", "image", "sample")
        assert result.returncode == 0, result.stderr
        assert self.evicted(host) == ["evicted 13"]

    def test_should_keep_a_recently_viewed_preview(self, host: Host) -> None:
        host.ready()
        host.containers((12, 100), (13, 200))
        host.viewed(12, 300)
        host.site(13).write_text("route")
        host.viewed(13, 150)
        result = host.run("up", "14", "image", "sample")
        assert result.returncode == 0, result.stderr
        assert self.evicted(host) == ["evicted 13"]
        assert not (host.logs / "pr-13.log").exists()

    def test_should_mark_a_human_review(self, host: Host) -> None:
        host.ready()
        assert host.run("up", "12", "image", "sample", "human", "100").returncode == 0
        assert host.human(12)

    def test_should_keep_a_newer_mark(self, host: Host) -> None:
        host.ready()
        host.mark(12).write_text("200 human\n")
        assert host.run("up", "12", "image", "sample", "none", "100").returncode == 0
        assert host.human(12)

    def test_should_remove_nothing_when_the_pull_fails(self, host: Host) -> None:
        (host.path / "pull_fails").touch()
        host.containers((12, 100), (13, 200))
        result = host.run("up", "14", "image", "sample")
        assert result.returncode != 0
        assert self.evicted(host) == []
        assert not [c for c in host.docker() if c.startswith("docker rm")]

    def test_should_start_nothing_when_listing_previews_fails(self, host: Host) -> None:
        host.ready()
        host.containers((12, 100), (13, 200))
        (host.path / "ps_fails").touch()
        result = host.run("up", "14", "image", "sample")
        assert result.returncode != 0
        assert self.evicted(host) == []
        docker = host.docker()
        assert not [c for c in docker if c.startswith(("docker rm", "docker run"))]

    def test_should_remove_nothing_when_replacing_a_preview(self, host: Host) -> None:
        host.ready()
        host.containers((12, 100), (13, 200))
        result = host.run("up", "12", "image", "sample")
        assert result.returncode == 0, result.stderr
        assert self.evicted(host) == []

    def test_should_remove_nothing_below_the_cap(self, host: Host) -> None:
        host.ready()
        host.containers((12, 100))
        result = host.run("up", "14", "image", "sample")
        assert result.returncode == 0, result.stderr
        assert self.evicted(host) == []

    def test_should_remove_enough_to_make_room_over_the_cap(self, host: Host) -> None:
        host.ready()
        host.containers((12, 300), (13, 100), (14, 200))
        result = host.run("up", "15", "image", "sample")
        assert result.returncode == 0, result.stderr
        assert self.evicted(host) == ["evicted 13", "evicted 14"]


class TestMark:
    """Tests for marking a pull request that waits on a human review."""

    def test_should_mark_a_human_review(self, host: Host) -> None:
        assert host.run("mark", "12", "human", "100").returncode == 0
        assert host.human(12)

    def test_should_clear_the_mark_with_a_newer_one(self, host: Host) -> None:
        host.mark(12).write_text("100 human\n")
        assert host.run("mark", "12", "none", "200").returncode == 0
        assert not host.human(12)

    def test_should_ignore_an_older_mark(self, host: Host) -> None:
        host.mark(12).write_text("200 human\n")
        assert host.run("mark", "12", "none", "100").returncode == 0
        assert host.human(12)

    @pytest.mark.parametrize(
        "args", [("12", "bot", "100"), ("12", "human", ""), ("12", "human", "now")]
    )
    def test_should_reject_an_invalid_mark(
        self, host: Host, args: tuple[str, ...]
    ) -> None:
        result = host.run("mark", *args)
        assert result.returncode == 1
        assert "invalid review mark" in result.stderr


LEGO = (
    "goacme/lego:v5.10.3"
    "@sha256:0fa29493509862be957ae838f71b1694dc62f57bd39deedad339b9d62d43bbf3"
)

CADDY = (
    "caddy:2.11.9"
    "@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7"
)


def lego_runs(host: Host) -> list[str]:
    return [c for c in host.docker() if "goacme/lego" in c]


OAUTH2_PROXY = (
    "quay.io/oauth2-proxy/oauth2-proxy:v7.15.6"
    "@sha256:c3415e8660af553f5e18f5d90db050614c02493c0ac6260ac59442f6d9b12048"
)

FORCED_RELOAD = "docker exec caddy caddy reload --config /etc/caddy/Caddyfile --force"


class TestUpgrade:
    """Tests for bringing Caddy and the running previews to the settings."""

    def caddy_runs(self, host: Host) -> list[str]:
        return [
            c for c in host.docker() if c.startswith("docker run --detach --name caddy")
        ]

    def test_should_start_the_login_with_the_secrets_in_its_env(
        self, host: Host
    ) -> None:
        assert host.run("upgrade").returncode == 0
        gets = [c for c in host.calls() if c.startswith("aws ssm get-parameter")]
        assert [g.split("--name ")[1].split()[0] for g in gets] == [
            f"/synnax-preview/oauth2-proxy/{name}"
            for name in ("client-id", "client-secret", "cookie-secret")
        ]
        docker = host.docker()
        run = next(
            c for c in docker if c.startswith("docker run --detach --name login")
        )
        pull = docker.index(f"docker pull --quiet {OAUTH2_PROXY}")
        assert pull < docker.index("docker rm --force login") < docker.index(run)
        for name in ("CLIENT_ID", "CLIENT_SECRET", "COOKIE_SECRET"):
            assert f"--env OAUTH2_PROXY_{name} " in run
        assert "license-key" not in run
        for flag in (
            "--provider=github",
            "--github-org=synnaxlabs",
            "--redirect-url=https://auth.preview.example.com/oauth2/callback",
            "--cookie-domain=.preview.example.com",
            "--whitelist-domain=.preview.example.com",
        ):
            assert f" {flag} " in f"{run} "

    def test_should_route_the_auth_site_to_the_login(self, host: Host) -> None:
        assert host.run("upgrade").returncode == 0
        cert = host.path / "acme" / "certificates" / "_.preview.example.com"
        assert (host.sites / "auth.caddy").read_text() == (
            "auth.preview.example.com {\n"
            f"    tls {cert}.crt {cert}.key\n"
            "    reverse_proxy login:4180\n"
            "}\n"
        )

    def test_should_keep_the_login_when_its_pull_fails(self, host: Host) -> None:
        (host.path / "pull_fails").touch()
        assert host.run("upgrade").returncode != 0
        assert "docker rm --force login" not in host.docker()

    def test_should_put_running_previews_behind_the_login(self, host: Host) -> None:
        host.containers((12, 100), (13, 200))
        host.site(12).write_text("route")
        assert host.run("upgrade").returncode == 0
        for pr in (12, 13):
            assert "forward_auth login:4180" in host.site(pr).read_text()
            assert f"reverse_proxy synnax-pr-{pr}:9090" in host.site(pr).read_text()

    def test_should_show_a_password_only_for_previews_that_have_one(
        self, host: Host
    ) -> None:
        host.containers((12, 100), (13, 200))
        host.password(12).write_text("password")
        assert host.run("upgrade").returncode == 0
        assert "handle /preview-login" in host.site(12).read_text()
        assert "/preview-login" not in host.site(13).read_text()
        assert host.password(12).read_text() == "password"

    def test_should_keep_caddy_when_a_login_secret_fails(self, host: Host) -> None:
        (host.path / "aws_fails").touch()
        assert host.run("upgrade").returncode != 0
        assert self.caddy_runs(host) == []
        assert "docker rm --force login" not in host.docker()

    def test_should_get_the_wildcard_certificate_first(self, host: Host) -> None:
        assert host.run("upgrade").returncode == 0
        assert host.docker()[0] == (
            f"docker run --rm --network host --volume {host.path}/acme:/acme"
            " --env AWS_REGION=us-east-1 --env AWS_HOSTED_ZONE_ID=Z123"
            f" {LEGO} run --accept-tos --no-random-sleep --dns route53"
            " --dns.resolvers 169.254.169.253:53 --dns.propagation.disable-ans"
            " --domains *.preview.example.com --path /acme"
        )

    def test_should_change_nothing_when_the_certificate_fails(self, host: Host) -> None:
        (host.path / "lego_fails").touch()
        assert host.run("upgrade").returncode != 0
        assert self.caddy_runs(host) == []

    def test_should_reload_a_running_caddy(self, host: Host) -> None:
        (host.path / "caddy_container").write_text(
            f"{CADDY} /etc/caddy {host.logs} /data\n"
        )
        assert host.run("upgrade").returncode == 0
        assert FORCED_RELOAD in host.docker()

    def test_should_start_caddy_with_the_access_log_mount(self, host: Host) -> None:
        assert host.run("upgrade").returncode == 0
        runs = self.caddy_runs(host)
        assert len(runs) == 1
        assert runs[0].startswith("docker run --detach --name caddy")
        assert f"--volume {host.logs}:{host.logs}" in runs[0]
        assert "--publish 443:443" in runs[0]
        assert "80:80" not in runs[0]

    def test_should_recreate_caddy_without_the_mount(self, host: Host) -> None:
        (host.path / "caddy_container").write_text(f"{CADDY} /etc/caddy /data\n")
        assert host.run("upgrade").returncode == 0
        assert "docker rm --force caddy" in host.docker()
        assert len(self.caddy_runs(host)) == 1

    def test_should_recreate_caddy_from_another_image(self, host: Host) -> None:
        (host.path / "caddy_container").write_text(
            f"caddy:2.10 /etc/caddy {host.logs} /data\n"
        )
        assert host.run("upgrade").returncode == 0
        docker = host.docker()
        runs = self.caddy_runs(host)
        assert len(runs) == 1
        assert runs[0].endswith(CADDY)
        pull = docker.index(f"docker pull --quiet {CADDY}")
        assert pull < docker.index("docker rm --force caddy") < docker.index(runs[0])

    def test_should_keep_caddy_with_the_mount(self, host: Host) -> None:
        (host.path / "caddy_container").write_text(
            f"{CADDY} /etc/caddy {host.logs} /data\n"
        )
        assert host.run("upgrade").returncode == 0
        assert self.caddy_runs(host) == []
        assert "docker rm --force caddy" not in host.docker()

    def test_should_apply_the_cpu_limit_to_running_previews(self, host: Host) -> None:
        (host.path / "caddy_container").write_text(f"{CADDY} {host.logs}\n")
        host.containers((12, 100), (13, 200))
        assert host.run("upgrade").returncode == 0
        updates = [c for c in host.docker() if c.startswith("docker update")]
        assert updates == [
            f"docker update --cpus 0.25 --cpu-shares 2 synnax-pr-{pr}"
            for pr in (12, 13)
        ]

    def test_should_lower_the_priority_of_running_simulators(self, host: Host) -> None:
        (host.path / "sims").write_text(f"{SIM}\n")
        assert host.run("upgrade").returncode == 0
        assert f"docker update --cpu-shares 2 {SIM}" in host.docker()

    def test_should_raise_the_agent_limits(self, host: Host) -> None:
        assert host.run("upgrade").returncode == 0
        assert host.agent_config.read_text() == AGENT_TEMPLATE.replace(
            '"CommandWorkersLimit" : 5', '"CommandWorkersLimit" : 60'
        ).replace('"CommandWorkerBufferLimit" : 5', '"CommandWorkerBufferLimit" : 100')

    def test_should_not_restart_the_agent(self, host: Host) -> None:
        assert host.run("upgrade").returncode == 0
        assert not any(c.startswith("systemd-run ") for c in host.calls())

    def test_should_keep_the_agent_config_when_the_template_has_no_buffer(
        self, host: Host
    ) -> None:
        host.agent_config.write_text("current\n")
        Path(f"{host.agent_config}.template").write_text("{}\n")
        assert host.run("upgrade").returncode != 0
        assert host.agent_config.read_text() == "current\n"


class TestDown:
    """Tests for removing the Core for a pull request."""

    def test_should_remove_the_core_route_and_mark(self, host: Host) -> None:
        host.site(12).write_text("route")
        host.mark(12).write_text("100 human\n")
        host.password(12).write_text("password")
        result = host.run("down", "12")
        assert result.returncode == 0, result.stderr
        assert host.docker() == [
            "docker rm --force synnax-pr-12",
            "docker exec caddy caddy reload --config /etc/caddy/Caddyfile",
            "docker ps --all --filter label=synnax.preview.sim.limits --format "
            "{{.Names}}",
            "docker image prune --all --force",
        ]
        assert not host.site(12).exists()
        assert not host.mark(12).exists()
        assert not host.password(12).exists()

    def test_should_keep_a_preview_deployed_after_the_close(self, host: Host) -> None:
        host.ready()
        assert host.run("up", "12", "image", "sample", "none", "300").returncode == 0
        host.site(12).write_text("route")
        assert host.run("down", "12", "200").returncode == 0
        assert host.site(12).exists()

    def test_should_reject_an_invalid_close_time(self, host: Host) -> None:
        assert host.run("down", "12", "soon").returncode != 0
        assert host.docker() == []


class TestSweep:
    """Tests for removing previews past the TTL."""

    def test_should_remove_only_expired_previews(self, host: Host) -> None:
        now = int(time.time())
        host.containers((12, now - 8 * 86400), (13, now - 86400))
        host.mark(12).write_text("0 none\n")
        host.mark(13).write_text("0 none\n")
        host.site(12).write_text("route")
        host.site(13).write_text("route")
        result = host.run("sweep")
        assert result.returncode == 0, result.stderr
        removed = [c for c in host.docker() if c.startswith("docker rm")]
        assert removed == ["docker rm --force synnax-pr-12"]
        assert not host.site(12).exists()
        assert host.site(13).exists()

    def test_should_keep_an_old_preview_viewed_within_the_ttl(self, host: Host) -> None:
        now = int(time.time())
        host.containers((12, now - 8 * 86400))
        host.mark(12).write_text("0 none\n")
        host.viewed(12, now - 3600)
        result = host.run("sweep")
        assert result.returncode == 0, result.stderr
        assert not [c for c in host.docker() if c.startswith("docker rm")]

    def test_should_keep_an_expired_preview_marked_human(self, host: Host) -> None:
        host.containers((12, int(time.time()) - 8 * 86400))
        host.mark(12).write_text("50 human\n")
        result = host.run("sweep")
        assert result.returncode == 0, result.stderr
        assert not [c for c in host.docker() if c.startswith("docker rm")]
        assert host.notices() == []

    def test_should_keep_an_expired_preview_without_a_mark(self, host: Host) -> None:
        host.containers((12, int(time.time()) - 8 * 86400))
        result = host.run("sweep")
        assert result.returncode == 0, result.stderr
        assert not [c for c in host.docker() if c.startswith("docker rm")]

    def test_should_write_a_notice_for_each_removed_preview(self, host: Host) -> None:
        now = int(time.time())
        host.containers((12, now - 8 * 86400), (13, now - 86400))
        host.mark(12).write_text("0 none\n")
        host.mark(13).write_text("0 none\n")
        result = host.run("sweep")
        assert result.returncode == 0, result.stderr
        assert host.notices() == ["12 expired"]

    def test_prunes_images_without_expired(self, host: Host) -> None:
        host.containers((13, int(time.time())))
        result = host.run("sweep")
        assert result.returncode == 0, result.stderr
        assert "docker image prune --all --force" in host.docker()

    def test_should_check_the_certificate(self, host: Host) -> None:
        assert host.run("sweep").returncode == 0
        assert len(lego_runs(host)) == 1
        assert FORCED_RELOAD not in host.docker()

    def test_should_reload_caddy_on_a_renewal(self, host: Host) -> None:
        (host.path / "renews").touch()
        assert host.run("sweep").returncode == 0
        assert host.docker()[-1] == FORCED_RELOAD

    def test_should_fail_when_the_renewal_fails(self, host: Host) -> None:
        (host.path / "lego_fails").touch()
        assert host.run("sweep").returncode != 0
        assert FORCED_RELOAD not in host.docker()


class TestNotices:
    """Tests for reading and deleting the notices of removed previews."""

    def write(self, host: Host, *lines: str) -> None:
        (host.sites / "notices").write_text("".join(f"{ln}\n" for ln in lines))

    def test_should_print_nothing_without_notices(self, host: Host) -> None:
        result = host.run("notices")
        assert result.returncode == 0, result.stderr
        assert result.stdout == ""

    def test_should_print_each_notice(self, host: Host) -> None:
        self.write(host, f"12 {AT} evicted 14", f"13 {AT} expired")
        result = host.run("notices")
        assert result.stdout.splitlines() == [f"12 {AT} evicted 14", f"13 {AT} expired"]

    def test_should_delete_only_the_acknowledged_notices(self, host: Host) -> None:
        later = "2026-11-22T11:00:00Z"
        self.write(
            host, f"12 {AT} evicted 14", f"12 {later} expired", f"13 {AT} expired"
        )
        result = host.run("ack", "12", AT, "13", AT)
        assert result.returncode == 0, result.stderr
        assert host.notices() == ["12 expired"]

    @pytest.mark.parametrize("args", [("notices",), ("ack", "12", AT)])
    def test_should_not_wait_for_a_deploy(
        self, host: Host, args: tuple[str, ...]
    ) -> None:
        self.write(host, f"12 {AT} expired")
        assert host.run(*args).returncode == 0
        assert (host.sites / ".notices.lock").exists()
        assert not (host.sites / ".lock").exists()

    def test_should_delete_the_file_with_the_last_notice(self, host: Host) -> None:
        self.write(host, f"12 {AT} expired")
        assert host.run("ack", "12", AT).returncode == 0
        assert not (host.sites / "notices").exists()

    @pytest.mark.parametrize("args", [("12",), ("12", "yesterday"), ("12;rm", AT)])
    def test_should_reject_an_invalid_ack(
        self, host: Host, args: tuple[str, ...]
    ) -> None:
        self.write(host, f"12 {AT} expired")
        assert host.run("ack", *args).returncode != 0
        assert host.notices() == ["12 expired"]


# Labels the sample image as holding a Console when the file "shell" exists, gives each
# "docker create" the id "sample-id", and makes "docker cp" copy "shell" as the Console
# unless the file "cp_fails" exists. Other calls go to the fake Docker.
CONSOLE_DOCKER = """#!/usr/bin/env bash
case "$1 $2" in
    "image inspect")
        echo "docker $*" >> "$FAKE_DIR/calls"
        if [[ -f "$FAKE_DIR/shell" ]]; then echo true; else echo "<no value>"; fi
        ;;
    "create "*)
        echo "docker $*" >> "$FAKE_DIR/calls"
        echo sample-id
        ;;
    "cp "*)
        echo "docker $*" >> "$FAKE_DIR/calls"
        [[ ! -f "$FAKE_DIR/cp_fails" ]] || exit 1
        mkdir "$3"
        cp "$FAKE_DIR/shell" "$3/index.html"
        ;;
    *) exec "$(dirname "$0")/docker-base" "$@" ;;
esac
"""


@pytest.fixture
def console_host(host: Host) -> Host:
    docker = host.path / "bin" / "docker"
    docker.rename(host.path / "bin" / "docker-base")
    write_stubs(host.path / "bin", {"docker": CONSOLE_DOCKER})
    return host


def consoles(host: Host) -> list[str]:
    path = host.path / "console"
    return sorted(p.name for p in path.iterdir()) if path.exists() else []


def serves(host: Host, pr: int, name: str) -> None:
    """Puts Console folder name in place for the site of pull request pr."""
    folder = host.path / "console" / name
    folder.mkdir(parents=True)
    (host.sites / f"pr-{pr}.console").write_text(f"{folder}\n")


class TestConsole:
    """Tests for serving the Console that a sample image holds."""

    def up(self, host: Host) -> subprocess.CompletedProcess[str]:
        host.ready()
        return host.run(
            "up", "12", "registry/synnax-preview:pr-12", "registry/sample:pr-12"
        )

    def test_should_copy_the_console_out_of_the_sample_image(
        self, console_host: Host
    ) -> None:
        (console_host.path / "shell").write_text("shell")
        result = self.up(console_host)
        assert result.returncode == 0, result.stderr
        folder = console_host.path / "console" / "pr-12-sample-id"
        assert (folder / "index.html").read_text() == "shell"
        assert (console_host.sites / "pr-12.console").read_text() == f"{folder}\n"
        docker = console_host.docker()
        create = docker.index("docker create registry/sample:pr-12")
        assert docker[create + 1 : create + 3] == [
            f"docker cp sample-id:/console {folder}",
            "docker rm sample-id",
        ]

    def test_should_serve_the_console_and_send_the_core_its_paths(
        self, console_host: Host
    ) -> None:
        (console_host.path / "shell").write_text("shell")
        assert self.up(console_host).returncode == 0
        site = console_host.site(12).read_text()
        folder = console_host.path / "console" / "pr-12-sample-id"
        assert (
            "    @core path /api/* /console/update/*\n"
            "    handle @core {\n"
            "        reverse_proxy synnax-pr-12:9090 {\n"
            "            stream_close_delay 1h\n"
            "        }\n"
            "    }\n"
            "    handle {\n"
            f"        root * {folder}\n"
        ) in site
        assert "        rewrite @page /index.html\n        file_server\n" in site
        assert "frame-ancestors 'none'" in site
        assert "forward_auth login:4180" in site

    def test_should_replace_the_console_of_a_redeploy(self, console_host: Host) -> None:
        serves(console_host, 12, "pr-12-old")
        (console_host.path / "shell").write_text("shell")
        assert self.up(console_host).returncode == 0
        assert consoles(console_host) == ["pr-12-sample-id"]

    def test_should_route_everything_to_the_core_without_a_console(
        self, console_host: Host
    ) -> None:
        serves(console_host, 12, "pr-12-old")
        assert self.up(console_host).returncode == 0
        assert not (console_host.sites / "pr-12.console").exists()
        assert consoles(console_host) == []
        assert not [c for c in console_host.docker() if c.startswith("docker cp")]
        site = console_host.site(12).read_text()
        assert "    handle {" not in site
        assert "handle @core" not in site
        assert (
            "    reverse_proxy synnax-pr-12:9090 {\n"
            "        stream_close_delay 1h\n"
            "    }\n"
            "}\n"
        ) in site

    def test_should_fail_and_keep_the_old_console_when_the_copy_fails(
        self, console_host: Host
    ) -> None:
        serves(console_host, 12, "pr-12-old")
        console_host.site(12).write_text("old site")
        (console_host.path / "shell").write_text("shell")
        (console_host.path / "cp_fails").touch()
        result = self.up(console_host)
        assert result.returncode != 0
        assert "could not copy the Console" in result.stderr
        assert console_host.site(12).read_text() == "old site"
        assert consoles(console_host) == ["pr-12-old"]
        assert "docker rm sample-id" in console_host.docker()

    def test_should_keep_the_consoles_that_other_sites_serve(
        self, console_host: Host
    ) -> None:
        serves(console_host, 13, "pr-13-other")
        (console_host.path / "shell").write_text("shell")
        assert self.up(console_host).returncode == 0
        assert consoles(console_host) == ["pr-12-sample-id", "pr-13-other"]

    def test_should_remove_the_console_with_the_preview(self, host: Host) -> None:
        serves(host, 12, "pr-12-old")
        assert host.run("down", "12").returncode == 0
        assert not (host.sites / "pr-12.console").exists()
        assert consoles(host) == []

    def test_should_keep_the_console_of_a_running_preview_on_upgrade(
        self, host: Host
    ) -> None:
        (host.path / "caddy_container").write_text(f"{CADDY} {host.logs}\n")
        host.containers((12, 100))
        serves(host, 12, "pr-12-old")
        assert host.run("upgrade").returncode == 0
        folder = host.path / "console" / "pr-12-old"
        assert f"root * {folder}" in host.site(12).read_text()
        assert consoles(host) == ["pr-12-old"]


POST = Path(__file__).resolve().parents[1] / "post_preview_notices.sh"

# Prints the notices in the file "notices" the way SSM does, with a tab before standard
# error, and logs every command. A command whose name is a file ends with the status in
# that file, as a host that did not finish it or failed it does.
FAKE_RUN = """#!/usr/bin/env bash
echo "run $COMMAND" >> "$FAKE_DIR/calls"
read -r _ name _ <<< "$COMMAND"
if [[ -f "$FAKE_DIR/status-$name" ]]; then
    echo "Status: $(cat "$FAKE_DIR/status-$name")"
    exit 1
fi
if [[ $COMMAND == *" notices" ]]; then
    cat "$FAKE_DIR/notices" 2> /dev/null || true
    printf '\\t\\n'
fi
echo "Status: Success"
"""

# Lists the preview comment of pull request N from the file "comment-N" as
# "<id> <updated_at>", and fails a PATCH when the file "patch_fails" exists. The next
# call fails with an HTTP 502 when the file "fails_once" exists. Each call is logged on
# one line.
FAKE_GH = """#!/usr/bin/env bash
args=$*
echo "gh ${args//$'\\n'/ }" >> "$FAKE_DIR/calls"
if [[ -f "$FAKE_DIR/fails_once" ]]; then
    rm "$FAKE_DIR/fails_once"
    echo "gh: Server Error (HTTP 502)" >&2
    exit 1
fi
if [[ $* == *PATCH* ]]; then
    [[ ! -f "$FAKE_DIR/patch_fails" ]] || exit 1
    exit 0
fi
pr=$(sed -n 's|.*/issues/\\([0-9]*\\)/comments.*|\\1|p' <<< "$*")
cat "$FAKE_DIR/comment-$pr" 2> /dev/null || true
"""


class Poster:
    """The notice poster with fake gh and SSM commands."""

    def __init__(self, path: Path) -> None:
        self.path = path
        copies = {s.name: s.read_text() for s in (POST, POST.parent / "gh_api.sh")}
        scripts = write_stubs(
            path / "scripts", {**copies, "run_preview_command.sh": FAKE_RUN}
        )
        bin_dir = write_stubs(path / "bin", {"gh": FAKE_GH})
        (path / "calls").touch()
        self.script = scripts / POST.name
        self.env = stub_env(
            bin_dir,
            FAKE_DIR=str(path),
            INSTANCE="i-1",
            GITHUB_REPOSITORY="synnaxlabs/synnax",
            GH_API_RETRY_DELAY="0",
        )

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(self.script)], env=self.env, capture_output=True, text=True
        )

    def calls(self) -> list[str]:
        return (self.path / "calls").read_text().splitlines()

    def patches(self) -> list[str]:
        return [c for c in self.calls() if c.startswith("gh api -X PATCH")]

    def acks(self) -> list[str]:
        return [
            c for c in self.calls() if c.startswith("run /usr/local/bin/preview ack")
        ]


@pytest.fixture
def poster(tmp_path: Path) -> Poster:
    return Poster(tmp_path)


class TestPostNotices:
    """Tests for posting the notices of removed previews to their comments."""

    def test_should_post_an_eviction_and_acknowledge_it(self, poster: Poster) -> None:
        (poster.path / "notices").write_text(f"12 {AT} evicted 14\n")
        (poster.path / "comment-12").write_text("900 2026-11-22T09:00:00Z\n")
        result = poster.run()
        assert result.returncode == 0, result.stderr
        [patch] = poster.patches()
        assert "issues/comments/900" in patch
        assert "preview of #14" in patch
        assert poster.acks() == [f"run /usr/local/bin/preview ack 12 {AT}"]

    def test_should_post_an_expiry(self, poster: Poster) -> None:
        (poster.path / "notices").write_text(f"13 {AT} expired\n")
        (poster.path / "comment-13").write_text("901 2026-11-22T09:00:00Z\n")
        assert poster.run().returncode == 0
        [patch] = poster.patches()
        assert "no deploy or view" in patch

    def test_should_keep_a_newer_comment_and_acknowledge(self, poster: Poster) -> None:
        (poster.path / "notices").write_text(f"12 {AT} expired\n")
        (poster.path / "comment-12").write_text("900 2026-11-22T11:00:00Z\n")
        assert poster.run().returncode == 0
        assert poster.patches() == []
        assert poster.acks() == [f"run /usr/local/bin/preview ack 12 {AT}"]

    def test_should_acknowledge_nothing_when_a_post_fails(self, poster: Poster) -> None:
        (poster.path / "notices").write_text(f"12 {AT} expired\n")
        (poster.path / "comment-12").write_text("900 2026-11-22T09:00:00Z\n")
        (poster.path / "patch_fails").touch()
        assert poster.run().returncode != 0
        assert poster.acks() == []

    @pytest.mark.parametrize("status", ["Pending", "InProgress", "Delayed", "TimedOut"])
    @pytest.mark.parametrize("command", ["notices", "ack"])
    def test_should_pass_with_a_warning_when_the_host_is_busy(
        self, poster: Poster, command: str, status: str
    ) -> None:
        (poster.path / "notices").write_text(f"12 {AT} expired\n")
        (poster.path / f"status-{command}").write_text(status)
        result = poster.run()
        assert result.returncode == 0, result.stderr
        assert "::warning::The preview host is busy" in result.stdout

    @pytest.mark.parametrize("command", ["notices", "ack"])
    def test_should_fail_when_the_command_fails(
        self, poster: Poster, command: str
    ) -> None:
        (poster.path / "notices").write_text(f"12 {AT} expired\n")
        (poster.path / f"status-{command}").write_text("Failed")
        result = poster.run()
        assert result.returncode != 0
        assert "Status: Failed" in result.stdout

    def test_should_retry_a_server_error(self, poster: Poster) -> None:
        (poster.path / "notices").write_text(f"12 {AT} expired\n")
        (poster.path / "comment-12").write_text("900 2026-11-22T09:00:00Z\n")
        (poster.path / "fails_once").touch()
        result = poster.run()
        assert result.returncode == 0, result.stderr
        assert len(poster.patches()) == 1
        lists = [c for c in poster.calls() if c.startswith("gh api --paginate")]
        assert len(lists) == 2
        assert poster.acks() == [f"run /usr/local/bin/preview ack 12 {AT}"]

    def test_should_acknowledge_nothing_without_notices(self, poster: Poster) -> None:
        assert poster.run().returncode == 0
        assert poster.acks() == []


class TestArguments:
    """Tests for rejected arguments."""

    @pytest.mark.parametrize(
        "args", [("up", "abc", "image", "sample"), ("down", "12;rm"), ("down", "")]
    )
    def test_should_reject_an_invalid_pull_request(
        self, host: Host, args: tuple[str, ...]
    ) -> None:
        result = host.run(*args)
        assert result.returncode == 1
        assert "invalid pull request number" in result.stderr
        assert host.docker() == []

    def test_should_reject_an_invalid_review_mark(self, host: Host) -> None:
        result = host.run("up", "12", "image", "sample", "bot", "100")
        assert result.returncode == 1
        assert "invalid review mark" in result.stderr
        assert host.docker() == []

    def test_should_reject_an_unknown_command(self, host: Host) -> None:
        result = host.run("restart")
        assert result.returncode == 2
        assert "usage:" in result.stderr
