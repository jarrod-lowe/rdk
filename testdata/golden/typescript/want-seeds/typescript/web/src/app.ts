/** Shows the page in the element. */
export function show(root: Element): void {
  const title = document.createElement("h1");
  title.textContent = "It works";
  root.replaceChildren(title);
}
