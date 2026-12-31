const factors: Record<string, number> = { "": 1, m: 1e-3, k: 1e3, M: 1e6, G: 1e9, T: 1e12, Ki: 2 ** 10, Mi: 2 ** 20, Gi: 2 ** 30, Ti: 2 ** 40 };
const GIB = 2 ** 30;

/** Reads an amount as Kubernetes writes it, such as 500m or 1536Mi. What is no amount is NaN. */
export function amount(text = "0"): number {
  const [, number, unit = ""] = /^(\d+(?:\.\d+)?)([a-zA-Z]*)$/.exec(text) ?? [];
  return Number(number) * (factors[unit] ?? NaN);
}

export const gib = (text?: string) => amount(text) / GIB;

const shown = (value: number) => value.toLocaleString("en", { maximumFractionDigits: 2 });

export const bytes = (value: number) => (Math.abs(value) >= 1024 * GIB ? `${shown(value / GIB / 1024)} TiB` : `${shown(value / GIB)} GiB`);
export const cpus = (value: number) => `${shown(value)} CPU`;
