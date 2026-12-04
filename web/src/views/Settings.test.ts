import { describe, expect, it } from "vitest";

import { shownModel } from "./Settings";

describe("decision model picker", () => {
  it("doesn't pre-select an unsaved default the provider doesn't offer", () => {
    expect(shownModel("tev1:0.8b", ["nimble:latest"], false)).toBe("");
    expect(shownModel("tev1:0.8b", [], false)).toBe("");
  });
  it("shows an offered or saved model, and anything while the list loads", () => {
    expect(shownModel("tev1:0.8b", ["tev1:0.8b"], false)).toBe("tev1:0.8b");
    expect(shownModel("tev1:0.8b", ["nimble:latest"], true)).toBe("tev1:0.8b");
    expect(shownModel("tev1:0.8b", null, false)).toBe("tev1:0.8b");
  });
});
