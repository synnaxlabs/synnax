---
section: breaking
topic: Arc
---

- A name and its `(` must touch, such as `greet(text str)` and `twice(2)`. With a space
  between them, the Arc fails to compile. The editor has a quick fix that removes the
  space. The Core removes the space in stored and imported Arcs and in calculated
  channels. It does not change a name after `->` or `=>`, such as
  `1 -> valve (p > 5) => next`. Remove the space there to call `valve`, or put
  `(p > 5) => next` on the next line to start a new item.
