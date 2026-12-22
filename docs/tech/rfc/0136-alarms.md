# 136 Alarms

- **Author**: Nico Alba
- **Date**: 2026-12-21
- **Related**: [RFC 0092 - Status notifications](0092-status-notifications.md)

## 0 Summary

An alarm is one record that compares the value of one channel with as many as four
limits: low low, low, high, and high high. Each limit has a value, a severity, and a
message. The alarm owns one status, and the status holds its state. The Core evaluates
the alarm, and a user acknowledges, resets, and snoozes it.

RFC 0092 §6 left the operator alarm lifecycle to a design of its own. This RFC is that
design. It defines the stored record, the state, and what each event does to the state.

## 1 Vocabulary

- **Limit**: A constant that the alarm compares the value of its channel with. The value
  is past a high limit at or above it, and past a low limit at or below it.
- **Severity**: The rank of a limit, which is `info`, `warning`, or `critical`.
- **Active**: The value is past one or more limits, and the alarm is on.
- **Raise**: The alarm goes into the list, or goes to a higher severity.
- **Clear**: The value goes back inside all limits. A user cannot clear an alarm.
- **In the list**: The alarm raised, and no user reset it since.
- **Acknowledge**: A user records that they saw the alarm.
- **Reset**: A user takes an acknowledged alarm off the list.
- **Snooze**: A user hides an alarm that is in the list for a set time.
- **Save**: A user creates an alarm or edits its record.
- **Peak**: The value that went the farthest past the limit of the raise.
- **On** and **off**: The precondition of the alarm is true or false. An alarm is also
  on when its precondition is empty or disabled, and off when it does not compile.

## 2 Principles

1. **One record and one status**: The list shows alarms. It does not make a new one each
   time a value goes past a limit.
2. **One writer for each field**: A user writes the record. The Core writes the status,
   and it refuses a write to that status from a client or an Arc program.
3. **A command is not config**: Acknowledge, reset, and snooze change the status and
   never the record.
4. **Nothing leaves the list by itself**: Only a reset or a delete takes an alarm off
   the list.

## 3 Anatomy

### 3.0 The alarm record

```oracle
Severity enum {
    info     = "info"
    warning  = "warning"
    critical = "critical"
}

Limit struct {
    value    float64
    severity Severity
    message  string       // The message of the status after a raise.
    disabled bool = false // Stays stored, and the alarm does not test it.
}

Alarm struct {
    key                   Key = create
    name                  string
    channel               channel.Key
    low_low               Limit?
    low                   Limit?
    high                  Limit?
    high_high             Limit?
    precondition          string = ""  // An Arc expression.
    precondition_disabled bool = false // Stays stored, and the alarm is always on.
    status                Status?      // Joined on retrieve.
}
```

![One alarm in the edit page of the prototype](img/0136-alarms/edit-alarm.png)

The screenshot shows the parts of one alarm in a prototype, not the final design.

The precondition is an Arc expression with `return` that gives true or false. It is
false while a channel that it reads has no data.

### 3.1 Validation

The Core refuses a save from any client that breaks a rule, until the user corrects it.
The error names the field and the cause.

- The name is not empty.
- The channel exists and has a numeric data type.
- The value of each limit is a finite number.
- An enabled limit has a message.
- The enabled limits are in order. `low_low` is below `low`, `low` is below `high`, and
  `high` is below `high_high`.
- While both limits of one side are enabled, the outer limit has a higher severity than
  the inner limit. The Core refuses a `high_high` limit of `warning` above a `high`
  limit of `critical`, because a value that goes past one and then the other would give
  no new raise.
- A precondition that is not empty or disabled compiles and gives true or false. One
  that is always true or always false, such as `return true`, is a compile error.

### 3.2 The status

A status already has toasts, so an alarm needs no notification path of its own. The name
of the status is the name of the alarm.

```oracle
Acknowledgment struct {
    user user.Key
    time telem.TimeStamp
}

Raise struct {
    channel       channel.Key
    limit         LimitName      // low_low, low, high, or high_high.
    limit_value   float64
    severity      Severity
    message       string
    time          telem.TimeStamp
    active        bool = false
    peak          float64
    acknowledged  Acknowledgment?
    snoozed_until telem.TimeStamp?
}

StatusDetails struct {
    raise              Raise?       // Absent when the alarm is not in the list.
    off                bool = false // The precondition is false or does not compile.
    precondition_error string = ""  // Why the precondition does not compile.
}
```

| The alarm                     | Variant                                                                |
| ----------------------------- | ---------------------------------------------------------------------- |
| In the list, not acknowledged | `error` for `critical`, `warning` for `warning`, and `info` for `info` |
| In the list, acknowledged     | `success`                                                              |
| Not in the list               | From the last event (§4)                                               |

A raise to a higher severity toasts again, acknowledged or not. The variant of an
acknowledged alarm does not show its severity, so the list reads it from the details.

### 3.3 Privileges

