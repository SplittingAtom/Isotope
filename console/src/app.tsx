import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ThemeProvider } from "next-themes";
import { type createBrowserRouter, Link, type RouteObject, RouterProvider } from "react-router";
import { Toaster } from "sonner";
import { CreatePage } from "./pages/create";
import { DatabasePage } from "./pages/database/database";
import { OverviewPage } from "./pages/database/overview";
import { SettingsPage } from "./pages/database/settings";
import { DatabasesPage } from "./pages/databases";
import { SignedOutPage } from "./pages/signed-out";
import { Shell } from "./shell/shell";
import { buttonStyle } from "./ui/button";
import { Empty } from "./ui/panel";

export const routes: RouteObject[] = [
  { path: "/signed-out", element: <SignedOutPage /> },
  {
    element: <Shell />,
    children: [
      { path: "/", element: <DatabasesPage /> },
      { path: "/projects/:project", element: <DatabasesPage /> },
      { path: "/create", element: <CreatePage /> },
      {
        path: "/projects/:project/databases/:database",
        element: <DatabasePage />,
        children: [
          { index: true, element: <OverviewPage /> },
          { path: "settings", element: <SettingsPage /> },
        ],
      },
      {
        path: "*",
        element: (
          <Empty
            title="There is no such page"
            action={
              <Link to="/" className={buttonStyle()}>
                All databases
              </Link>
            }
          >
            <title>Not found · Isotope</title>
          </Empty>
        ),
      },
    ],
  },
];

export function App({ queryClient, router }: { queryClient: QueryClient; router: ReturnType<typeof createBrowserRouter> }) {
  return (
    // public/theme.js sets the theme first, so the script next-themes adds has nothing to do.
    <ThemeProvider attribute="class" storageKey="isotope-theme" themes={["light", "dark", "tokyo-night"]} disableTransitionOnChange scriptProps={{ type: "application/json" }}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
        <Toaster position="bottom-right" toastOptions={{ style: { background: "var(--popover)", color: "var(--foreground)", borderColor: "var(--border)" } }} />
      </QueryClientProvider>
    </ThemeProvider>
  );
}
