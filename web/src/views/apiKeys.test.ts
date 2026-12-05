import { describe, expect, it } from "vitest";

import { keyChoice, keyOptions, keyRef, usedByLabel, type APIKey } from "./apiKeys";

describe("decision model key picker", () => {
  it("offers exactly the saved model/ names, never a value", () => {
    const listed = [
      { name: "openai-work", used_by: ["jev"], updated: "2026-12-05T10:00:00Z", value: "sk-must-not-show" },
      { name: "spare", used_by: [], updated: "2026-12-05T10:00:00Z" },
    ] as APIKey[];
    const offered = keyOptions(listed);
    expect(offered).toEqual(["openai-work", "spare"]);
    expect(JSON.stringify(offered)).not.toContain("sk-must-not-show");
    expect(keyOptions(null)).toEqual([]);
  });
  it("reads and writes a key_ref", () => {
    expect(keyChoice("secret:model/openai-work")).toEqual({ mode: "secret", name: "openai-work" });
    expect(keyChoice("env:OPENAI_API_KEY")).toEqual({ mode: "env", variable: "OPENAI_API_KEY" });
    expect(keyChoice("env:")).toEqual({ mode: "env", variable: "" }); // the box is empty, still typable
    expect(keyChoice("keychain:provider-jev")).toEqual({ mode: "none" });
    expect(keyChoice("")).toEqual({ mode: "none" });
    for (const ref of ["secret:model/openai-work", "env:OPENAI_API_KEY", ""]) expect(keyRef(keyChoice(ref))).toBe(ref);
  });
  it("names who uses a key", () => {
    expect(usedByLabel([], {})).toBe("not used");
    expect(usedByLabel(["jev"], { jev: "Online / cloud" })).toBe("used by Online / cloud");
  });
});
