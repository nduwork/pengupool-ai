import { describe, expect, it } from "vitest";

import { deviceToOpen } from "./GitHub";

describe("GitHub sign-in: the page the window opens", () => {
  const waiting = { state: "authorizing" as const, user_code: "AB12-CD34", verification_uri: "https://github.com/login/device" };
  it("opens GitHub's page once the code is here, in the app's window", () => {
    expect(deviceToOpen(waiting, "", true)).toBe("https://github.com/login/device");
    expect(deviceToOpen({ ...waiting, verification_uri: "" }, "", true)).toBe("https://github.com/login/device");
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
});
