import { createRoute, useSearch } from "@tanstack/react-router"

import { FIREWALL_TABS, FirewallPage, type FirewallTab } from "@/pages/FirewallPage"
import { appRoute } from "@/routes/_app"

/** `?tab=bans&jail=sshd` is the link ban notifications carry. */
export const firewallRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/firewall",
  validateSearch: (search: Record<string, unknown>): { tab?: FirewallTab; jail?: string } => ({
    ...(FIREWALL_TABS.includes(search.tab as FirewallTab) ? { tab: search.tab as FirewallTab } : {}),
    ...(typeof search.jail === "string" ? { jail: search.jail } : {}),
  }),
  component: function Firewall() {
    const { tab, jail } = useSearch({ from: "/_app/firewall" })
    return <FirewallPage tab={tab} jail={jail} />
  },
})
