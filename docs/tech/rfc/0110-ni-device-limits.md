# 110 NI device limits

- **Author**: Emiliano Bonilla
- **Date**: 2026-11-12
- **Related**:
  [RFC 0056 - Task autosave with deploy-on-start](0056-task-autosave-deploy-on-start.md),
  [RFC 0094 - NI physical channels](0094-ni-physical-channels.md)

## 0 Summary

An NI task form shows only the choices that a device supports, and a value that the
device rejects shows as an error on its field. The probe data decides the choices:
channel types, terminal configurations, and now input ranges, through a new Lyra
`Bounds.Select`. The Driver has the final word on values. At Start, it runs DAQmx Verify
and sends each DAQmx error back as a field error. The Console checks a value only
against a limit that the hardware data gives exactly, and a limit that can be wrong only
warns.

## 1 Motivation

Today a bad value shows as "Failed to start task" with the raw DAQmx text, and the user
must find the field. Some limits in the static device data are also wrong on real
hardware:

- The NI 9211 reports a 14.29 Hz multi-channel maximum, but DAQmx Verify accepts 100 Hz
  on four channels. The Console check of this limit only warns
  (`console/src/feature/ni/task/checks.ts:100-111`).
- The NI 9229 runs a requested 1000 Hz at 1612.9 Hz and 1700 Hz at 1724.14 Hz, with no
  error. The Driver stamps samples from the configured rate
  (`driver/common/sample_clock.h:181-217`), so the timestamps are wrong.
- No device on the test station reports current ranges, but current channels work. The
  limit is the voltage range over a 249 Ω shunt.

DAQmx Verify caught every bad value we tried: ranges, a minimum above the maximum,
rates, internal excitation, and built-in CJC. It does not reserve hardware. The lists
that DAQmx reports are exact for choices, such as types and terminal configurations.
Static data fails for values.

Prior art agrees. DAQ Assistant, FlexLogger, MATLAB, and DAQami take choices from static
device data and let the vendor driver reject values at run time. None of them checks
values before a run.

## 2 Principles

1. **Static data decides the choices, the Driver has the final word on values**: A
   select lists only what the probe reported. DAQmx Verify checks each number at Start.
2. **Exact limits only**: The Console gives an error only for a limit that the hardware
   data gives exactly, such as the minimum rate, the single-channel maximum rate, or the
   outer bounds of the input ranges. A limit that can be wrong on some devices, such as
   the multi-channel rate, only warns, so it never blocks a start that DAQmx accepts.
3. **Errors land on fields**: An error that names a field shows on that field. The task
   status still says what failed.
4. **No test tasks in the probe**: The probe reads what DAQmx reports. It does not try
   values to find the ones that pass.

## 3 Design

### 3.0 Verify at Start

The Driver configures a task only at boot and at Start (RFC 0056), and the NI Driver
makes the DAQmx task only at Start (`driver/ni/read_task.h:315-327`). After it adds the
channels and the timing, it now calls `DAQmxTaskControl` with `DAQmx_Val_Task_Verify`. A
failure stops the start, as any start error does today.

### 3.1 Field errors on the wire

A start error that names a field becomes a validation error with the JSON shape of
config parse errors (`x::json::Parser::error_json`):

```json
{
  "errors": [
    { "path": "channels.2.range.lower", "message": "Must be between -60 and 60" }
  ]
}
```

The common `StatusHandler` puts this object in `status.details.data` and writes each
error as a `path: message` line in the description. An error status replaces
`details.data` with its field errors, or clears it when the error has none, and the next
start drops them with the error. A status with no error keeps the task data, such as the
scope data of an Arc task. `handle_config_err` does the same for parse errors at
configure, also when the task still runs its last config. So every integration that
returns a validation error gets field errors.

### 3.2 From DAQmx property to field

A DAQmx error names a property in a `Property:` line. A fixed table maps each property
to a config field:

