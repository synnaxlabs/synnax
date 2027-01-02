# Distribution layer relay

The relay moves live telemetry through a Core. It takes each frame that the writers of
the Core send, and puts it in the buffer of each streamer that demands one of its
channels.

```
writers ──> Config.Writes ──> Relay.send ──┬──> buffer ──> streamer ──> caller
                                           └──> buffer ──> streamer ──> caller
```

## 1 - Structure

- **The relay** (`relay.go`) has one goroutine, which `Run` starts. For each frame, it
  keeps the series that any streamer demands, and puts the frame in the buffer of each
  streamer that demands one of them. The relay does not read from storage: writers send
  the frames of virtual and stored channels alike on `Config.Writes`.
- **A streamer** (`streamer.go`) is the public interface to the relay. It is a
  confluence segment with one goroutine. It takes requests with the channels to stream,
  and sends responses with the frames from its buffer, filtered to its own channels.
- **A buffer** (`buffer.go`) lies between the two. When it is full, the relay drops the
  frame for that streamer alone, and records the time range of the lost samples when the
  streamer asked for missed markers.
- **Owed clocks** (`owed.go`) are the clocks whose stamps come in a later frame than the
  samples that they time.

## 2 - The two rules

One mutex guards the list of streamers, their channels, and their buffers.

1. **The relay holds the mutex for one whole frame.** So a streamer connects, changes
   its channels, or replaces other streamers between two frames, never inside one. That
   is why an acknowledgement needs no wait: once the change returns, every later frame
   follows it.
2. **Nothing blocks while it holds the mutex.** The relay never waits for a full buffer,
   and a streamer sends to its caller only after it releases the mutex. So a slow
   streamer delays neither the writers nor the other streamers, and the relay cannot
   deadlock. The relay does log under the mutex: one warning for a slow streamer, at the
   first frame that it drops, and no more until the buffer is empty again.

## 3 - Life cycle

- `Open` starts no goroutine. A streamer that starts before `Run` waits for it.
- A streamer connects, sends its open acknowledgement, and then forwards frames until
  its context ends or its caller closes the request inlet. It then disconnects.
- A new streamer can replace others (`StreamerConfig.Replaces`). Each frame goes to them
  or to the new streamer, never to both. The replaced streamers send what their buffers
  hold and end with no error.
- `Run` returns when its context ends. It drops every streamer, and a streamer that
  starts later fails. A `Close` before `Run` does the same.
- A panic drops every streamer. The relay then goes on after `Config.RestartInterval`.
