/** What a person typed as an address, as a range of addresses. One without a size is a single address. */
export function range(text: string): string {
  const typed = text.trim();
  if (!typed || typed.includes("/")) return typed;
  return `${typed}/${typed.includes(":") ? 128 : 32}`;
}

/** A range as people say it: a single address goes without its size. */
export const spoken = (address: string) => address.replace(address.includes(":") ? /\/128$/ : /\/32$/, "");
