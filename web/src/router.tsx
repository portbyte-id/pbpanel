import { createRouter } from "@tanstack/react-router"
import type { QueryClient } from "@tanstack/react-query"

import { appRoute } from "@/routes/_app"
import { auditRoute } from "@/routes/_app/audit"
import { backupsRoute } from "@/routes/_app/backups"
import { securityRoute } from "@/routes/_app/security"
import { appsRoute } from "@/routes/_app/apps"
import { cronRoute } from "@/routes/_app/cron"
import { notificationsRoute } from "@/routes/_app/notifications"
import { dockerRoute } from "@/routes/_app/docker"
import { diskRoute } from "@/routes/_app/disk"
import { dashboardRoute } from "@/routes/_app/dashboard"
import { monitoringRoute } from "@/routes/_app/monitoring"
import { appIndexRoute } from "@/routes/_app/index"
import { firewallRoute } from "@/routes/_app/firewall"
import { filesRoute } from "@/routes/_app/files"
import { jobsRoute } from "@/routes/_app/jobs"
import { logsRoute } from "@/routes/_app/logs"
import { nginxRoute } from "@/routes/_app/nginx"
import { phpRoute } from "@/routes/_app/php"
import { runtimesRoute } from "@/routes/_app/runtimes"
import { servicesRoute } from "@/routes/_app/services"
import { settingsRoute } from "@/routes/_app/settings"
import { sshRoute } from "@/routes/_app/ssh"
import { storeRoute } from "@/routes/_app/store"
import { tlsRoute } from "@/routes/_app/tls"
import { trafficRoute } from "@/routes/_app/traffic"
import { wafRoute } from "@/routes/_app/waf"
import { siteRoute } from "@/routes/_app/site"
import { sitesRoute } from "@/routes/_app/sites"
import { loginRoute } from "@/routes/login"
import { rootRoute } from "@/routes/__root"

/**
 * The route tree, assembled by hand. The plugin that generates it needs a Vite
 * step that rewrites `routeTree.gen.ts`; five routes do not justify that, and an
 * explicit tree makes the guard's position obvious: `_app` is the parent of
 * every page that needs a session, and `/login` is its sibling.
 */
const routeTree = rootRoute.addChildren([
  loginRoute,
  appRoute.addChildren([
    appIndexRoute,
    dashboardRoute,
    monitoringRoute,
    servicesRoute,
    jobsRoute,
    sitesRoute,
    siteRoute,
    filesRoute,
    firewallRoute,
    wafRoute,
    securityRoute,
    trafficRoute,
    logsRoute,
    cronRoute,
    notificationsRoute,
    dockerRoute,
    diskRoute,
    nginxRoute,
    phpRoute,
    appsRoute,
    runtimesRoute,
    tlsRoute,
    settingsRoute,
    auditRoute,
    backupsRoute,
    sshRoute,
    storeRoute,
  ]),
])

export function createAppRouter(queryClient: QueryClient) {
  return createRouter({
    routeTree,
    context: { queryClient },
    defaultPreload: "intent",
  })
}

export type AppRouter = ReturnType<typeof createAppRouter>

declare module "@tanstack/react-router" {
  interface Register {
    router: AppRouter
  }
}