| DAQmx property                                 | Field                        |
| ---------------------------------------------- | ---------------------------- |
| `DAQmx_AI_Min`, `DAQmx_AO_Min`, `DAQmx_CI_Min` | `range.lower`                |
| `DAQmx_AI_Max`, `DAQmx_AO_Max`, `DAQmx_CI_Max` | `range.upper`                |
| `DAQmx_AI_TermCfg`, `DAQmx_AO_TermCfg`         | `terminal_config`            |
| `DAQmx_AI_Thrmcpl_CJCSrc`                      | `cjc.source`                 |
| `DAQmx_SampClk_Rate`                           | `sample_rate`, on the task   |
| `DAQmx_SampClk_Src`                            | `timing_source`, on the task |

The Driver maps a property only to a field that the channel type has. For example, a
microphone channel and a function generator have no minimum. An error on such a type
stays a plain error, led by the DAQmx channel name.

The DAQmx text gives the message:

- `Value Must Be Greater Than` and `Less Than`, or `Minimum Value` and `Maximum Value`,
  give "Must be between A and B". One limit gives "Must be greater than A" or "Must be
  less than B".
- `Possible Values` gives "Must be one of A, B", with each DAQmx value as its config
  value: `DAQmx_Val_RSE` reads `RSE`, and `DAQmx_Val_BuiltIn` reads `builtin`.
- Other errors use the first sentence of the DAQmx text.

An error with no property in the table stays a plain error, and the description holds
the DAQmx text.

### 3.3 Finding the channel

An error while the Driver adds a channel belongs to that channel. An error at Verify
often names only the device. When a channel property fails Verify and the text has no
`Channel Name:` line, the Driver verifies each channel alone in a scratch task. The
error goes on the first channel that fails on the same property. When no channel fails
alone, the error stays as DAQmx gave it. When a scratch task fails to create or clear,
the error stays as DAQmx gave it, with the scratch task error added. This runs only
after a failure, so a good start costs one Verify.

### 3.4 Sample rate read back

After Verify, a hardware-timed read task reads back `DAQmx_SampClk_Rate`. A device makes
its sample clock by dividing a timebase by a whole number, so many rates are not exact.
The tolerance is one step of that division, rate² / `DAQmx_SampClk_Timebase_Rate`, but
at most 0.1 % of the rate. If the read back differs from the configured rate by more,
the start fails with a `sample_rate` field error that gives the rate the device would
use. This check replaces the Driver minimum rate check
(`driver/ni/read_task.h:196-225`). Like that check, it never blocks a start when DAQmx
cannot report a value: when the rate read back fails, the Driver logs a warning and
skips the check, and when the timebase read fails, the tolerance is 0.1 % of the rate
alone.

| Device       | Timebase   | Configured | Read back       | Result |
| ------------ | ---------- | ---------- | --------------- | ------ |
| PXIe-4303    | 16.384 MHz | 1000 Hz    | 1000.0000003 Hz | Passes |
| NI 9229      | 12.8 MHz   | 1000 Hz    | 1612.9 Hz       | Fails  |
| X Series DAQ | 100 MHz    | 30000 Hz   | 30003.0003 Hz   | Passes |
| X Series DAQ | 100 MHz    | 1004000 Hz | 1010101.01 Hz   | Fails  |

The first two rows are from simulated devices on the test station. The X Series rows are
100 MHz divided by 3333 and by 99. A tolerance of 0.01 % fails the 30 kHz device, though
30003.0003 Hz is the nearest rate it can make. One step with no cap passes the 1 MHz
device at 0.6 % off. The skew correction of the sample clock, on by default, steers the
timestamps back to the system clock. With it off, they drift by at most 3.6 s an hour.

### 3.5 Console

The task form wrapper (`console/src/platform/task/Form.tsx`) reads
`status.details.data.errors` from each new status. It changes each path to a form path
(a `config.` prefix, camel case, and the entry key in place of an array index) and calls
`form.setStatus`. Lyra clears such a status when the field value changes
(`lyra/src/form/state.ts:260-267`). Each new status replaces all Driver field errors,
and a start clears them first, so an old error never blocks the next start. The code is
generic. The task types with their own status schema accept the shape through
`Task.fieldErrorsZ`, and the others accept any status data, so any integration that
sends field errors gets them on its form. An input that hides its help text, such as the
NI minimum and maximum, shows its error with a red border and a tooltip.

