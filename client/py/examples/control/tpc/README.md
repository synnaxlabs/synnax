# Tank pressurization control sequence

This directory contains a control sequence to simulate a tank-pressure control (TPC)
test sequence. TPC sequences are commonly used to control the pressure in rocket
propellant tanks.

## Files

This directory contains several files:

- `common.py`: The names of the valves and sensors on the TPC system.
- `control_sequence.py`: The main control sequence that runs the pressurization and
  venting process. This sequence also reruns the test with more optimal control bounds.
- `threshold_detection.py`: A script that will automatically create
  [ranges](https://docs.synnaxlabs.com/reference/ranges) when the fuel tank pressure
  rises above a certain threshold.
- `schematic.json`: An example schematic that can be imported into Console to visualize
  and control the TPC system.

The simulator for this example is located in `examples/simulators/tpc.py`.

## Running the example

To run the example, make sure you have:

1. A Synnax Core running locally. See the
   [Set up Synnax Enterprise](https://docs.synnaxlabs.com/reference/enterprise) guide
   for more information.
2. The Synnax Python client installed. See the
   [Quick Start](https://docs.synnaxlabs.com/reference/client/quick-start) guide for
   more information.
3. Optionally, the Synnax Console installed and set up to visualize the data generated
   by the control sequence. See the
   [Connect the Console](https://docs.synnaxlabs.com/reference/enterprise/console) guide
   for more information.

If you are using the Console, you can use a combination of
[Schematics](https://docs.synnaxlabs.com/reference/visualize/schematics) and
[Line Plots](https://docs.synnaxlabs.com/reference/visualize/line-plots) to visualize
the state of the system over time.

Once you have a Synnax Core running, start the TPC simulator in one terminal:

```bash
cd client/py
uv run python -m examples.simulators.tpc
```

Then, run the control sequence in another terminal:

```bash
cd client/py
uv run python -m examples.control.tpc.control_sequence
```

You can also optionally run the threshold detection sequence:

```bash
cd client/py
uv run python -m examples.control.tpc.threshold_detection
```

The control sequence will run and you should see the pressure in the system increase and
decrease over time. You should also see the state of the pressurization system update in
the Console.

## Using the operator schematic

This directory includes an example schematic (`schematic.json`) that provides a visual
interface for monitoring and controlling the example TPC system. To use it:

1. Import the schematic into Console by dragging and dropping `schematic.json` into the
   Console window, or by right-clicking a project in the projects toolbar and selecting
   "Import components".
2. Once imported, you'll need to connect the schematic elements to your channels. All
   channel keys in the schematic have been left empty so you can configure them for your
   specific setup.
3. To add channel keys, select each schematic element (valve, sensor, or display), then
   open the **Properties** tab in the schematic toolbar. Then select the channel from
   your Core that corresponds to the element.
4. Make sure the channel names match those defined in `common.py` (e.g., `ox_press_cmd`,
   `fuel_pt_1`, etc.).

Once configured, the schematic will display live sensor values and allow you to manually
control valves and other components in the TPC system.
