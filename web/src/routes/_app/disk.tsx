import { createRoute } from "@tanstack/react-router"

import { DiskPage } from "@/pages/DiskPage"
import { appRoute } from "@/routes/_app"

export const diskRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/disk",
  component: DiskPage,
})
