import { useState } from "react"

import { BanDialog } from "@/components/BanDialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { covers } from "@/lib/bans"
import { useBans } from "@/lib/queries"

/**
 * A "Ban" button for an address in a table, or a "Banned" badge when an active
 * ban already covers it. Shows nothing where the host has no automatic bans.
 */
export function BanAction({ ip }: { ip: string }) {
  const bans = useBans({ state: "active", limit: 500 })
  const [open, setOpen] = useState(false)

  if (!bans.data) return null
  if (bans.data.some((b) => covers(b.addr, ip))) {
    return <Badge variant="destructive">Banned</Badge>
  }
  return (
    <>
      <Button variant="ghost" size="sm" aria-label={`Ban ${ip}`} onClick={() => setOpen(true)}>
        Ban
      </Button>
      {open && <BanDialog address={ip} onClose={() => setOpen(false)} />}
    </>
  )
}
