#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
TPC (Thrust Chamber) pressurization control sequence for a rocket engine.

To run this example:

Terminal 1 - Start the TPC simulator:
    cd client/py
    uv run python -m examples.simulators.tpc

Terminal 2 - Run the control sequence:
    cd client/py
    uv run python -m examples.control.tpc.control_sequence

When the Core has a Sift environment, each Test range uploads to Sift after its
analysis.
"""

import dataclasses
import time
from collections.abc import Callable

import numpy as np
from scipy.signal import find_peaks

import synnax as sy

client = sy.Synnax()

from examples.control.tpc.common import (
    GAS_BOOSTER_ISO_CMD,
    OX_MPV_CMD,
    OX_PRESS_CMD,
    OX_PRESS_STATE,
    OX_PT_1,
    OX_VENT_CMD,
    PRESS_ISO_CMD,
    PRESS_PT_1,
    SENSORS,
    VALVES,
)


def above(channel: str, target: float) -> Callable[[sy.Controller], bool]:
    """Returns a condition that holds once the channel's value exceeds target."""
    return lambda c: bool(c[channel] > target)


@dataclasses.dataclass
class TPCParameters:
    l_stand_press_target: int
    scuba_press_target: int
    press_1_step: int
    press_2_step: int
    press_step_delay: float
    tpc_upper_bound: int
    tpc_lower_bound: int


TPC_CMD = OX_PRESS_CMD
TPC_CMD_ACK = OX_PRESS_STATE
MPV_CMD = OX_MPV_CMD
SUPPLY_CMD = GAS_BOOSTER_ISO_CMD
VENT_CMD = OX_VENT_CMD
PRESS_TANK_PT = PRESS_PT_1
FUEL_TANK_PT = OX_PT_1
START_SIM_CMD = "start_sim_cmd"

sim_cmd_time = client.channels.create(
    name=f"{START_SIM_CMD}_time",
    data_type=sy.DataType.TIMESTAMP,
    is_index=True,
    retrieve_if_name_exists=True,
)

sim_cmd = client.channels.create(
    name=START_SIM_CMD,
    data_type=sy.DataType.UINT8,
    index=sim_cmd_time.key,
    retrieve_if_name_exists=True,
)

AUTO_LOGS = "auto_logs"

auto_logs = client.channels.create(
    name=AUTO_LOGS,
    data_type=sy.DataType.STRING,
    virtual=True,
    retrieve_if_name_exists=True,
)


LABEL_COLORS = {
    "TPC": "#3774D0",
    "Baseline": "#8A8A8A",
    "Tuned": "#7B2CBF",
    "Nominal": "#2E9E44",
    "Overshoot": "#E5484D",
    "Aborted": "#F5A524",
}
OVERSHOOT_LIMIT = 2


def get_label(name: str) -> sy.Label:
    """Returns the label with this name, and creates it only when none exists."""
    existing = client.labels.retrieve(names=[name])
    if len(existing) > 0:
        return existing[0]
    return client.labels.create(name=name, color=LABEL_COLORS[name])


def add_labels(rng: sy.Range, *names: str) -> None:
    rng.add_label(*(get_label(name).key for name in names))


SIFT_ASSET = "tpc_test_stand"
# Command channels are virtual and store no data, so only sensors and valve states
# go to Sift.
SIFT_CHANNELS = [*SENSORS, *VALVES.values()]


def sift_environment() -> sy.sift.environment.Environment | None:
    """Returns the first Sift environment in the Core, or None when it has none."""
    environments = client.sift.environments.retrieve(limit=1)
    if len(environments) == 0:
        print("No Sift environment in the Core, so no ranges upload to Sift.")
        return None
    return environments[0]


def upload_to_sift(env: sy.sift.environment.Environment | None, rng: sy.Range) -> None:
    """Queues an upload of the range to Sift. Its labels become tags in Sift."""
    if env is None:
        return
    channels = client.channels.retrieve(SIFT_CHANNELS)
    status = sy.sift.upload(
        client.tasks,
        env,
        asset=SIFT_ASSET,
        channels=[ch.key for ch in channels],
        range_key=rng.key,
    )
    print(f"Queued Sift upload of {rng.name} to {SIFT_ASSET} (status {status})")


