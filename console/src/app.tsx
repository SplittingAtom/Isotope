import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ThemeProvider } from "next-themes";
import { type createBrowserRouter, Link, type RouteObject, RouterProvider } from "react-router";
import { Toaster } from "sonner";
import { AdminPage } from "./pages/admin/admin";
import { LimitsPage } from "./pages/admin/limits";
import { NamespacesPage } from "./pages/admin/namespaces";
import { ParametersPage } from "./pages/admin/parameters";
import { PostgresPage } from "./pages/admin/postgres";
import { ProjectsPage } from "./pages/admin/projects";
import { SizesPage } from "./pages/admin/sizes";
import { StoresPage } from "./pages/admin/stores";
import { UsagePage } from "./pages/admin/usage";
import { AgentsPage } from "./pages/agents";
import { AuditPage, ProjectAuditPage } from "./pages/audit";
import { CreatePage } from "./pages/create";
import { BackupsPage } from "./pages/database/backups";
import { ConnectPage } from "./pages/database/connect";
import { DatabasePage } from "./pages/database/database";
import { ExtensionsPage } from "./pages/database/extensions";
import { HistoryPage } from "./pages/database/history";
import { LogsPage } from "./pages/database/logs";
import { OverviewPage } from "./pages/database/overview";
import { ParametersPage as DatabaseParametersPage } from "./pages/database/parameters";
import { QueriesPage } from "./pages/database/queries";
import { SettingsPage } from "./pages/database/settings";
import { UpgradeProgressPage } from "./pages/database/upgrade-progress";
import { UpgradesPage } from "./pages/database/upgrades";
import { DatabasesPage } from "./pages/databases";
import { ProjectSettingsPage } from "./pages/project-settings";
import { SetupPage } from "./pages/setup";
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
      { path: "/projects/:project/audit", element: <ProjectAuditPage /> },
      { path: "/projects/:project/settings", element: <ProjectSettingsPage /> },
      {
        path: "/administration",
        element: <AdminPage />,
        children: [
          { index: true, element: <StoresPage /> },
          { path: "postgres", element: <PostgresPage /> },
          { path: "sizes", element: <SizesPage /> },
          { path: "parameters", element: <ParametersPage /> },
          { path: "projects", element: <ProjectsPage /> },
          { path: "namespaces", element: <NamespacesPage /> },
          { path: "limits", element: <LimitsPage /> },
          { path: "usage", element: <UsagePage /> },
          { path: "audit", element: <AuditPage /> },
        ],
      },
      { path: "/agents", element: <AgentsPage /> },
      { path: "/setup", element: <SetupPage /> },
      { path: "/create", element: <CreatePage /> },
      {
        path: "/projects/:project/databases/:database",
        element: <DatabasePage />,
        children: [
          { index: true, element: <OverviewPage /> },
          { path: "connect", element: <ConnectPage /> },
          // The charts are loaded when somebody looks at them.
          { path: "sql", lazy: () => import("./pages/database/sql").then(({ SQLPage }) => ({ Component: SQLPage })) },
          { path: "metrics", lazy: () => import("./pages/database/metrics").then(({ MetricsPage }) => ({ Component: MetricsPage })) },
          { path: "queries", element: <QueriesPage /> },
          { path: "logs", element: <LogsPage /> },
          { path: "history", element: <HistoryPage /> },
          { path: "extensions", element: <ExtensionsPage /> },
          { path: "parameters", element: <DatabaseParametersPage /> },
          { path: "backups", element: <BackupsPage /> },
          { path: "upgrades", element: <UpgradesPage /> },
          { path: "upgrades/:operation", element: <UpgradeProgressPage /> },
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
