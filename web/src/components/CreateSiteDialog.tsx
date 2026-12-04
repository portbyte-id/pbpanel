import { useId, useState } from "react"
import { Icon } from "@/components/ingot/icons"
import { ApplyError } from "@/components/ApplyError"
import { FolderPicker } from "@/components/FolderPicker"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { Textarea } from "@/components/ui/textarea"
import {
  api,
  ApiError,
  type CreateSiteInput,
  type PanelApp,
  type ProxyRoute,
  type SiteRewrite,
} from "@/lib/api"
import { useApps, useCreateSite, usePHP } from "@/lib/queries"
import { toast } from "@/lib/toast"

/** Domains and aliases are typed as one line or several; commas, spaces and newlines all separate. */
export function parseAliases(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter((s) => s !== "")
}

/** A route row as the dialog edits it. `path` is empty for a row not filled in yet. */
export interface RouteDraft {
  path: string
  target: string
  strip_prefix: boolean
}

export function newRouteDraft(target = ""): RouteDraft {
  return { path: "", target, strip_prefix: true }
}

/** The first route of a reverse-proxy site: "/" to an address the operator fills in. */
export function proxyRootDraft(target = "http://"): RouteDraft {
  return { path: "/", target, strip_prefix: true }
}

/**
 * The routes to send, dropping an entirely empty row. `strip_prefix` defaults to
 * on; the API applies the same default, but sending it explicitly keeps the
 * dialog's checkbox honest.
 */
export function routesFromDrafts(drafts: RouteDraft[]): ProxyRoute[] {
  return drafts
    .filter((d) => d.path.trim() !== "" || d.target.trim() !== "")
    .map((d) => ({
      path: d.path.trim(),
      target: d.target.trim(),
      strip_prefix: d.strip_prefix,
    }))
}

/**
 * The editable list of `path -> target` routes. It is controlled: the caller owns
 * the rows, so a submit sends exactly what is on screen. Each row has a remove
 * control and a strip-prefix toggle. A server refusal is shown once under the
 * list, because the server reports the field (`proxy_routes`), not one row.
 */
export function ProxyRouteEditor({
  routes,
  onChange,
  disabled = false,
  error = null,
  id: idProp,
  newRoute = () => newRouteDraft(),
}: {
  routes: RouteDraft[]
  onChange: (routes: RouteDraft[]) => void
  disabled?: boolean
  /** A server refusal for the whole list, or a field-level one. */
  error?: unknown
  id?: string
  /** The row "Add route" appends. */
  newRoute?: () => RouteDraft
}) {
  const auto = useId()
  const id = idProp ?? auto
  const field = error instanceof ApiError && error.code === "invalid_input" ? error.field : null
  const routeError = field === "proxy_routes" || field === "proxy_target" ? error : null

  const update = (index: number, patch: Partial<RouteDraft>) =>
    onChange(routes.map((r, i) => (i === index ? { ...r, ...patch } : r)))
  const remove = (index: number) => onChange(routes.filter((_, i) => i !== index))
  const add = () => onChange([...routes, newRoute()])

  return (
    <div className="flex flex-col gap-3" data-testid="proxy-route-editor">
      {routes.length === 0 ? (
        <p className="text-fu-muted text-sm">
          No routes yet. The whole site is served as above; add a route to send one subpath, such
          as <code translate="no">/api</code>, to an app or another server.
        </p>
      ) : (
        <ul className="flex flex-col gap-3">
          {routes.map((route, i) => {
            const rowInvalid = field === "proxy_routes" && route.path.trim() === ""
            return (
              <li key={i} className="bg-fu-sunken border-fu-line flex flex-col gap-2 rounded-fu-sm border p-3">
                <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
                  <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                    <Label htmlFor={`${id}-path-${i}`}>Path</Label>
                    <Input
                      id={`${id}-path-${i}`}
                      value={route.path}
                      onChange={(e) => update(i, { path: e.target.value })}
                      placeholder="/api…"
                      autoComplete="off"
                      spellCheck={false}
                      disabled={disabled}
                      aria-invalid={rowInvalid}
                    />
                  </div>
                  <div className="flex min-w-0 flex-[2] flex-col gap-1.5">
                    <Label htmlFor={`${id}-target-${i}`}>Pass requests to</Label>
                    <Input
                      id={`${id}-target-${i}`}
                      value={route.target}
                      onChange={(e) => update(i, { target: e.target.value })}
                      placeholder="http://127.0.0.1:3000…"
                      autoComplete="off"
                      spellCheck={false}
                      disabled={disabled}
                    />
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="icon"
                    onClick={() => remove(i)}
                    disabled={disabled}
                    aria-label={`Remove route ${route.path || i + 1}`}
                  >
                    <Icon name="trash" size={16} />
                  </Button>
                </div>
                <label className="flex items-start gap-2 text-xs">
                  <input
                    type="checkbox"
                    checked={route.strip_prefix}
                    onChange={(e) => update(i, { strip_prefix: e.target.checked })}
                    disabled={disabled}
                    className="mt-0.5"
                  />
                  <span className="flex flex-col gap-0.5">
                    Strip the prefix
                    <span className="text-fu-muted">
                      On: <code translate="no">/api/users</code> reaches the app as <code translate="no">/users</code>. Off: it
                      arrives as <code translate="no">/api/users</code>.
                    </span>
                  </span>
                </label>
              </li>
            )
          })}
        </ul>
      )}
      <div className="flex items-center gap-2">
        <Button type="button" variant="outline" onClick={add} disabled={disabled}>
          <Icon name="plus" size={14} />
          Add route
        </Button>
      </div>
      {routeError instanceof ApiError && (
        <p role="alert" className="text-destructive text-xs">
          {fieldErrorDetail(routeError)}
        </p>
      )}
    </div>
  )
}