def start_sim_cmd(aut: sy.Controller) -> bool:
    return sim_cmd.key in aut.state and aut[START_SIM_CMD] == 1


def log(aut: sy.Controller, msg: str) -> None:
    aut.set(
        AUTO_LOGS,
        f"TPC  {sy.Timestamp.now().datetime().strftime('%H:%M:%S.%f')}  {msg}",
    )


def execute_auto(
    params: TPCParameters, *, trial: str, wait_for_confirm: bool = False
) -> sy.Range:
    def run_tpc(auto: sy.Controller) -> bool | np.bool_:
        pressure = auto[FUEL_TANK_PT]
        one_open = auto[TPC_CMD_ACK]
        if pressure > params.tpc_upper_bound:
            if one_open:
                auto[TPC_CMD] = False
                log(auto, "TPC Valve Closed")
        elif pressure < params.tpc_lower_bound and not one_open:
            auto[TPC_CMD] = True
            log(auto, "TPC Valve Open")
        return pressure < 15

    open_rngs: list[sy.Range] = []

    def open_rng(name: str, color: str, parent: sy.Range | None = None) -> sy.Range:
        """Creates a range that stays in progress until close_rng sets its end."""
        span = sy.TimeRange(sy.Timestamp.now(), sy.Timestamp.MAX)
        if parent is None:
            rng = client.ranges.create(name=name, time_range=span, color=color)
        else:
            rng = parent.create_child_range(name=name, time_range=span, color=color)
        add_labels(rng, "TPC", trial)
        open_rngs.append(rng)
        return rng

    def close_rng(rng: sy.Range) -> sy.Range:
        """Ends the range now, which marks it completed."""
        client.ranges.set_end(rng.key, sy.Timestamp.now())
        open_rngs.remove(rng)
        return client.ranges.retrieve(key=rng.key)

    with client.control.acquire(
        "Autosequence",
        write=[TPC_CMD, MPV_CMD, SUPPLY_CMD, VENT_CMD, PRESS_ISO_CMD, AUTO_LOGS],
        read=[TPC_CMD_ACK, PRESS_TANK_PT, FUEL_TANK_PT, START_SIM_CMD],
        write_authorities=[250],
    ) as ctrl:
        if wait_for_confirm:
            print("Waiting for confirmation to start test")
            log(ctrl, "Waiting for confirmation to start test")
            ctrl.wait_until(start_sim_cmd)
            print("Starting TPC Test")
            log(ctrl, "Starting TPC Test")
        parent_rng = open_rng("TPC Test", "#8B5CF6")
        try:
            log(ctrl, "Starting TPC Test. Setting initial system state.")
            ctrl.set(
                {
                    TPC_CMD: 0,
                    MPV_CMD: 0,
                    SUPPLY_CMD: 0,
                    VENT_CMD: 1,
                }
            )

            ctrl.sleep(2)

            log(ctrl, "Pressing SCUBA and L-Stand to 50 PSI")

            # Pressurize l-stand and scuba to 50 PSI
            # Open TPC Valve
            ctrl[TPC_CMD] = True
            ctrl[PRESS_ISO_CMD] = True

            setup_rng = open_rng("Setup", "#D81E5B", parent_rng)

            curr_target = params.press_1_step
            while True:
                log(ctrl, f"Pressing L-Stand to {curr_target} PSI")
                ctrl[SUPPLY_CMD] = True
                ctrl.wait_until(above(FUEL_TANK_PT, curr_target))
                ctrl[SUPPLY_CMD] = False
                curr_target += params.press_1_step
                curr_target = min(curr_target, params.l_stand_press_target)
                if ctrl[FUEL_TANK_PT] > params.l_stand_press_target:
                    break
                log(
                    ctrl,
                    f"Holding at {curr_target} PSI for {params.press_step_delay} "
                    "seconds",
                )
                ctrl.sleep(params.press_step_delay)

            close_rng(setup_rng)
            press_rng = open_rng("Pressurization", "#1E90FF", parent_rng)

            log(ctrl, "L-Stand Pressurized. Waiting for five seconds")
            ctrl.sleep(params.press_step_delay)
            # ISO off TESCOM and press scuba with ISO
            ctrl[TPC_CMD] = False
            ctrl[PRESS_ISO_CMD] = False
            ctrl[SUPPLY_CMD] = False

            curr_target = params.l_stand_press_target + params.press_2_step
            while True:
                log(ctrl, f"Pressing Press Tank to {curr_target} PSI")
                ctrl[SUPPLY_CMD] = True
                ctrl.wait_until(above(PRESS_TANK_PT, curr_target))
                ctrl[SUPPLY_CMD] = False
                curr_target += params.press_2_step
                curr_target = min(curr_target, params.scuba_press_target)
                if ctrl[PRESS_TANK_PT] > params.scuba_press_target:
                    break
                log(
                    ctrl,
                    f"Holding at {curr_target} PSI for {params.press_step_delay} "
                    "seconds",
                )
                ctrl.sleep(params.press_step_delay)

            log(ctrl, "Pressurized. Waiting for five seconds")
            ctrl.sleep(2)

            close_rng(press_rng)
            rng = open_rng("Test", "#bada55", parent_rng)

            log(ctrl, "Opening MPV")
            ctrl[PRESS_ISO_CMD] = True
            ctrl[MPV_CMD] = True
            ctrl.wait_until(lambda c: run_tpc(c))
            log(ctrl, "Test complete. Safeing System")

            rng = close_rng(rng)
            rng.metadata.create(
                {
                    "l_stand_press_target": f"{params.l_stand_press_target} PSI",
                    "scuba_press_target": f"{params.scuba_press_target} PSI",
                    "press_1_step": f"{params.press_1_step} PSI",
                    "press_2_step": f"{params.press_2_step} PSI",
                    "press_step_delay": f"{params.press_step_delay} seconds",
                    "tpc_upper_bound": f"{params.tpc_upper_bound} PSI",
                    "tpc_lower_bound": f"{params.tpc_lower_bound} PSI",
                }
            )

            ctrl.set(
                {
                    TPC_CMD: 1,
                    SUPPLY_CMD: 0,
                    # Open vent
                    VENT_CMD: 0,
                    MPV_CMD: 0,
                }
            )
            close_rng(parent_rng)
            return rng

        except KeyboardInterrupt:
            log(ctrl, "Test interrupted. Safeing System")
            add_labels(parent_rng, "Aborted")
            ctrl.set(
                {
                    TPC_CMD: 1,
                    SUPPLY_CMD: 0,
                    VENT_CMD: 0,
                    MPV_CMD: 1,
                }
            )
            raise
        finally:
            # A test that stops early still ends every range it opened.
            for open_ in list(reversed(open_rngs)):
                close_rng(open_)


