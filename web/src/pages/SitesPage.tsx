import { SkeletonRows } from "@/components/ui/skeleton"
import { Link, useNavigate, useSearch } from "@tanstack/react-router"
import { useMemo, useState } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { CreateSiteDialog } from "@/components/CreateSiteDialog"
import { ErrorState } from "@/components/ErrorState"
import { Icon } from "@/components/ingot/icons"
import { KpiCard } from "@/components/ingot/kpi-card"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { TableFilter, TablePagination, TableToolbar, usePagedRows } from "@/components/ui/table-controls"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { MaintChip } from "@/components/SiteMaintenance"
import { TLSCell } from "@/components/TLSCell"
import { type AppType, type Site } from "@/lib/api"
import { useIsolationSummary } from "@/lib/isolation"
import { matchesQuery } from "@/lib/table"
import { useApps, useBulkSiteMaint, useMaintSummary, useSites, useTLSCerts } from "@/lib/queries"
import { sitesTabs, tabFromSearch, tabOfSite, type SitesTab } from "@/lib/sitesTabs"
import { AppsTable } from "@/pages/AppsPage"
import { SiteDetailDialog, sectionFromSearch } from "@/pages/SiteDetailPage"

export function kindLabel(kind: Site["kind"]): string {
  if (kind === "php") return "PHP"
  return kind === "proxy" ? "Reverse proxy" : "Static files"
}

/**
 * What the site actually does, from its parts rather than its kind: a site may
 * serve files, run PHP and proxy subpaths at once. The kind badge stays as the
 * primary mode; this is the detail line the list shows beside it.
 */
export function describeSite(site: Site): string[] {
  const parts: string[] = []
  if (site.php_version) parts.push(`PHP ${site.php_version}`)
  if (site.root) parts.push("files")
  for (const r of site.proxy_routes ?? []) {
    parts.push(`${r.path} → ${r.target.replace(/^https?:\/\//, "")}`)
  }
  return parts
}

/** What each app tab says about its kind of app, and the type it lists. */
const appTabs: Record<Exclude<SitesTab, "web">, { type: AppType; intro: string; empty: string }> = {
  node: {
    type: "node",
    intro: "Node.js apps run under supervisord on the Node version you pick. They keep running when the panel restarts, and start again if they exit.",
    empty: "No Node.js apps yet. Add one with its entry script.",
  },
  go: {
    type: "go",
    intro: "Compiled Go programs run under supervisord. They keep running when the panel restarts, and start again if they exit.",
    empty: "No Go programs yet. Add one with the path to its binary.",
  },
  binary: {
    type: "command",
    intro: "Other programs, given by their absolute path, run under supervisord. They keep running when the panel restarts, and start again if they exit.",
    empty: "No other programs yet. Add one with the path to its binary.",
  },
}

/**
 * The Sites page: one tab for PHP and reverse proxies, and one tab per app type.
 * A site that passes a subpath to an app of this panel is listed under that app's
 * tab only. The tab is kept in the URL, so a detail or a reload returns to it.
 */
