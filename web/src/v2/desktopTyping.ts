/**
 * The macOS web view corrects words while typing and shows a bubble for it. The next click only closes
 * that bubble, so a button needs two clicks, and names such as "abc" turn into "Abc". Inputs take these
 * attributes from the document root unless they set their own.
 */
export function disableTypingCorrection(root: HTMLElement = document.documentElement): void {
  for (const [name, value] of [["spellcheck", "false"], ["writingsuggestions", "false"], ["autocorrect", "off"], ["autocapitalize", "off"]]) root.setAttribute(name, value);
}
