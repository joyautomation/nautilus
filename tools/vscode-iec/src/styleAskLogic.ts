// The pure part of "Ask for another option…" (styleAsk.ts): the request for
// the person's own AI tool. No vscode import.

/** A component name as a mimic writes it: safe in a file glob and a command. */
export const isComponentName = (name: unknown): name is string => typeof name === "string" && /^[A-Za-z][A-Za-z0-9]*$/.test(name);

/** The request: what to add, where, and the rules a style option keeps. */
export function optionPrompt(component: string, files: string[], words: string): string {
  const where = files.length ? ` (${files.join(", ")})` : "";
  return [
    `Add one style option to the nautilus symbol "${component}"${where}, so a project can change: ${words.trim()}.`,
    `List it under "options" in ${component}.component.json (an id, a ui of slider, colour, switch or choice, a plain name, a default) and read it from the component's \`options\` prop.`,
    `The default must draw exactly what the symbol draws now. Keep the ids that are there, and keep to 3 to 8 options.`,
    `Then run \`naut check --render\`: it names an option that changes nothing.`,
  ].join("\n");
}
