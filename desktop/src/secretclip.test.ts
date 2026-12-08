// node --test src/secretclip.test.ts (npm test)
import assert from "node:assert/strict";
import { test } from "node:test";

import { copySecret } from "./secretclip.ts";

test("a copied token is cleared after 30 s, unless something else was copied since", () => {
  let board = "";
  let cleared = 0;
  const clip = { writeText: (t: string) => (board = t), readText: () => board, clear: () => ((board = ""), cleared++) };
  const due: { fn: () => void; ms: number }[] = [];
  const later = (fn: () => void, ms: number) => due.push({ fn, ms });

  copySecret(clip, "tok-1", undefined, later);
  assert.equal(board, "tok-1");
  assert.equal(due[0].ms, 30_000);
  due[0].fn();
  assert.equal(board, "");
  assert.equal(cleared, 1);

  copySecret(clip, "tok-2", undefined, later);
  board = "something the owner copied";
  due[1].fn();
  assert.equal(board, "something the owner copied");
  assert.equal(cleared, 1);
});
