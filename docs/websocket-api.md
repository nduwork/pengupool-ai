# The owner WebSocket API

An agent client that drives PenguPool (lists sessions, reads a screen, types into one) uses the
same WebSocket the PenguPool app uses. It takes **the owner's token**, which is full control of
this PenguPool, so keep it on machines you own. On the PenguPool machine,
`"/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool" web` ([command line](cli.md))
prints the app URL, and the token is the part after `#token=`.

This API answers only on the PenguPool machine itself (or through an SSH port forward to it).
Through Tailscale Serve, only `/api/healthz` answers; everything else is `404`.

Connect to `ws://127.0.0.1:7787/ws?token=<owner token>` on the PenguPool machine. Every WebSocket message is one binary frame: a 17-byte big-endian header, then the
payload.

| Bytes | Field | Meaning |
| --- | --- | --- |
| 0 | type | 1 control (JSON), 2 output, 3 input, 4 ack, 5 snapshot |
| 1–4 | channel | 0 for control; the attach channel for terminal data |
| 5–12 | seq | your own counter on control and input; a byte offset on output and ack |
| 13–16 | length | payload length |

Control messages are JSON objects with an `id` you pick and a `type`. The first one must be
`hello`:

```json
{"id":"1","type":"hello","v":1,"client":{"kind":"cli","name":"my-agent"}}
```

Then:

- `{"id":"2","type":"session.list"}` returns `sessions`, each with `id`, `name`, `state`, `status`
  (`working`, `waiting`, `approval`, `idle`), `question` (what the agent asks in its terminal now,
  if anything), `team_id` and more.
- `{"id":"3","type":"state.subscribe"}` sends a `state.snapshot` (sessions plus teams), then a
  `state.delta` whenever something changes.
- **App requests** go as `{"id":"4","type":"<request>","params":{…}}` and are answered with the same
  `type` and a `result`, or with `{"type":"error","code":…,"message":…}`. For example:
  `settings.get` and `settings.save` (`{"tailscale":"https://mac.tail1234.ts.net"}`).
- **Read a session's screen.** Send `{"id":"5","type":"session.attach","session_id":"01a1…","channel":1}`.
  You get `session.attached`, then `snapshot.begin`, one or more snapshot frames (type 5, channel 1)
  that redraw the current screen as terminal bytes, and `snapshot.end`. After that, output frames
  (type 2) stream what the session prints. To keep the stream flowing, send an ack frame now and
  then: type 4, the same channel, `seq` set to the offset you have read up to (the last output
  frame's `seq` plus its length), and an empty payload. Without acks the session pauses your
  stream once you fall behind. `{"type":"session.detach","session_id":"01a1…"}` stops it.
- **Type into a session** while attached: send input frames (type 3, the attach channel) whose
  payload is the bytes to type. **Send the text and the Enter (`\r`) as two frames with a short
  pause between them.** An agent's terminal app takes one large chunk as a paste, and a carriage
  return inside a paste never submits. Your typing counts as the owner's, as in the app.

A minimal client (Node 22 or later, no packages) that lists the sessions and prints the first
running one's screen:

```js
// node list-and-read.mjs http://127.0.0.1:7787 <owner token>
const [base, token] = process.argv.slice(2);
const ws = new WebSocket(base.replace(/^http/, "ws") + "/ws?token=" + token);
ws.binaryType = "arraybuffer";
let seq = 0n;
function send(type, payload, channel = 0) {
  const f = new Uint8Array(17 + payload.length), v = new DataView(f.buffer);
  v.setUint8(0, type); v.setUint32(1, channel); v.setBigUint64(5, seq++); v.setUint32(13, payload.length);
  f.set(payload, 17);
  ws.send(f);
}
const control = (msg) => send(1, new TextEncoder().encode(JSON.stringify(msg)));
ws.onopen = () => control({ id: "1", type: "hello", v: 1, client: { kind: "cli", name: "list-and-read" } });
ws.onmessage = (e) => {
  const b = new Uint8Array(e.data), payload = b.slice(17);
  if (b[0] === 5) return process.stdout.write(new TextDecoder().decode(payload)); // the screen
  if (b[0] !== 1) return;
  const m = JSON.parse(new TextDecoder().decode(payload));
  if (m.type === "error") { console.error(m.code, m.message); return ws.close(); }
  if (m.type === "hello.ok") control({ id: "2", type: "session.list" });
  if (m.type === "session.list") {
    for (const s of m.sessions ?? []) console.log(s.id, s.state, s.status ?? "", s.name);
    const s = (m.sessions ?? []).find((x) => x.state === "running");
    if (s === undefined) return ws.close();
    control({ id: "3", type: "session.attach", session_id: s.id, channel: 1 });
  }
  if (m.type === "snapshot.end") ws.close();
};
ws.onclose = () => process.exit(0);
```

To type into the attached session, add:

```js
const typeLine = async (text) => {
  send(3, new TextEncoder().encode(text), 1);
  await new Promise((r) => setTimeout(r, 300));
  send(3, new TextEncoder().encode("\r"), 1);
};
```
