// node --test src/secretclip.test.ts (npm test)
import assert from "node:assert/strict";
import { test } from "node:test";

import { secretClip } from "./secretclip.ts";

function fake() {
  const c = { board: "", cleared: 0 };
  const clip = { writeText: (t: string) => void (c.board = t), readText: () => c.board, clear: () => void ((c.board = ""), c.cleared++) };
  const due = new Map<number, { fn: () => void; ms: number }>();
  let n = 0;
  const later = (fn: () => void, ms: number) => (due.set(++n, { fn, ms }), n);
  const cancel = (t: unknown) => void due.delete(t as number);
  return { c, s: secretClip(clip, undefined, later, cancel), due };
}

test("a copied token is cleared after 30 s, unless something else was copied since", () => {
  const { c, s, due } = fake();
  s.copy("tok-1");
  assert.equal(c.board, "tok-1");
  assert.equal([...due.values()][0].ms, 30_000);
  [...due.values()][0].fn();
  assert.equal(c.board, "");
  s.copy("tok-2");
  c.board = "something the owner copied";
  [...due.values()].at(-1)!.fn();
  assert.equal(c.board, "something the owner copied");
  assert.equal(c.cleared, 1);
});

test("a second copy restarts the 30 s, and quitting clears a token still there", () => {
  const { c, s, due } = fake();
  s.copy("tok");
  s.copy("tok");
  assert.equal(due.size, 1); // the first timer is gone: it can't clear the second copy early
  s.quit();
  assert.equal(c.board, "");
  assert.equal(due.size, 0);
});
