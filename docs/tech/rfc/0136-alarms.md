# 136 Alarms

- **Author**: Nico Alba
- **Date**: 2026-12-21
- **Related**: [RFC 0092 - Status notifications](0092-status-notifications.md)

## 0 Summary

An alarm is one record that compares the value of one channel with as many as four
limits: low low, low, high, and high high. Each limit has a value, a severity, and a
message. The alarm owns one status, and the status holds its state. The Core evaluates
the alarm, and a user acknowledges, resets, and snoozes it.

RFC 0092 §6 left the operator alarm lifecycle to a design of its own. This RFC defines
the parts of an alarm for that design. The result of each event comes with the code that
builds it.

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
- **Peak**: The value that went the farthest past the limit of the raise.
- **On** and **off**: An alarm is on while its precondition is empty, disabled, or true.
  Otherwise it is off.

## 2 Principles

1. **One record and one status**: The list shows alarms. It does not make a new one each
   time a value goes past a limit.
2. **One writer for each part**: A user writes the record, and only the Core writes the
   status.
3. **A command is not config**: Acknowledge, reset, and snooze change the status and
   never the record.
4. **Nothing leaves the list by itself**: Only a reset or a delete takes an alarm off
   the list.
5. **Only a higher severity raises again**: It ends the acknowledgment and the snooze. A
   value that swings between high and low cannot spam the list. If each side needs its
   own attention, use two alarms.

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
    channel               channel.Key  // Cannot be deleted while an alarm uses it.
    low_low               Limit?
    low                   Limit?
    high                  Limit?
    high_high             Limit?
    precondition          string = ""  // An Arc expression.
    precondition_disabled bool = false // Stays stored, and the alarm is always on.
    status                Status?      // Joined on retrieve. Deleted with the alarm.
}
```

![One alarm in the edit page of the prototype](img/0136-alarms/edit-alarm.png)

The screenshot shows the parts of one alarm in a prototype, not the final design.

The precondition is an Arc expression with `return` that gives true or false. A user
cannot save an alarm with a precondition that does not compile. If a saved one stops
compiling, the alarm shows the error.

The enabled limits are in order, from `low_low` up to `high_high`. While both limits of
one side are enabled, the outer limit has a higher severity than the inner limit,
because it would give no new raise otherwise.

### 3.1 The state

The details of the status hold the state. A raise is a copy, so an edit of the alarm
does not change it.

```oracle
Acknowledgment struct {
    user user.Key
    time telem.TimeStamp
}

Raise struct {
    channel       channel.Key    // Stays when the channel is deleted.
    limit         LimitName      // low_low, low, high, or high_high.
    limit_value   float64
    severity      Severity
    message       string
    time          telem.TimeStamp
    active        bool = false   // Past any limit, on either side.
    peak          float64        // Debounced, not written on each sample.
    acknowledged  Acknowledgment?
    snoozed_until telem.TimeStamp?
}

StatusDetails struct {
    raise Raise?       // Absent when the alarm is not in the list.
    off   bool = false
}
```

## 4 Limit names and severity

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

## 5 What this RFC does not cover

- **Behavior**: Commands, toasts, privileges, timing, and restarts come with the code.
- **The alarm history**: SY-3066 keeps a log of status changes, and that log is the
  alarm history.
- **Limit values that follow a channel**: SY-8190 adds a limit that reads its value from
  a channel.
- **Alarms in Arc**: An alarm as an Arc text that calls `critical`, `warning`, and
  `info` is rejected, because two calls of one severity have no clear row in the list.
  The trade is real: an alarm on a computed condition needs a calculation first.
- **Notification rules**: SY-5024 routes alerts to destinations by rule.
- **The Console pages**: The look of the list and the edit page has its own design.

## 6 Sources

**Standards and guidelines:**

- [OPC UA Part 9, 5.8.18, four optional limits, each with a severity](https://reference.opcfoundation.org/Core/Part9/v105/docs/5.8.18)
- [OPC UA Part 9, 4.8, the active state and the latched alarm](https://reference.opcfoundation.org/Core/Part9/v105/docs/4.8)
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

- [GE iFIX, a priority for each limit](https://gevernova.com/software/documentation/ifix/version65/database-manager/dbmanalarm_priority_for_the_analog_al.htm)
- [Ignition, an alarm table with acknowledge and shelve](https://docs.inductiveautomation.com/docs/8.3/appendix/components/perspective-components/perspective-display-palette/perspective-alarm-status-table)
- [SLAC alarm manager, active above acknowledged](https://slaclab.github.io/slac-alarm-manager/alarm_manager)
- [ThingsBoard, a status with active and acknowledged](https://thingsboard.io/docs/user-guide/alarms/)
- [Zabbix, a table with severity, status, and duration](https://www.zabbix.com/documentation/current/en/manual/web_interface/frontend_sections/monitoring/problems)
- [OpenC3 COSMOS, yellow and red limits on telemetry](https://docs.openc3.com/docs/tools/limits-monitor)
- [Prometheus, alert only when there is something to do](https://prometheus.io/docs/practices/alerting/)
