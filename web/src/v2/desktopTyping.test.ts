import { describe, expect, it } from "vitest";
import { disableTypingCorrection } from "./desktopTyping";

describe("disableTypingCorrection", () => {
  it("turns correction off for every input under the root", () => {
    const root = document.createElement("html");
    disableTypingCorrection(root);
    expect(Object.fromEntries([...root.attributes].map((a) => [a.name, a.value]))).toEqual({ spellcheck: "false", writingsuggestions: "false", autocorrect: "off", autocapitalize: "off" });
  });
});
