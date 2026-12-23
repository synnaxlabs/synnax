---
section: breaking
topic: Channels
---

- TypeScript: `client.channels.create` no longer takes `isIndex` and `index`. A channel
  needs only a name and a data type:
  `client.channels.create({ name: "pressure", dataType: "float32" })`. Do not create a
  time channel. Write the times as `time` and read them with `frame.time("pressure")`. A
  create that still passes one of the two fields fails before it reaches the Core. This
  includes a create from a channel you retrieved, such as
  `create({ ...ch.payload, name: "copy" })` or `create(ch)`: pass the fields you need by
  name. Channels from earlier versions keep working, and `isIndex` and `index` still
  read their values.
- In a schematic, a drop of a timestamp channel no longer adds a symbol, and the tooltip
  of a time channel no longer shows a clock icon.