def perform_analysis(params: TPCParameters, rng: sy.Range) -> TPCParameters:
    print("Performing analysis on the test results. Starting with a 5 second sleep")
    time.sleep(5)
    fuel_pt = rng[FUEL_TANK_PT].to_numpy()
    peaks, _ = find_peaks(fuel_pt, height=params.tpc_upper_bound)
    avg_diff = np.mean(fuel_pt[peaks] - params.tpc_upper_bound)
    rng.metadata.create("overshoot_avg", f"{avg_diff} PSI")
    add_labels(rng, "Overshoot" if avg_diff > OVERSHOOT_LIMIT else "Nominal")
    tpc_upper_bound = params.tpc_upper_bound - avg_diff
    return TPCParameters(
        l_stand_press_target=params.l_stand_press_target,
        scuba_press_target=params.scuba_press_target,
        press_1_step=params.press_1_step,
        press_2_step=params.press_2_step,
        press_step_delay=params.press_step_delay,
        tpc_upper_bound=tpc_upper_bound,
        tpc_lower_bound=params.tpc_lower_bound,
    )


if __name__ == "__main__":
    initial_params = TPCParameters(
        l_stand_press_target=65,
        scuba_press_target=275,
        press_1_step=20,
        press_2_step=50,
        press_step_delay=1,
        tpc_upper_bound=50,
        tpc_lower_bound=45,
    )
    sift_env = sift_environment()
    res = execute_auto(initial_params, trial="Baseline", wait_for_confirm=True)
    next_params = perform_analysis(initial_params, res)
    upload_to_sift(sift_env, res)
    res = execute_auto(next_params, trial="Tuned")
    next_params.tpc_upper_bound = initial_params.tpc_upper_bound
    perform_analysis(next_params, res)
    upload_to_sift(sift_env, res)
