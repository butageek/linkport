import { AppShell } from "@/components/app-shell";
import { RouterProvider, usePathname } from "@/lib/router";
import BrowsersPage from "@/pages/browsers";
import DashboardPage from "@/pages/dashboard";
import RulesPage from "@/pages/rules";
import SettingsPage from "@/pages/settings";

function Routes() {
  const pathname = usePathname();
  switch (pathname) {
    case "/rules":
      return <RulesPage />;
    case "/browsers":
      return <BrowsersPage />;
    case "/settings":
      return <SettingsPage />;
    default:
      return <DashboardPage />;
  }
}

export function App() {
  return (
    <RouterProvider>
      <AppShell>
        <Routes />
      </AppShell>
    </RouterProvider>
  );
}
