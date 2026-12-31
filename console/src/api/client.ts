import createClient from "openapi-fetch";
import type { components, paths } from "./schema";

type Schemas = components["schemas"];
export type Me = Schemas["Me"];
export type Project = Schemas["Project"];
export type Database = Schemas["Database"];
export type DatabaseChange = Schemas["DatabaseChange"];
export type NewDatabase = Schemas["NewDatabase"];
export type Preset = Schemas["Preset"];
export type Preview = Schemas["Preview"];
export type Groups = Schemas["Groups"];
export type Quota = Schemas["Quota"];
export type ProjectChange = Schemas["ProjectChange"];
export type NewProject = Schemas["NewProject"];
export type ObjectStore = Schemas["ObjectStore"];
export type NewObjectStore = Schemas["NewObjectStore"];
export type StoreKeys = Schemas["StoreKeys"];
export type Catalog = Schemas["Catalog"];
export type CatalogVersion = Schemas["CatalogVersion"];
export type CatalogExtension = Schemas["CatalogExtension"];
export type PresetSize = Schemas["PresetSize"];
export type Parameter = Schemas["Parameter"];
export type Limits = Schemas["Limits"];
export type Token = Schemas["Token"];
export type NewToken = Schemas["NewToken"];
export type IssuedToken = Schemas["IssuedToken"];
export type AuditEntry = Schemas["AuditEntry"];
export type Usage = Schemas["Usage"];
export type Credential = Schemas["Credential"];
export type NewCredential = Schemas["NewCredential"];
export type PersonalCredential = Schemas["PersonalCredential"];
export type NewPersonalCredential = Schemas["NewPersonalCredential"];
export type Amounts = Schemas["Amounts"];
export type Backup = Schemas["Backup"];
export type DeletedDatabase = Schemas["DeletedDatabase"];
export type Restore = Schemas["Restore"];
export type NewRestore = Schemas["NewRestore"];
export type UpgradeCheck = Schemas["UpgradeCheck"];
export type NewUpgradeCheck = Schemas["NewUpgradeCheck"];
export type SQLResult = Schemas["SQLResult"];
export type DatabaseSchema = Schemas["DatabaseSchema"];
export type Statement = Schemas["Statement"];

/** What the API refused, in its own words, which are written for people. */
export class Refusal extends Error {
  readonly status: number;
  readonly code: string;
  readonly fields: readonly { field: string; message: string }[];
  /** Where in a statement of SQL, in characters from 1. */
  readonly position?: number;

  constructor(status: number, detail?: Partial<Schemas["ErrorDetail"]>) {
    super(detail?.message ?? "Isotope gave no usable answer. It may be starting or being upgraded; your databases are not affected.");
    this.status = status;
    this.code = detail?.code ?? "unavailable";
    this.fields = detail?.fields ?? [];
    this.position = detail?.position;
  }
}

/** Where to sign in, coming back to the page that is open. */
export const signInAddress = (to = window.location.pathname + window.location.search) => `/api/auth/sign-in?to=${encodeURIComponent(to)}`;

/** Leaves the console. Tests put something else in its place. */
export const leave = { to: (address: string) => window.location.assign(address) };

let left = 0;
/** Goes to sign in, once: a page asks for several things, and each of them is refused. */
function signIn() {
  // It is tried again later, in case the browser did not go.
  if (left && Date.now() - left < 5_000) return;
  left = Date.now();
  leave.to(signInAddress());
}

export const api = createClient<paths>({ baseUrl: window.location.origin, fetch: (request) => fetch(request) });

api.use({
  async onResponse({ response }) {
    if (response.ok) return;
    const text = await response.text();
    let detail: Schemas["ErrorDetail"] | undefined;
    try {
      detail = (JSON.parse(text) as Schemas["Error"]).error;
    } catch {
      // Something in between answered, not the API.
    }
    if (response.status === 401) signIn();
    throw new Refusal(response.status, detail);
  },
  onError() {
    throw new Refusal(0);
  },
});

/** The body of an answer. Anything but success has been thrown before. */
export async function body<T>(answer: Promise<{ data?: T }>): Promise<T> {
  const { data } = await answer.catch((error: unknown) => {
    // The connection may also end while the answer arrives.
    throw error instanceof Refusal ? error : new Refusal(0);
  });
  if (data === undefined) throw new Refusal(0);
  return data;
}

/** What a refusal says about one field, or, without a field, about none of those shown. */
export const said = (error: Error | null, field: string) => (error instanceof Refusal ? error.fields.find((f) => f.field === field)?.message : undefined);
export const saidOther = (error: Error | null, ...shown: string[]) =>
  error && !(error instanceof Refusal && error.fields.length > 0 && error.fields.every((f) => shown.includes(f.field))) ? error.message : undefined;

export async function signOut() {
  const response = await fetch("/api/auth/sign-out", { method: "POST" });
  if (!response.ok) throw new Refusal(response.status);
  leave.to("/signed-out");
}
export type Metrics = Schemas["Metrics"];
export type Series = Schemas["Series"];
export type Operation = Schemas["Operation"];
export type LogLine = Schemas["LogLine"];
export type Query = Schemas["Query"];
