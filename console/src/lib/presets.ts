import type { PresetSize } from "../api/client";
import { amount } from "./quantity";

const MIB = 2 ** 20;

/** Postgres settings for an amount of memory, in the proportions of the sizes that Isotope comes with. */
export function suggested(memory: string): PresetSize["postgres"] {
  const mib = amount(memory) / MIB;
  if (!(mib >= 16)) return { sharedBuffers: "", effectiveCacheSize: "", workMem: "", maintenanceWorkMem: "", maxConnections: 0 };
  const share = (part: number, least: number, most = Infinity) => `${Math.round(Math.min(most, Math.max(least, mib * part)))}Mi`;
  return {
    sharedBuffers: share(1 / 4, 1),
    effectiveCacheSize: share(3 / 4, 1),
    workMem: share(1 / 512, 4, 64),
    maintenanceWorkMem: share(1 / 16, 16, 2048),
    maxConnections: Math.round(Math.min(500, Math.max(50, (100 * mib) / 1024))),
  };
}
