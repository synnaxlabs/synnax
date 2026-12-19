---
section: minor
---

- The Python client waits 1 second before each retry of a connection that does not open,
  so a script can continue through a short restart of the Core. Before, it used all its
  retries at once. With the default `max_retries` of 3, a wrong host or port that
  refuses the connection now fails after about 3 seconds. Set `max_retries=0` to fail at
  once.