The Driver names a list item by its index in the config that it started. The form maps
that index against its values when the status arrives. An edit to the list in between
can put an error on the wrong item. The trade is real, but small: the next start clears
the error, and the status description names the config path. A fix needs the Driver to
send entry keys, which no integration sends.

### 3.6 `Bounds.Select`

A new Lyra component picks one item from a list of `x` `closedBounds.ClosedBounds`. It
knows nothing about NI or Synnax. The NI minimum and maximum fields show it when the
device reports ranges for the channel, that is, when the list is not empty:

- AI voltage with no custom scale: `ai_voltage_ranges`.
- AI current with no custom scale and no external shunt: `ai_current_ranges`.
- AO voltage and current with no custom scale: `ao_voltage_ranges` and
  `ao_current_ranges`.

A pick sets the minimum and maximum. The two numbers stay free, because DAQmx accepts
any minimum and maximum inside a range, and the Console range check still applies. The
`hardware` of the typed NI device already holds the ranges, so there is no schema change
and no new probe.

## 4 What this RFC does not cover

- Checks on a draft while the user edits. Verify runs only at Start.
- New checks for other integrations. They get the wire shape and the Console code only.
- Bugs found in the research: table bridge types have no table inputs, three counter
  terminals have no inputs, and the Driver drops an out-of-range analog write with only
  a log. Each gets its own pull request.

## 5 Implementation phases

| Phase | Scope                                          | Touches                          | Depends on |
| ----- | ---------------------------------------------- | -------------------------------- | ---------- |
| 1     | Show Driver field errors on task forms         | `console/src/platform/task`      | -          |
| 2     | Send validation field errors in task statuses  | `driver/common`                  | 1          |
| 3     | Send DAQmx Verify errors as field errors       | `driver/ni`                      | 2          |
| 4     | Fail an NI start on a coerced sample rate      | `driver/ni`                      | 3          |
| 5     | Pick NI minimum and maximum from device ranges | `lyra`, `console/src/feature/ni` | -          |

## 6 Resolved decisions

1. **Verify runs only at Start**: A check command for drafts needs a rule for which
   Driver gets a task that is not deployed. RFC 0056 has no such rule, and no prior art
   checks values before a run. A check command can come later on the same Driver code.
2. **No probe trials**: Trials would make lists exact: built-in CJC, internal
   excitation, and ranges per terminal configuration. They add a test task for each
   device and each configuration, and Verify catches the same errors at Start. The trade
   is real: on the USB-6008, the ±20 V range works only in differential, and the select
   shows it for every configuration.
3. **A coerced rate fails the start**: The other choice was to run at the read-back
   rate. That changes the timestamp code and leaves the config with a rate that the
   device does not use.
4. **The Console keeps its exact checks**: The NI checks in the Console show an error
   while the user edits, with no wait for a Start. The hardware data shows that the
   minimum rate, the single-channel maximum rate, and the outer range bounds are exact:
   the PXIe-4303 reports a 51.2 kHz single-channel maximum, and Verify rejects a rate
   above 51.2 kHz. The multi-channel rate is wrong on the NI 9211, so that check only
   warns, and a warning never blocks a deploy (`console/src/platform/task/check.ts`).
   The other choice was to remove every Console check and let Verify find each bad value
   at Start. The trade is real: the Console holds a copy of some DAQmx limits, and a new
   device can show one of them is wrong. Verify and the read back stay the final check.
5. **Per-channel Verify only after a failure**: A Verify after each channel names the
   channel at once, but every good start then pays one Verify for each channel.
6. **`Bounds`, not `Range`**: A range is a Synnax domain object. The component is named
   for its value type, as `Notation.Select` and `Direction.Select` are.
