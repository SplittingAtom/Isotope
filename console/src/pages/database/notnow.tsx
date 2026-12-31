import { Refusal } from "../../api/client";
import { capital } from "../../lib/words";
import { Empty } from "../../ui/panel";
import { Problem } from "../../ui/problem";

/** Why there is nothing to read from a database: it does not run, which is no error, or something is wrong. */
export function NotNow({ error, retry }: { error: Error; retry: () => void }) {
  if (error instanceof Refusal && error.status === 409) return <Empty title="The database does not run">{capital(error.message)}</Empty>;
  return <Problem error={error} retry={retry} />;
}
