---
section: breaking
topic: Kafka
---

- The `tls` property of a cluster is now `secure`, as on an MQTT broker. Python
  `kafka.Properties(tls=True)` drops `tls` with no error, so the cluster connects
  without TLS. If the cluster also sets `ca_certificate`, a connection to it fails with
  "Invalid cluster settings" and "The CA certificate requires TLS." instead. In
  TypeScript, `tls` is a type error. Use `secure`. The update renames `tls` on stored
  clusters.