export function SitesPage({ openDomain }: { openDomain?: string } = {}) {
  const sites = useSites()
  const apps = useApps()
  // Certificates are a nicety here: if they fail to load the list still works.
  const certs = useTLSCerts()
  // `?proxy=<url>` comes from an app's "Add domain" button: the dialog opens on
  // "Another server" with the app's address filled in.
  const { proxy, tab: tabParam, waf_rule, waf_path, section } = useSearch({ strict: false }) as {
    proxy?: string
    tab?: unknown
    waf_rule?: number
    waf_path?: string
    section?: unknown
  }
  const tab = tabFromSearch(tabParam)
  const current = sitesTabs.find((t) => t.value === tab) ?? sitesTabs[0]
  const navigate = useNavigate()
  const [creating, setCreating] = useState(proxy !== undefined)
  const [filter, setFilter] = useState("")
  const [kindFilter, setKindFilter] = useState("all")
  // Sites ticked for a bulk maintenance change, and the change being confirmed.
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [confirming, setConfirming] = useState<"on" | "off" | null>(null)
  const maint = useMaintSummary()
  const bulk = useBulkSiteMaint()
  const maintByDomain: Record<string, string> = maint.data ?? {}

  const siteList = useMemo(() => sites.data ?? [], [sites.data])
  const appList = useMemo(() => apps.data ?? [], [apps.data])
  // Only used to name the app behind a proxy site; the list works without it.
  const appByURL = useMemo(
    () => new Map(appList.filter((a) => a.proxy_url !== "").map((a) => [a.proxy_url, a.name])),
    [appList],
  )
  const certByDomain = useMemo(() => new Map((certs.data ?? []).map((c) => [c.domain, c])), [certs.data])
  // Isolation is a nicety here too: without it the list has no chips and no banner.
  const isolation = useIsolationSummary()
  const isolationByDomain = useMemo(
    () => new Map((isolation.data ?? []).map((i) => [i.domain, i])),
    [isolation.data],
  )
  const sharedPHP = (isolation.data ?? []).filter((i) => !i.isolated && i.state === "").length

  const tabSites = useMemo(() => siteList.filter((s) => tabOfSite(s, appList) === tab), [siteList, appList, tab])
  const visible = useMemo(
    () =>
      tabSites.filter(
        (s) =>
          (kindFilter === "all" || s.kind === kindFilter) &&
          matchesQuery(
            [s.domain, ...s.aliases, s.root, ...(s.proxy_routes ?? []).flatMap((r) => [r.path, r.target])],
            filter,
          ),
      ),
    [tabSites, filter, kindFilter],
  )
  const pager = usePagedRows(visible, `${tab}|${filter}|${kindFilter}`)
  const allShownPicked = pager.rows.length > 0 && pager.rows.every((site) => picked.has(site.domain))
  const togglePick = (domain: string) =>
    setPicked((prev) => {
      const next = new Set(prev)
      if (next.has(domain)) next.delete(domain)
      else next.add(domain)
      return next
    })
  const toggleAllShown = () =>
    setPicked((prev) => {
      const next = new Set(prev)
      for (const site of pager.rows) {
        if (allShownPicked) next.delete(site.domain)
        else next.add(site.domain)
      }
      return next
    })
  const stats = useMemo(() => {
    const certsOfSites = tabSites.map((s) => certByDomain.get(s.domain))
    return {
      total: tabSites.length,
      https: certsOfSites.filter((c) => c !== undefined && c.days_left >= 0).length,
      expiring: certsOfSites.filter((c) => c !== undefined && c.days_left >= 0 && c.days_left <= 14).length,
      php: tabSites.filter((s) => s.kind === "php").length,
    }
  }, [tabSites, certByDomain])

  const selectTab = (next: string) => {
    void navigate({ to: "/sites", search: { tab: tabFromSearch(next) }, replace: true })
  }

  const toolbar = (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <p className="text-muted-foreground text-sm">
        {tab === "web"
          ? tabSites.length === 0
            ? "No PHP or proxy sites yet."
            : `${tabSites.length} site${tabSites.length === 1 ? "" : "s"} served by nginx.`
          : tabSites.length === 0
            ? `No site passes requests to a ${current.label} app yet.`
            : `${tabSites.length} site${tabSites.length === 1 ? "" : "s"} pass requests to ${current.label} apps.`}
      </p>
      <div className="flex items-center gap-2">
        {tab === "web" && (
          <Button onClick={() => setCreating(true)}>
            <Icon name="plus" size={16} />
            Add site
          </Button>
        )}
      </div>
    </div>
  )

  const siteTable = sites.isPending ? (
    <SkeletonRows label="Loading sites…" />
  ) : sites.error ? (
    <ErrorState error={sites.error} fallback="The sites could not be loaded." onRetry={() => void sites.refetch()} />
  ) : tabSites.length === 0 && tab === "web" ? (
    <div className="rounded-fu-lg border border-dashed border-fu-line-strong bg-fu-surface p-8 text-center">
      <p className="text-sm font-medium">Add your first site</p>
      <p className="text-muted-foreground mx-auto mt-1 max-w-md text-sm">
        A site answers for one or more domains. It can serve files from a folder, run PHP, and
        pass subpaths such as <code translate="no">/api</code> to apps on this server — all at once.
      </p>
      <Button className="mt-4" onClick={() => setCreating(true)}>
        <Icon name="plus" size={16} />
        Add site
      </Button>
    </div>
  ) : tabSites.length === 0 ? (
    <p className="text-muted-foreground border-border rounded-fu-xs border border-dashed p-4 text-sm">
      Use <span className="font-medium">Add domain</span> on an app above to put a site in front of it.
    </p>
  ) : (
    <div className="flex flex-col gap-4">
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <KpiCard label="Sites" value={String(stats.total)} icon="globe" />
        <KpiCard label="With HTTPS" value={`${stats.https} of ${stats.total}`} icon="lock" />
        <KpiCard
          label="Expiring within 14 days"
          value={String(stats.expiring)}
          icon="clock"
          tone={stats.expiring > 0 ? "negative" : "neutral"}
        />
        <KpiCard label="PHP sites" value={String(stats.php)} icon="code" />
      </div>
      <TableToolbar search={filter} onSearchChange={setFilter} searchLabel="Filter sites" placeholder="Filter sites…">
        <TableFilter
          label="Type"
          value={kindFilter}
          onChange={setKindFilter}
          options={[
            { value: "php", label: "PHP" },
            { value: "proxy", label: "Reverse proxy" },
            { value: "static", label: "Static files" },
          ]}
        />
      </TableToolbar>
      {picked.size > 0 && (
        <div className="flex flex-wrap items-center gap-2 rounded-fu-lg border border-fu-line bg-fu-surface p-3 text-sm">
          <span className="mr-auto">{picked.size} selected</span>
          <Button variant="outline" onClick={() => setConfirming("on")}>
            Put in maintenance
          </Button>
          <Button variant="outline" onClick={() => setConfirming("off")}>
            Take out of maintenance
          </Button>
          <Button variant="ghost" onClick={() => setPicked(new Set())}>
            Clear selection
          </Button>
        </div>
      )}
      {pager.total === 0 ? (
        <p className="text-muted-foreground text-sm" role="status">
          No rows match the filters.
        </p>
      ) : (
        <>
    <div className="overflow-x-auto rounded-fu-lg border border-fu-line bg-fu-surface shadow-fu-card">
      <table className="w-full text-sm">
        <caption className="sr-only">Sites served by nginx</caption>
        <thead className="bg-fu-sunken text-muted-foreground text-left text-xs">
          <tr>
            <th scope="col" className="px-3 py-1.5 font-medium">
              <input
                type="checkbox"
                aria-label="Select all sites on this page"
                checked={allShownPicked}
                onChange={toggleAllShown}
              />
            </th>
            <th scope="col" className="px-3 py-1.5 font-medium">Domain</th>
            <th scope="col" className="px-3 py-1.5 font-medium">Type</th>
            <th scope="col" className="px-3 py-1.5 font-medium">Maintenance</th>
            <th scope="col" className="px-3 py-1.5 font-medium">HTTPS</th>
            <th scope="col" className="px-3 py-1.5 font-medium">Serves</th>
            <th scope="col" className="px-3 py-1.5 font-medium">Other domains</th>
          </tr>
        </thead>
        <tbody className="divide-border divide-y">
          {pager.rows.map((site) => (
            <tr
              key={site.domain}
              className="hover:bg-accent/40 cursor-pointer"
              // The domain link is the keyboard and screen-reader path; the
              // row click is a larger target for mouse and touch.
              onClick={(e) => {
                if ((e.target as HTMLElement).closest("a")) return
                void navigate({ to: "/sites/$domain", params: { domain: site.domain }, search: { tab } })
              }}
            >
              <td className="px-3 py-1.5 pointer-coarse:py-3" onClick={(e) => e.stopPropagation()}>
                <input
                  type="checkbox"
                  aria-label={`Select ${site.domain}`}
                  checked={picked.has(site.domain)}
                  onChange={() => togglePick(site.domain)}
                />
              </td>
              <td className="px-3 py-1.5 pointer-coarse:py-3">
                <Link
                  to="/sites/$domain"
                  params={{ domain: site.domain }}
                  search={{ tab }}
                  className="font-medium underline-offset-4 hover:underline"
                >
                  {site.domain}
                </Link>
              </td>
              <td className="px-3 py-1.5">
                <Badge variant="secondary">{kindLabel(site.kind)}</Badge>
                {site.kind === "php" && isolationByDomain.has(site.domain) && (
                  <Badge
                    variant={isolationByDomain.get(site.domain)?.isolated ? "success" : "secondary"}
                    className="ml-1"
                  >
                    {isolationByDomain.get(site.domain)?.isolated ? "Own user" : "Shared user"}
                  </Badge>
                )}
              </td>
              <td className="px-3 py-1.5">
                <MaintChip effective={maintByDomain[site.domain]} />
              </td>
              <td className="px-3 py-1.5 whitespace-nowrap">
                {certs.isPending ? (
                  <span className="text-muted-foreground">…</span>
                ) : (
                  <TLSCell cert={certByDomain.get(site.domain)} />
                )}
              </td>
              <td className="px-3 py-1.5">
                {describeSite(site).length === 0 ? (
                  <span className="text-muted-foreground">—</span>
                ) : (
                  <ul className="flex flex-col gap-0.5 font-mono text-xs">
                    {describeSite(site).map((part) => (
                      <li key={part} className="break-all">
                        {part}
                      </li>
                    ))}
                    {(site.proxy_routes ?? [])
                      .filter((r) => appByURL.has(r.target))
                      .map((r) => (
                        <li key={r.path + "-app"} className="text-muted-foreground font-sans">
                          {r.path}: app {appByURL.get(r.target)}
                        </li>
                      ))}
                  </ul>
                )}
              </td>
              <td className="text-muted-foreground px-3 py-1.5">
                {site.aliases.length === 0 ? "—" : site.aliases.join(", ")}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
    <TablePagination pager={pager} />
        </>
      )}
    </div>
  )

  const appTab = tab === "web" ? null : appTabs[tab]
  const appSection =
    appTab === null ? null : apps.isPending ? (
      <SkeletonRows label={`Loading ${current.label} apps…`} />
    ) : apps.error ? (
      <ErrorState error={apps.error} fallback="The apps could not be loaded." onRetry={() => void apps.refetch()} />
    ) : (
      <AppsTable
        type={appTab.type}
        apps={appList}
        sites={siteList}
        certs={certByDomain}
        certsPending={certs.isPending}
        intro={appTab.intro}
        empty={appTab.empty}
      />
    )

  return (
    <div className="flex flex-col gap-4">
      <Tabs value={tab} onValueChange={selectTab}>
        <TabsList aria-label="Sites and apps by type" className="flex-wrap">
          {sitesTabs.map((t) => (
            <TabsTrigger key={t.value} value={t.value}>
              {t.label}
            </TabsTrigger>
          ))}
        </TabsList>

        <TabsContent value={tab} className="flex flex-col gap-4">
          {appTab === null ? (
            <>
              {sharedPHP > 0 && (
                <Callout tone="warning">
                  <p className="text-sm">
                    {sharedPHP} PHP site{sharedPHP === 1 ? "" : "s"} run{sharedPHP === 1 ? "s" : ""} as the
                    shared www account, so any of them can read the others' files. Open a site's
                    Isolation section to give it its own user.
                  </p>
                </Callout>
              )}
              {toolbar}
              {siteTable}
            </>
          ) : (
            appSection
          )}
        </TabsContent>
      </Tabs>

      <CreateSiteDialog
        open={creating}
        initial={proxy === undefined ? undefined : { target: proxy }}
        onOpenChange={(open) => {
          setCreating(open)
          // Drop the parameter so a reload does not reopen a dialog that was closed.
          if (!open && proxy !== undefined) void navigate({ to: "/sites", search: { tab }, replace: true })
        }}
        onCreated={(domain) => void navigate({ to: "/sites/$domain", params: { domain }, search: { tab } })}
      />

      <ConfirmDialog
        open={confirming !== null}
        onOpenChange={(open) => {
          if (!open) setConfirming(null)
        }}
        title={
          confirming === "on"
            ? `Put ${picked.size} site${picked.size === 1 ? "" : "s"} in maintenance?`
            : `Take ${picked.size} site${picked.size === 1 ? "" : "s"} out of maintenance?`
        }
        confirmLabel={confirming === "on" ? "Put in maintenance" : "Take out of maintenance"}
        pendingLabel="Applying�"
        pending={bulk.isPending}
        error={bulk.error ? "The change could not be made. No site was changed." : null}
        onConfirm={() =>
          bulk.mutate(
            { domains: [...picked], active: confirming === "on" },
            {
              onSuccess: () => {
                setConfirming(null)
                setPicked(new Set())
              },
            },
          )
        }
      >
        <p className="text-sm">
          Each site answers with a 503 and its maintenance page. One nginx test and one reload apply it to all of them. If any site cannot take the change, none does.
        </p>
      </ConfirmDialog>

      {openDomain !== undefined && (
        <SiteDetailDialog
          key={openDomain}
          domain={openDomain}
          wafPrefill={waf_rule === undefined ? undefined : { rule: waf_rule, path: waf_path }}
          initialSection={sectionFromSearch(section)}
          onClose={() => void navigate({ to: "/sites", search: { tab } })}
        />
      )}
    </div>
  )
}