An Owner, an Engineer, and an Operator can create, edit, delete, acknowledge, snooze,
and reset alarms. An Operator can edit them because an Operator runs the machinery and
sets its bounds. A Viewer can only see alarms.

### 3.4 Where an alarm runs

The Core runs each alarm, not the Console, so one state serves each client. It evaluates
each sample of the channel in order, so a value that is past a limit for only one sample
still raises the alarm. The time of a raise or a clear is the time of its sample.

## 4 Lifecycle

Each table gives the status after an event. Nothing else changes the state, so a Core
restart or a channel that sends no samples changes nothing.

### 4.0 Value events

| Event                                                                                                | The details after                                                                           | Variant                            | Message                      |
| ---------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------- | ---------------------------------- | ---------------------------- |
| A value past a limit, alarm not in the list                                                          | Raised with a copy of the channel and the limit. Active and not acknowledged.               | From the severity of the limit     | The message of the limit     |
| A value past a limit of a higher severity, on either side                                            | Raised again with the new limit. The acknowledgment, the peak, and the snooze go.           | From the severity of the new limit | The message of the new limit |
| A value past a limit of the same or lower severity, on either side, alarm active                     | No change, except that the peak follows the value on the side of the limit of the raise.    | No change                          | No change                    |
| A value inside all limits, alarm active                                                              | Not active. All else stays, the acknowledgment included.                                    | No change                          | No change                    |
| A value past a limit of the same or lower severity, on either side, alarm in the list and not active | Active again, with the time of its raise and its acknowledgment. The peak follows as above. | No change                          | No change                    |

- A higher severity ends both the acknowledgment and the snooze of a smaller problem.
- When a value is past both limits of a side, the raise is from the outer limit.
- A `NaN` sample changes nothing.
- A clear has no delay and no deadband, because the alarm stays in the list until a
  reset. The trade is real: a value that goes in and out of a limit changes the status
  at each crossing.

### 4.1 Commands

Each command is for one alarm, so a user cannot acknowledge many alarms and read none of
them. Only a snooze has a payload, which is a duration.

| Command               | The Core refuses it when                          | The details after                                  | Variant                        | Message                                                                  |
| --------------------- | ------------------------------------------------- | -------------------------------------------------- | ------------------------------ | ------------------------------------------------------------------------ |
| Acknowledge           | The alarm is not in the list, or is acknowledged. | Acknowledged, with the user and the time.          | `success`                      | "Acknowledged alarm", with the message of the raise in the `description` |
| Remove acknowledgment | The alarm is not acknowledged.                    | Not acknowledged.                                  | From the severity of the raise | The message of the raise                                                 |
| Reset                 | The alarm is not acknowledged.                    | Not in the list. The raise and its snooze go.      | `success`                      | "Reset alarm"                                                            |
| Snooze                | The alarm is not in the list.                     | `snoozed_until` is the time now plus the duration. | No change                      | No change                                                                |
| End snooze            | The alarm is not snoozed.                         | `snoozed_until` is empty.                          | No change                      | No change                                                                |

- A reset while the value is past a limit is permitted, and the next sample raises the
  alarm again. OPC UA and Rockwell refuse such a reset.
- A snoozed alarm is hidden and does not toast. A clear does not end the snooze. When
  its time ends, an alarm that is active and not acknowledged toasts again.

### 4.2 Precondition changes

| Event                                              | The details after                                           | Variant                          | Message                                                  |
| -------------------------------------------------- | ----------------------------------------------------------- | -------------------------------- | -------------------------------------------------------- |
| The precondition goes false, alarm not in the list | Off. The Core stops the evaluation of the limits.           | `disabled`                       | "Alarm off"                                              |
| The precondition goes true, alarm not in the list  | On. The Core evaluates the limits from the next sample.     | `info`                           | "Alarm on"                                               |
| The precondition goes false, alarm in the list     | Off and not active. The raise stays until a reset.          | No change                        | No change                                                |
| The precondition goes true, alarm in the list      | On. The Core evaluates the limits from the next sample.     | No change                        | No change                                                |
| The precondition stops compiling                   | Off and not active, with the cause in `precondition_error`. | `error`. In the list, no change. | "Precondition does not compile". In the list, no change. |

A save that disables a false precondition turns the alarm on, and §4.3 gives its status.
A channel rename can stop a precondition from compiling. The alarm is then off and shows
the error until the precondition is fixed or disabled.

### 4.3 Saves and deletes

| Event                       | The details after                                     | Variant   | Message       |
| --------------------------- | ----------------------------------------------------- | --------- | ------------- |
| Save, alarm not in the list | No change.                                            | `info`    | "Saved alarm" |
| Save, alarm in the list     | No change.                                            | No change | No change     |
| Delete of the alarm         | The Core deletes the status in the same write.        | None      | None          |
| Delete of the channel       | The Core refuses it while an alarm reads the channel. | No change | No change     |

- A save never changes a raise, because the raise is a copy. After a user changes a
  `critical` limit to `info`, the alarm stays `critical` until a reset.
