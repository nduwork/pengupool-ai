import { describe, expect, it } from "vitest";

import { tokenFromPaste } from "./token";

describe("tokenFromPaste", () => {
  it("takes a bare token, or the token out of the whole link serve printed", () => {
    expect(tokenFromPaste("  abc123 \n")).toBe("abc123");
    expect(tokenFromPaste("http://127.0.0.1:7787/#token=abc123")).toBe("abc123");
    expect(tokenFromPaste("http://127.0.0.1:7787/?x=1&token=a%2Bb#rest")).toBe("a+b");
    expect(tokenFromPaste("http://127.0.0.1:7787/#token=%E0")).toBe("%E0"); // a broken escape: the host refuses it
    expect(tokenFromPaste("   ")).toBe("");
  });
});
