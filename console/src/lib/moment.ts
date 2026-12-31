const two = (n: number) => String(n).padStart(2, "0");

/** A time as an input for date and time has it: on the clock of the person who looks. */
export function toInput(when: string): string {
  const d = new Date(when);
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}T${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`;
}

/** The time that such an input has, or nothing when it is not filled in. */
export function fromInput(text: string): string | undefined {
  const d = new Date(text);
  return text && !Number.isNaN(d.getTime()) ? d.toISOString().replace(/\.\d+Z$/, "Z") : undefined;
}

/** What that clock is called. */
export const clock = () => Intl.DateTimeFormat().resolvedOptions().timeZone;

/** How long something took, in words. */
export function lasted(seconds: number): string {
  if (seconds < 90) return `${seconds} ${seconds === 1 ? "second" : "seconds"}`;
  return `${Math.round(seconds / 60)} minutes`;
}
