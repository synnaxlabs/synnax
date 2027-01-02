# Words in the UI

<!-- R-4e17b6 ruled Q1634 Q1343 Q2174 -->

**UI text, and docs about the UI, SHOULD use these words**

- Default:
  - **Add** and **Remove**: an entry in something the user edits, such as a task's
    channels. Remove leaves what the entry refers to in place.
  - **Create** and **Delete**: a resource that exists on its own, such as a range. An
    action says "Create range", never "New range". "New <noun>" is only a name or a
    state: "New topic" for a topic with no name yet, "New channel" for a channel that
    deploying creates, or the default name "New panel".

    Never mix the pairs on one object.

  - The sign that Pluto draws on a symbol for stale, unknown, or faulted data is an
    "indicator", never a "mark".
  - What shows the live data of a channel on a screen as a number, a word, or text MUST
    be called a "readout", never a "value", with or without a box, alone or as part of a
    tank, a scale, a gauge, or a cell. Code, schemas, and stored names say it too.
    "Value" is the data itself: the latest value of a channel, or a fixed value to send.
  - A group of starred items is "Favorites", never "Pinned".
  - Device UI uses the verb "Connect", never "Add".
  - A new version is an "update", never an "upgrade", in the product and the docs.
  - The channel kind is "Data", and the channel is a "data channel", never "Stored".
  - The UI will say "Enum". SY-6981 tracks the change; until it lands, new UI text may
    keep "Enumeration", and the rename never goes into another PR. Code, PR titles,
    prose, Oracle schemas, the resource type, and the Gorp table say "enumeration".
  - Never add an "untested" note, or a "Tested models" section, for hardware support in
    the Console or the docs, unless a silent mismatch is found on real hardware.
  - Say "equipment drawing", not "picture symbol". The parts of a drawing are parts,
    looks, interactions, and handles, never "ports". A "component" is a group of
    schematic items, never a piece of a drawing.
  - What holds other records in a tree is a "folder", never a "group" or a "directory":
    channels, Arcs, devices, tasks, visualizations, and the symbols that a user adds.
    "Delete folder only" keeps what the folder holds, never "Ungroup". "Group" names
    schematic items that move as one, the headings of "Group by", and the built-in sets
    of symbols. Code, schemas, routes, and the clients say "group", but a client names
    its cached records "folders", because a toast shows that name.
  - The panel pill menu item is "Change icon".
  - To users a rack is a Driver, and the UI says "Driver". Code, schemas, routes, and
    the resource type say "rack".
  - A range stage names which times exist: To do has no start (or a planned start
    ahead), In progress has a start and no end, and Completed has both. Never say
    "Ongoing".
  - A time range shows the year of each date that is not in this year: "Dec 30, 2025
    18:00:00 → Jan 2 10:00:00". In a range picker that runs short, the labels fold
    first, then the name is cut, never the time.
  - The plot menu says "Isolate", not "Show only". It never says "this channel", and it
    says "in this range", not the range name.
  - The overview action that completes a range is "Stop", never "Complete".
  - The Arc setting is named "performance".
- Why: each word was a correction. A second word for one concept makes users think there
  are two concepts.
- Deviate when: the founder renames a concept.
- Generalizes to: status text, docs, and release notes. Not to code identifiers and
  stored names, except where an item says so.
- Checked by: the PR review; a search for the banned words.
