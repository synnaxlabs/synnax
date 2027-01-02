---
section: feature
---

### Move a channel to another vendor's device

A sensor moves from a LabJack to an NI card, and its channel goes with it. Select the
channel in the NI task and deploy. The Console shows which task writes it now and what
that task loses, then the LabJack task restarts without it. The name, the saved data,
and every plot and schematic stay as they are. In a script, name the old task in
`take_from`.
