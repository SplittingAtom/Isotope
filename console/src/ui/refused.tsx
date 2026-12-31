/** Why something was refused, when it is not about one field. */
export function Refused({ children }: { children?: string }) {
  if (!children) return null;
  return (
    <p role="alert" className="rounded-md border border-destructive px-3 py-2 text-sm text-pretty">
      {children}
    </p>
  );
}
