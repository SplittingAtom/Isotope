import { useSearchParams } from "react-router";
import { leave, signInAddress } from "../api/client";
import { Brand } from "../shell/shell";
import { Button } from "../ui/button";
import { Panel } from "../ui/panel";

const problems: Record<string, [title: string, what: string]> = {
  expired: ["That sign-in did not count", "It took too long, was used before, or began in another browser. Sign in again."],
  cancelled: ["You are not signed in", "The sign-in was cancelled at Catalyst."],
  unavailable: ["Signing in does not work right now", "Isotope and Catalyst could not complete it. Your databases keep running. Try again shortly; if it stays like this, tell a platform administrator."],
};

/** The one page for who is not signed in. The sign-in itself is Catalyst's page. */
export function SignedOutPage() {
  const [params] = useSearchParams();
  const [title, what] = problems[params.get("problem") ?? ""] ?? ["You are signed out", "You sign in to Isotope with your Catalyst account."];
  return (
    <main className="mx-auto flex min-h-dvh max-w-md flex-col items-center justify-center gap-8 p-6">
      <title>{`${title} · Isotope`}</title>
      <Brand />
      <Panel className="w-full px-8 py-10 text-center">
        <h1 className="font-display text-xl font-medium text-balance">{title}</h1>
        <p className="mt-2 mb-8 text-sm text-pretty text-muted-foreground">{what}</p>
        <Button intent="primary" autoFocus onClick={() => leave.to(signInAddress("/"))}>
          Sign in with Catalyst
        </Button>
      </Panel>
    </main>
  );
}
