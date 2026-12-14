import { describe, expect, it } from "vitest";

import { deviceToOpen, signInOpen } from "./GitHub";

describe("GitHub sign-in: the page the window opens", () => {
  const waiting = { state: "authorizing" as const, user_code: "AB12-CD34", verification_uri: "https://github.com/login/device" };
  it("opens GitHub's page once the code is here, in the app's window", () => {
    expect(deviceToOpen(waiting, "", true)).toBe("https://github.com/login/device");
    // pinned: never a page the host names
    expect(deviceToOpen({ ...waiting, verification_uri: "https://example.com/phish" } as typeof waiting, "", true)).toBe("https://github.com/login/device");
  });
  it("waits for the code, and opens a code's page only once", () => {
    expect(deviceToOpen({ ...waiting, user_code: "" }, "", true)).toBeUndefined();
    expect(deviceToOpen(waiting, "AB12-CD34", true)).toBeUndefined();
    expect(deviceToOpen({ ...waiting, user_code: "EF56-GH78" }, "AB12-CD34", true)).toBe("https://github.com/login/device"); // a new sign-in
  });
  it("leaves a browser or phone window to show the link instead", () => {
    expect(deviceToOpen(waiting, "", false)).toBeUndefined();
  });
  it("opens nothing when no sign-in waits", () => {
    expect(deviceToOpen(null, "", true)).toBeUndefined();
    expect(deviceToOpen({ ...waiting, state: "signed_in" }, "", true)).toBeUndefined();
  });
  it("opens again for the owner's own click on Sign in while a code waits, not for a poll", () => {
    const first = signInOpen(waiting, "", true, false);
    expect(first).toEqual({ url: "https://github.com/login/device", opened: "AB12-CD34" });
    expect(signInOpen(waiting, first.opened, true, false)).toEqual({ url: undefined, opened: "AB12-CD34" }); // the next poll
    expect(signInOpen(waiting, first.opened, true, true)).toEqual({ url: "https://github.com/login/device", opened: "AB12-CD34" }); // Sign in again
    expect(signInOpen({ state: "authorizing", user_code: "" }, "", true, true)).toEqual({ url: undefined, opened: "" }); // no code yet: it opens when the code comes
    expect(signInOpen(waiting, "", false, true).url).toBeUndefined(); // a browser window shows the link instead
  });
});
