import { describe, expect, it } from "vitest";

import { HOST_MACOS, isMacHost } from "./hostOS";

describe("isMacHost", () => {
  it("is true only when the host's hello.ok names macOS", () => {
    expect(isMacHost(["state.subscribe", HOST_MACOS])).toBe(true);
    expect(isMacHost(["state.subscribe"])).toBe(false); // a Linux host
  });

  it("an unknown host (before hello.ok, or the socket refused) offers nothing, and nothing sticks", () => {
    expect(isMacHost(undefined)).toBe(false);
    expect(isMacHost([])).toBe(false);
    // Each call reads the capabilities it is given: the hello.ok that arrives later decides.
    expect(isMacHost([HOST_MACOS])).toBe(true);
  });
});
