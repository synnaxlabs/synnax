#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
Simulates a TVC actuator load test stand. A servo drive powers an electromechanical
actuator (EMA), the unit under test, which pushes through a load cell into a hydraulic
load cylinder. A servo valve sets the cylinder's pressures so the load opposes the
EMA like the aerodynamic and inertial load of a gimballed nozzle: a spring rate on
stroke plus damping on speed.

Without commands the EMA sweeps a 0.5 Hz sine of ±20 mm. tvc_ema_position_cmd sets a
fixed position, and tvc_load_rate_cmd sets the spring rate in N/mm.

    cd client/py
    uv run python -m examples.simulators.tvc_load_stand
"""

import math
import random
from typing import override

import synnax as sy
from examples.simulators.simdaq import SimDAQ

TIME = "tvc_time"

EMA_POSITION_CMD = "tvc_ema_position_cmd"
LOAD_RATE_CMD = "tvc_load_rate_cmd"

DRIVE_BUS_VOLTAGE = "tvc_drive_bus_voltage"
EMA_CURRENT = "tvc_ema_current"
EMA_POSITION = "tvc_ema_position"  # LVDT-101
EMA_MOTOR_TEMP = "tvc_ema_motor_temp"  # TC-101
LOAD_CELL = "tvc_load_cell"  # LC-101
CYL_PRESSURE_A = "tvc_cyl_pressure_a"  # PT-201
CYL_PRESSURE_B = "tvc_cyl_pressure_b"  # PT-202
SERVO_VALVE_SPOOL = "tvc_servo_valve_spool"
HPU_SUPPLY_PRESSURE = "tvc_hpu_supply_pressure"

COMMANDS = (EMA_POSITION_CMD, LOAD_RATE_CMD)
SENSORS = (
    DRIVE_BUS_VOLTAGE,
    EMA_CURRENT,
    EMA_POSITION,
    EMA_MOTOR_TEMP,
    LOAD_CELL,
    CYL_PRESSURE_A,
    CYL_PRESSURE_B,
    SERVO_VALVE_SPOOL,
    HPU_SUPPLY_PRESSURE,
)

RATE = 100
DT = 1 / RATE
STROKE_MM = 25.0
MAX_SPEED_MM_S = 120.0
DEFAULT_LOAD_RATE_N_PER_MM = 600.0
DAMPING_N_PER_MM_S = 20.0
MAX_LOAD_N = 25_000.0
PISTON_AREA_IN2 = 4.0
N_PER_LBF = 4.448
SUPPLY_PSI = 3000.0
RETURN_PSI = 50.0
KT_N_PER_A = 900.0  # EMA force constant at the rod
AMBIENT_C = 22.0


def noise(scale: float) -> float:
    return random.gauss(0, scale)


class TVCLoadStandSimDAQ(SimDAQ):
    """Simulates an EMA working against a servo-hydraulic opposing load."""

    description = "Run the TVC actuator load stand simulator standalone"

    @override
    def _create_channels(self) -> None:
        self.log("Creating channels...")
        client = self.client
        index = client.channels.create(
            name=TIME, is_index=True, retrieve_if_name_exists=True
        )
        client.channels.create(
            [
                sy.Channel(name=n, data_type=sy.DataType.FLOAT32, virtual=True)
                for n in COMMANDS
            ],
            retrieve_if_name_exists=True,
        )
        client.channels.create(
            [
                sy.Channel(name=n, data_type=sy.DataType.FLOAT32, index=index.key)
                for n in SENSORS
            ],
            retrieve_if_name_exists=True,
        )
        self.log("Channels created successfully")

    @override
    def _run_loop(self) -> None:
        self.log("Starting simulation loop...")
        loop = sy.Loop(sy.Rate.HZ * RATE, precise=False)
        position_cmd: float | None = None
        load_rate = DEFAULT_LOAD_RATE_N_PER_MM
        pos, vel = 0.0, 0.0
        motor_temp = AMBIENT_C
        supply = SUPPLY_PSI
        t = 0.0
        tick = 0

        with self.client.open_streamer(list(COMMANDS)) as streamer:
            with self.client.open_writer(
                sy.Timestamp.now(),
                channels=[TIME, *SENSORS],
                name="TVC Load Stand Sim DAQ",
            ) as writer:
                while self._running and loop.wait():
                    while (frame := streamer.read(timeout=0)) is not None:
                        for ch, series in frame.items():
                            value = float(series.to_numpy()[-1])
                            if ch == EMA_POSITION_CMD:
                                position_cmd = value
                            elif ch == LOAD_RATE_CMD:
                                load_rate = max(0.0, value)
                            self.log(f"Received command: {ch}={value}")
                    t += DT
                    tick += 1

                    # The EMA tracks its setpoint with a speed limit.
                    target = (
                        20 * math.sin(2 * math.pi * 0.5 * t)
                        if position_cmd is None
                        else position_cmd
                    )
                    target = max(-STROKE_MM, min(STROKE_MM, target))
                    want = max(-MAX_SPEED_MM_S, min(MAX_SPEED_MM_S, 8 * (target - pos)))
                    vel += (want - vel) * 0.2
                    pos += vel * DT

                    # The load opposes the EMA: a spring on stroke, damping on speed.
                    load = -(load_rate * pos + DAMPING_N_PER_MM_S * vel)
                    load = max(-MAX_LOAD_N, min(MAX_LOAD_N, load))

                    # The servo valve splits supply across the cylinder to make the
                    # load: side A pushes toward the EMA, side B away from it.
                    dp = load / N_PER_LBF / PISTON_AREA_IN2
                    mid = (supply + RETURN_PSI) / 2
                    p_a = max(RETURN_PSI, min(supply, mid + dp / 2))
                    p_b = max(RETURN_PSI, min(supply, mid - dp / 2))
                    spool = max(-100.0, min(100.0, 100 * dp / (supply - RETURN_PSI)))
                    supply = SUPPLY_PSI - 0.02 * abs(vel) * 10 + noise(4)

                    # The EMA's current follows the force it must make, and the
                    # motor warms with I²R and cools toward ambient.
                    current = abs(load) / KT_N_PER_A + 0.4
                    motor_temp += (
                        (0.0009 * current**2 - 0.002 * (motor_temp - AMBIENT_C))
                        * DT
                        * 10
                    )
                    bus = 270 - 0.15 * current

                    writer.write(
                        {
                            TIME: sy.Timestamp.now(),
                            DRIVE_BUS_VOLTAGE: bus + noise(0.2),
                            EMA_CURRENT: current + noise(0.05),
                            EMA_POSITION: pos + noise(0.01),
                            EMA_MOTOR_TEMP: motor_temp + noise(0.05),
                            LOAD_CELL: -load + noise(15),
                            CYL_PRESSURE_A: p_a + noise(3),
                            CYL_PRESSURE_B: p_b + noise(3),
                            SERVO_VALVE_SPOOL: spool + noise(0.2),
                            HPU_SUPPLY_PRESSURE: supply,
                        }
                    )
                    if tick % (RATE * 5) == 0:
                        self.log(
                            f"pos={pos:.1f} mm load={-load:.0f} N I={current:.1f} A "
                            f"T={motor_temp:.1f} °C PA={p_a:.0f} PB={p_b:.0f} psi"
                        )

        self.log("Simulation loop stopped")


if __name__ == "__main__":
    TVCLoadStandSimDAQ.main()