/** The sentence of a field-level error, without the field's own name prefix. */
function fieldErrorDetail(err: ApiError): string {
  return err.field === null ? err.detail : err.detail.replace(`${err.field}: `, "")
}

/**
 * The kinds of site the form creates, chosen first. "web" is a folder of files,
 * with PHP switched on or off; "proxy" is a site that only passes requests to
 * routes. Both may take optional subpath routes.
 */
export type SiteFormType = "web" | "proxy"

/** Options the form adds beside the site itself. */
export interface CreateSiteOptions {
  /** Request a certificate for every domain once the site exists. */
  autoSSL: boolean
}

/**
 * The create form, without the dialog or the request around it, so its behaviour
 * is tested as a form.
 *
 * The operator first picks the site type:
 *   - "Static files & PHP": serves a folder; PHP may be switched on. Its optional
 *     reverse-proxy section passes subpaths (such as /api) elsewhere.
 *   - "Reverse proxy": no folder and no PHP. Every request goes to a route, and
 *     the first route is "/" with "http://" ready to fill in.
 *
 * The domains are one text area, one per line: the first is the main domain and
 * the rest are aliases. A `/` route next to a folder or PHP is refused by the
 * server (both would claim `location /`), so the static/PHP type never adds one.
 */
export function CreateSiteForm({
  onSubmit,
  onCancel,
  pending,
  error,
  phpVersions = [],
  apps = [],
  initial,
}: {
  /** The apps that have a port, offered as route targets. */
  apps?: PanelApp[]
  /** Starting values, for a site created from elsewhere (an app's "Proxy site"). */
  initial?: { target: string }
  onSubmit: (input: CreateSiteInput, options: CreateSiteOptions) => void
  onCancel: () => void
  pending: boolean
  error: unknown
  /** The installed PHP versions. With none, the PHP section says how to get one. */
  phpVersions?: string[]
}) {
  const id = useId()
  const [type, setType] = useState<SiteFormType>(initial?.target ? "proxy" : "web")
  const [domains, setDomains] = useState("")
  const [autoSSL, setAutoSSL] = useState(false)
  const [disabledPage, setDisabledPage] = useState(false)
  const [root, setRoot] = useState("")
  const [picking, setPicking] = useState(false)
  const [phpOn, setPHPOn] = useState(false)
  // The newest installed version is the default.
  const [phpVersion, setPHPVersion] = useState(phpVersions[phpVersions.length - 1] ?? "")
  const [phpinfo, setPHPInfo] = useState(false)
  const [rewrite, setRewrite] = useState<SiteRewrite>("")
  // A reverse-proxy site starts with "/" to the app's address; a seeded route from an
  // app's "Proxy site" link uses that address.
  const [routes, setRoutes] = useState<RouteDraft[]>(() =>
    initial?.target ? [proxyRootDraft(initial.target)] : [],
  )

  const isProxy = type === "proxy"
  const hasPHP = !isProxy && phpOn && phpVersions.length > 0
  const noPHPInstalled = !isProxy && phpOn && phpVersions.length === 0

  const names = parseAliases(domains)
  const draftRoutes = routesFromDrafts(routes)

  const field = error instanceof ApiError && error.code === "invalid_input" ? error.field : null
  const fieldError = (name: string) =>
    field === name && error instanceof ApiError ? (
      <p id={`${id}-${name}-error`} role="alert" className="text-destructive text-xs">
        {error.detail.replace(`${name}: `, "")}
      </p>
    ) : null
  const describedBy = (name: string, hint?: string) =>
    [field === name ? `${id}-${name}-error` : null, hint ? `${id}-${name}-hint` : null]
      .filter(Boolean)
      .join(" ") || undefined

  // Switching the type starts the routes afresh: a reverse proxy begins with "/",
  // a static or PHP site begins with none.
  const chooseType = (next: SiteFormType) => {
    setType(next)
    setRoutes(next === "proxy" ? [proxyRootDraft()] : [])
  }

  // In a reverse proxy, an app's button fills the untouched "/" row, otherwise it adds a row.
  const addAppRoute = (target: string) => {
    const untouched = routes.length === 1 && routes[0].path === "/" && routes[0].target === "http://"
    setRoutes(untouched ? [{ ...routes[0], target }] : [...routes, newRouteDraft(target)])
  }

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const input: CreateSiteInput = {
      domain: names[0] ?? "",
      aliases: names.slice(1),
      kind: isProxy ? "proxy" : hasPHP ? "php" : "static",
    }
    if (!isProxy && root.trim() !== "") input.root = root.trim()
    if (hasPHP) {
      input.php_version = phpVersion
      if (phpinfo) input.phpinfo = true
      if (rewrite !== "") input.rewrite = rewrite
    }
    if (draftRoutes.length > 0) input.proxy_routes = draftRoutes
    if (disabledPage) input.disabled = true
    onSubmit(input, { autoSSL })
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-5" noValidate>
      <fieldset className="flex flex-col gap-3">
        <legend className="sr-only">The site</legend>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-type`}>Site type</Label>
          <Select
            id={`${id}-type`}
            value={type}
            onChange={(e) => chooseType(e.target.value as SiteFormType)}
            disabled={pending}
          >
            <option value="web">Static files &amp; PHP</option>
            <option value="proxy">Reverse proxy</option>
          </Select>
          <p className="text-fu-muted text-xs">
            {isProxy
              ? "Every request goes to a route below. The site has no folder."
              : "Serves a folder of files, and can run PHP and pass subpaths to apps."}
          </p>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-domains`}>Domains</Label>
          <Textarea
            id={`${id}-domains`}
            value={domains}
            onChange={(e) => setDomains(e.target.value)}
            placeholder={"example.com\nwww.example.com"}
            autoComplete="off"
            spellCheck={false}
            rows={3}
            required
            aria-invalid={field === "domain" || field === "aliases"}
            aria-describedby={describedBy("domain", "domains-hint")}
          />
          <p id={`${id}-domains-hint`} className="text-fu-muted text-xs">
            One per line. The first is the main domain; the rest answer as aliases.
          </p>
          {fieldError("domain")}
          {fieldError("aliases")}
        </div>

        <label className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            checked={autoSSL}
            onChange={(e) => setAutoSSL(e.target.checked)}
            disabled={pending}
            className="mt-0.5"
          />
          <span className="flex flex-col gap-0.5">
            Create an SSL certificate automatically
            <span className="text-fu-muted text-xs">
              Requests a Let&apos;s Encrypt certificate for every domain above once the site is
              created. Each domain must already point at this server.
            </span>
          </span>
        </label>

        <label className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            checked={disabledPage}
            onChange={(e) => setDisabledPage(e.target.checked)}
            disabled={pending}
            className="mt-0.5"
          />
          <span className="flex flex-col gap-0.5">
            Start disabled: show a &ldquo;site is disabled&rdquo; page
            <span className="text-fu-muted text-xs">
              Visitors get a 503 page saying the site is switched off. The files and routes are
              kept; enable the site from its page later.
            </span>
          </span>
        </label>
      </fieldset>

      {/* Files and PHP: only a static or PHP site serves a folder. */}
      {!isProxy && (
        <section aria-labelledby={`${id}-files-heading`} className="flex flex-col gap-3">
          <h3 id={`${id}-files-heading`} className="text-sm font-semibold">
            Files
          </h3>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${id}-root`}>Folder</Label>
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                id={`${id}-root`}
                value={root}
                onChange={(e) => setRoot(e.target.value)}
                placeholder={`/www/services/sites/${names[0] ?? "example.com"}`}
                autoComplete="off"
                spellCheck={false}
                aria-invalid={field === "root"}
                aria-describedby={describedBy("root", "hint")}
              />
              <Button type="button" variant="outline" onClick={() => setPicking(true)}>
                Browse…
              </Button>
            </div>
            <FolderPicker
              open={picking}
              onOpenChange={setPicking}
              start={root.trim() || undefined}
              onPick={setRoot}
            />
            <p id={`${id}-root-hint`} className="text-fu-muted text-xs">
              Leave empty to use the folder shown. It is created with a placeholder page if it does
              not exist, and must be inside /www/services/sites or a folder allowed on the Settings
              page under Sites.
            </p>
            {fieldError("root")}
          </div>
        </section>
      )}

      {/* PHP: only a static or PHP site may run it. */}
      {!isProxy && (
        <section aria-labelledby={`${id}-php-heading`} className="flex flex-col gap-3">
          <h3 id={`${id}-php-heading`} className="text-sm font-semibold">
            PHP
          </h3>
          <label className="flex items-start gap-2 text-sm">
            <input
              type="checkbox"
              checked={phpOn}
              onChange={(e) => setPHPOn(e.target.checked)}
              className="mt-0.5"
            />
            <span className="flex flex-col gap-0.5">
              Run PHP on this site
              <span className="text-fu-muted text-xs">
                Scripts in the folder are run by PHP-FPM. The site may still proxy subpaths.
              </span>
            </span>
          </label>

          {noPHPInstalled && (
            <p role="status" className="text-sm">
              No PHP version is installed yet. Install one on the PHP page, then come back.
            </p>
          )}

          {hasPHP && (
            <div className="flex flex-col gap-3">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor={`${id}-php_version`}>PHP version</Label>
                <Select
                  id={`${id}-php_version`}
                  value={phpVersion}
                  onChange={(e) => setPHPVersion(e.target.value)}
                  aria-invalid={field === "php_version"}
                  aria-describedby={describedBy("php_version")}
                >
                  {phpVersions.map((v) => (
                    <option key={v} value={v}>
                      PHP {v}
                    </option>
                  ))}
                </Select>
                {fieldError("php_version")}
              </div>
              <label className="flex items-start gap-2 text-sm">
                <input
                  type="checkbox"
                  checked={phpinfo}
                  onChange={(e) => setPHPInfo(e.target.checked)}
                  className="mt-0.5"
                />
                <span className="flex flex-col gap-0.5">
                  Start with a phpinfo() page
                  <span className="text-fu-muted text-xs">
                    It shows visitors the server&apos;s whole PHP setup. Use it to check the site works,
                    then delete index.php.
                  </span>
                </span>
              </label>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor={`${id}-rewrite`}>URL rewrite</Label>
                <Select
                  id={`${id}-rewrite`}
                  value={rewrite}
                  onChange={(e) => setRewrite(e.target.value as SiteRewrite)}
                >
                  <option value="">None (generic front controller)</option>
                  <option value="laravel">Laravel</option>
                  <option value="wordpress">WordPress</option>
                </Select>
                <p className="text-fu-muted text-xs">
                  Sends a request for a file that does not exist to index.php with the app&apos;s query
                  string. You can change it later on the site&apos;s URL Rewrite tab.
                </p>
                {fieldError("rewrite")}
              </div>
            </div>
          )}
        </section>
      )}

      {/* Reverse proxy: one row per subpath, or for a reverse-proxy site, one row for the whole site. */}
      <section aria-labelledby={`${id}-proxy-heading`} className="flex flex-col gap-3">
        <div className="flex flex-col gap-1">
          <h3 id={`${id}-proxy-heading`} className="text-sm font-semibold">
            Reverse proxy
          </h3>
          <p className="text-fu-muted text-xs">
            {isProxy ? (
              <>
                Send requests to an app or another server. Start with <code translate="no">/</code> to
                send the whole site, or add a route such as <code translate="no">/api</code>.
              </>
            ) : (
              <>
                Optional. Send a subpath, such as <code translate="no">/api</code>, to an app or another
                server while the rest of the site is served normally.
              </>
            )}
          </p>
        </div>
        {apps.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {apps.map((a) => (
              <Button
                key={a.name}
                type="button"
                variant="outline"
                size="sm"
                onClick={() => addAppRoute(a.proxy_url)}
                disabled={pending}
              >
                {a.name}
              </Button>
            ))}
          </div>
        )}
        <ProxyRouteEditor
          routes={routes}
          onChange={setRoutes}
          error={error}
          disabled={pending}
          id={`${id}-routes`}
          newRoute={() => (isProxy && routes.length === 0 ? proxyRootDraft() : newRouteDraft(isProxy ? "http://" : ""))}
        />
      </section>

      {field === null && <ApplyError error={error} fallback="The site could not be created." />}

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel}>
          Cancel
        </Button>
        <Button
          type="submit"
          disabled={pending || names.length === 0 || noPHPInstalled || (isProxy && draftRoutes.length === 0)}
        >
          {pending ? "Creating…" : "Create site"}
        </Button>
      </DialogFooter>
    </form>
  )
}

export function CreateSiteDialog({
  open,
  onOpenChange,
  onCreated,
  initial,
}: {
  initial?: { target: string }
  open: boolean
  onOpenChange: (open: boolean) => void
  onCreated: (domain: string) => void
}) {
  const create = useCreateSite()
  const php = usePHP()
  const appsList = (useApps().data ?? []).filter((a) => a.proxy_url !== "")
  const ready = (php.data?.versions ?? []).filter((v) => v.state === "ready").map((v) => v.version)

  const close = (next: boolean) => {
    if (!next) create.reset()
    onOpenChange(next)
  }

  // The certificate is asked for once the site exists; a refusal does not undo the site.
  const requestCert = (names: string[]) => {
    const [domain] = names
    api.issueSiteCert(domain, { method: "http01", names }).catch((err: unknown) => {
      toast.error(
        `The site was created, but its certificate could not be requested: ${err instanceof Error ? err.message : "unknown error"}`,
      )
    })
  }

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="max-h-[90dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Add a site</DialogTitle>
          <DialogDescription>
            Pick the type first, then fill in what the site needs. The panel writes the nginx
            configuration and checks it before nginx reloads; if nginx refuses it, nothing is changed.
          </DialogDescription>
        </DialogHeader>
        {/* Remounted on open, so a closed dialog does not reopen with old text. */}
        {open && (
          <CreateSiteForm
            // Remounted when the versions arrive, so the picker starts on one.
            key={ready.join(",")}
            initial={initial}
            phpVersions={ready}
            apps={appsList}
            pending={create.isPending}
            error={create.error}
            onCancel={() => close(false)}
            onSubmit={(input, options) =>
              create.mutate(input, {
                onSuccess: () => {
                  close(false)
                  if (options.autoSSL) requestCert([input.domain, ...input.aliases])
                  onCreated(input.domain)
                },
              })
            }
          />
        )}
      </DialogContent>
    </Dialog>
  )
}
