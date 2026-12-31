import { Button } from "./button";
import { Empty } from "./panel";

/** A page that could not be loaded. */
export function Problem({ error, retry }: { error: Error; retry?: () => void }) {
  return (
    <div role="alert">
      <Empty title="This could not be loaded" action={retry && <Button onClick={retry}>Try again</Button>}>
        {error.message}
      </Empty>
    </div>
  );
}
