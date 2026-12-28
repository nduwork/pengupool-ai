import { describe, expect, it } from "vitest";

import { baseName, breadcrumbs, errorText, joinPath, parentPath, repoName, validFolderName } from "./paths";

describe("folder paths", () => {
  it("derives a clone folder name from Git URLs", () => {
    expect(repoName("https://github.com/example/project.git/")).toBe("project");
    expect(repoName("git@github.com:example/project.git")).toBe("project");
    expect(repoName("git@github.com:project")).toBe("project");
    expect(repoName("")).toBe("");
  });

  it("joins and separates folders, including at the root", () => {
    expect(joinPath("/", "project")).toBe("/project");
    expect(joinPath("/home/me/", "project")).toBe("/home/me/project");
    expect(parentPath("/project")).toBe("/");
    expect(parentPath("/home/me/project/")).toBe("/home/me");
    expect(baseName("/home/me/project")).toBe("project");
    expect(breadcrumbs("/home/me")).toEqual([
      { name: "/", path: "/" },
      { name: "home", path: "/home" },
      { name: "me", path: "/home/me" },
    ]);
  });

  it("accepts only a single new folder name", () => {
    expect(validFolderName("my project")).toBe(true);
    for (const name of ["", " ", ".", "..", "../other", "a/b"]) expect(validFolderName(name)).toBe(false);
    expect(errorText(new Error("invalid_argument: missing folder"))).toBe("missing folder");
  });
});
