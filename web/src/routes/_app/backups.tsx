import { createRoute } from "@tanstack/react-router"

import { BackupsPage } from "@/pages/BackupsPage"
import { appRoute } from "@/routes/_app"

export const backupsRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/backups",
  component: BackupsPage,
})
