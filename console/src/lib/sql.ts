import type { DatabaseSchema } from "../api/client";

/** Postgres counts characters from 1, and an editor counts the units of a JavaScript string from 0. */
export const placeOf = (statement: string, position: number) => [...statement].slice(0, position - 1).join("").length;


/** The tables of a database for completion. Those of the schema public go without its name. */
export const completions = ({ tables }: Pick<DatabaseSchema, "tables">) =>
  Object.fromEntries(tables.map(({ schema, name, columns }) => [schema === "public" ? name : `${schema.replaceAll(".", "\\.")}.${name.replaceAll(".", "\\.")}`, columns.map((c) => c.name)]));

const numbers = new Set(["int2", "int4", "int8", "float4", "float8", "numeric", "money", "oid"]);
/** Whether the values of a type are numbers, which are set to the right. */
export const isNumber = (type?: string) => numbers.has(type ?? "");
