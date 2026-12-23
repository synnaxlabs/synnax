---
section: minor
---

- The Driver works with an OPC UA server that limits the nodes in one request but does
  not report the limit. When the server refuses a request as too large, the Driver sends
  it again in smaller parts. Before, the device browser showed "The request could not be
  processed because it specified too many operations".
