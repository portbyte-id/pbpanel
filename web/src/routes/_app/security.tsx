import { createRoute } from "@tanstack/react-router"

import { SecurityPage } from "@/pages/SecurityPage"
import { appRoute } from "@/routes/_app"

export const securityRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/security",
  component: SecurityPage,
})