- The record is not locked while the alarm is in the list. A reset of an active alarm
  raises it again at once, so a lock would stop a user from correcting a wrong limit.

## 5 Limit names and severity

A limit name says which limit the value is past, and a severity says the rank of that
limit. Neither says the response. ISA-18.2 says that a condition that needs no response
is not an alarm, but here the procedures of the user decide that. The trade is real:
`info` limits can fill the list.

A severity that comes from the position of the limit is rejected, because it then says
only which limit the value is past. Two severities have the same fault, because the only
sensible setting is `warning` on the inner limits and `critical` on the outer limits.
With three, one user can use only `warning` and `critical`, and another can set a high
high limit with no high limit to `info`. A fourth adds only one more option to choose
from.

No limit is enabled by default. The ORNL accelerator guideline says "In most cases, HIGH
& HIHI only double the alarm traffic".

## 6 What this RFC does not cover

- **The alarm history**: SY-3066 keeps a log of status changes, and that log is the
  alarm history. A Viewer does not see it.
- **Limit values that follow a channel**: SY-8190 adds a limit that reads its value from
  a channel.
- **Alarms in Arc**: An alarm as an Arc text that calls `critical`, `warning`, and
  `info` is rejected, because two calls of one severity have no clear row in the list.
  The trade is real: an alarm on a computed condition needs a calculation first.
- **Notification rules**: SY-5024 routes alerts to destinations by rule.
- **The Console pages**: The look of the list and the edit page has its own design.

## 7 Sources

**Standards and guidelines:**

- [OPC UA Part 9, 5.8.18, four optional limits, each with a severity](https://reference.opcfoundation.org/Core/Part9/v105/docs/5.8.18)
- [OPC UA Part 9, 4.8, the active state and the latched alarm](https://reference.opcfoundation.org/Core/Part9/v105/docs/4.8)
- [OPC UA Part 9, 5.8.2, the off delay against chatter](https://reference.opcfoundation.org/Core/Part9/v105/docs/5.8.2)
- [OPC UA Part 9, 5.8.17, timed shelving](https://reference.opcfoundation.org/Core/Part9/v105/docs/5.8.17.1)
- [IEC 62682:2022 preview, the four limit names](https://www.vde-verlag.de/iec-normen/preview-pdf/info_iec62682%7Bed2.0.CMV%7Den.pdf)
- [Siemens (2021), the ISA-18.2 definition of an alarm](https://assets.new.siemens.com/siemens/assets/api/uuid:234f1026-298f-49dc-8961-0c5223c38588/white-paper-alarm-management-2021-final.pdf)
- [Kasemir, ORNL (2022), the case against four limits on each value](https://controlssoftware.sns.ornl.gov/training/2022_USPAS/Presentations/20a%20Alarm%20Guidelines.pdf)
- [White and Kasemir (2009), "Alarms philosophy"](https://accelconf.web.cern.ch/icalepcs2009/papers/tup022.pdf)
- [Kasemir (2009), "The best ever alarm system toolkit"](https://accelconf.web.cern.ch/icalepcs2009/papers/tua001.pdf)
- [YA-711 (2001), principles for alarm system design](https://web.archive.org/web/20240815180433/https://www.sintef.no/globalassets/project/hfc/documents/ya-711-principles-for-alarm-systems-design.pdf)
- [HSE CRR 166 (1998), the survey research behind EEMUA 191](https://www.hse.gov.uk/humanfactors/topics/alarm-management.htm)
- [NUREG-0700 Rev. 3 (2020), nuclear alarm displays](https://www.nrc.gov/reading-rm/doc-collections/nuregs/staff/sr0700/r3/index)
- [FAA AC 25.1322-1 (2010), flight deck alerts](https://www.faa.gov/documentLibrary/media/Advisory_Circular/AC_25.1322-1.pdf)

**Products:**

- [Rockwell Logix, the reset of a latched alarm](https://www.rockwellautomation.com/en-us/docs/studio-5000-logix-designer/38-01/contents-ditamap/instruction-set/alarm-instructions/digital-alarm---almd.html)
- [GE iFIX, a priority for each limit](https://gevernova.com/software/documentation/ifix/version65/database-manager/dbmanalarm_priority_for_the_analog_al.htm)
- [Ignition, an alarm table with acknowledge and shelve](https://docs.inductiveautomation.com/docs/8.3/appendix/components/perspective-components/perspective-display-palette/perspective-alarm-status-table)
- [SLAC alarm manager, active above acknowledged](https://slaclab.github.io/slac-alarm-manager/alarm_manager)
- [ThingsBoard, a status with active and acknowledged](https://thingsboard.io/docs/user-guide/alarms/)
- [Zabbix, a table with severity, status, and duration](https://www.zabbix.com/documentation/current/en/manual/web_interface/frontend_sections/monitoring/problems)
- [OpenC3 COSMOS, yellow and red limits on telemetry](https://docs.openc3.com/docs/tools/limits-monitor)
- [Prometheus, alert only when there is something to do](https://prometheus.io/docs/practices/alerting/)
