import type { Parameter } from "../api/client";

export const types = { boolean: "On or off", integer: "Whole number", real: "Number", enum: "One of a list", duration: "Duration", size: "Amount of memory" };

/** What a parameter takes, in words. */
export function takes({ type, min, max, values }: Parameter) {
  if (type === "enum") return values?.join(" | ");
  if (min && max) return `${types[type]}, ${min} to ${max}`;
  if (min) return `${types[type]}, at least ${min}`;
  if (max) return `${types[type]}, at most ${max}`;
  return types[type];
}
