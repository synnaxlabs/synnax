---
section: minor
---

- Text in schematics, line plots, and logs takes a **text style**: a size, a weight, and
  an optional color with a name. Give the same style to the readouts of each schematic,
  then edit it once in the Library, and every place changes. You can also set a size
  from 8 to 120 pixels, a weight, and a color for one item alone.
- The Library has a new **Text styles** page. Synnax comes with **Title**, **Heading**,
  **Readout**, **Label**, and **Note**. You can change each one, restore it, and make
  your own. A Python or TypeScript script can make text styles too, with
  `client.text_styles` and `client.textStyles`.
- Your schematics, line plots, and logs keep the size and weight of their text. The
  names of lines in a schematic now draw at a normal weight in place of bold.
