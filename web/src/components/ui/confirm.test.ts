import { describe, expect, it } from "vitest";

import { ARM_GUARD_MS, confirmCounts } from "./confirm";

describe("confirmCounts: an armed delete acts only on a click of its own", () => {
  const armedAt = 10_000;
  it("ignores the second half of a double-click", () => {
    expect(confirmCounts(2, armedAt, armedAt + 5_000)).toBe(false);
  });
  it("ignores a click right after arming, which landed where the first one did", () => {
    expect(confirmCounts(1, armedAt, armedAt + 120)).toBe(false);
    expect(confirmCounts(1, armedAt, armedAt + ARM_GUARD_MS - 1)).toBe(false);
  });
  it("acts on a separate click after the guard, and on a keyboard press (detail 0)", () => {
    expect(confirmCounts(1, armedAt, armedAt + ARM_GUARD_MS)).toBe(true);
    expect(confirmCounts(0, armedAt, armedAt + 1_000)).toBe(true);
  });
});
