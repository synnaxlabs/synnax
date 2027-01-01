---
section: minor
---

- In a task form, the name of a new channel now holds its folder, such as
  `engine.fuel.level`. The field suggests folders as you type, and a new input takes the
  folder of the input you selected. To move many inputs at once, select them and pick
  Move to folder from the context menu.
- A script can now choose the folder of each channel that a task makes: give the path of
  the channel as its name in the task config, such as `engine.fuel.level`. The deploy
  makes the folders that do not exist. A name that ends in a `.`, such as
  `engine.fuel.`, sets only the folder, and the channel gets its default name. Each part
  can be free text: `engine.Pressure (bar)` makes the channel `engine.pressure_bar` with
  the name "Pressure (bar)".
