import { SkeletonRows } from "@/components/ui/skeleton"
import { useSearch } from "@tanstack/react-router"
import { useEffect, useMemo, useState } from "react"

import { Icon } from "@/components/ingot/icons"
import { AlertRules, ClearHistory } from "@/components/AlertRules"

import { PanelCertCard } from "@/components/PanelCert"
import { SettingField } from "@/components/SettingsField"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { ApiError, type SettingKey, type SettingsResponse, type SettingWrite } from "@/lib/api"
import { useSaveSettings, useSettings } from "@/lib/queries"

/** The one tab that is not a registry group: the panel's own certificate. */
const PANEL_CERT_TAB = "Panel certificate"

/** The registry group that holds the `metrics.*` keys; the history tools sit under it. */
const METRICS_GROUP = "Metrics"

/**
 * The Settings page, generated from the registry.
 *
 * Nothing here knows the name of a setting. The page renders whatever groups
 * and keys `GET /api/settings` returns, in the registry's order, and sends back
 * only the keys whose draft differs from the value in effect.
 */
export function SettingsPage() {
  const { data, isPending, error: loadError } = useSettings()
  const save = useSaveSettings()

  const [draft, setDraft] = useState<Record<string, string>>({})
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const [savedAt, setSavedAt] = useState<number | null>(null)
  const [tab, setTab] = useState<string | null>(null)
  const { tab: tabParam } = useSearch({ strict: false }) as { tab?: string }

  const effective = useMemo(() => valuesOf(data), [data])

  // A save replaces the server state, so the draft follows it. This also runs
  // on first load, which is what fills the form.
  useEffect(() => {
    setDraft(effective)
  }, [effective])

  const dirty = useMemo(
    () =>
      Object.entries(draft)
        .filter(([name, value]) => effective[name] !== undefined && effective[name] !== value)
        .map(([name, value]) => ({ name, value })),
    [draft, effective],
  )

  const submit = () => {
    if (dirty.length === 0) return
    setFieldErrors({})
    save.mutate(dirty as SettingWrite[], {
      onSuccess: (saved) => {
        // A replaced secret comes back as the same mask, so `effective` may not
        // change; reset the draft here or the typed secret stays in the form.
        setDraft(valuesOf(saved))
        setSavedAt(Date.now())
      },
      onError: (err) => {
        const mapped = mapSettingError(err, dirty)
        setFieldErrors(mapped.fieldErrors)
        // The failing key may sit in a tab that is not showing: go to it.
        const bad = Object.keys(mapped.fieldErrors)[0]
        const owner = data?.groups.find((g) => g.keys.some((k) => k.name === bad))
        if (owner) setTab(owner.name)
      },
    })
  }

  if (isPending) {
    return <SkeletonRows label="Loading settings…" />
  }
  if (loadError) {
    return (
      <p role="alert" className="text-sm text-fu-negative-text">
        {loadError instanceof ApiError ? loadError.detail : "Settings could not be loaded."}
      </p>
    )
  }

  // An error the API did not attribute to one key is shown once, above the form.
  const generalError =
    save.error && Object.keys(fieldErrors).length === 0
      ? save.error instanceof ApiError
        ? save.error.detail
        : "The settings could not be saved."
      : null

  const fromLink = [...(data?.groups ?? []).map((g) => g.name), PANEL_CERT_TAB].find((n) => n === tabParam)
  const activeTab = tab ?? fromLink ?? data?.groups[0]?.name ?? PANEL_CERT_TAB

  return (
    <div className="mx-auto flex w-full flex-col gap-4">
      {(
        <Tabs value={activeTab} onValueChange={setTab} className="gap-3">
          <TabsList className="flex-wrap">
            {(data?.groups ?? []).map((group) => {
              const unsaved = group.keys.some((k) => dirty.some((d) => d.name === k.name))
              return (
                <TabsTrigger key={group.name} value={group.name}>
                  {group.name}
                  {unsaved && (
                    <span className="ml-1.5 inline-flex text-fu-warning-text" role="img" aria-label="unsaved changes">
                      <Icon name="edit" size={13} />
                    </span>
                  )}
                </TabsTrigger>
              )
            })}
            <TabsTrigger value={PANEL_CERT_TAB}>{PANEL_CERT_TAB}</TabsTrigger>
          </TabsList>
          {(data?.groups ?? []).map((group) => (
            <TabsContent key={group.name} value={group.name}>
              <Card>
                <CardHeader>
                  <CardTitle>{group.name}</CardTitle>
                </CardHeader>
                <CardContent className="divide-border divide-y">
                  {group.keys.map((key: SettingKey) => (
                    <SettingField
                      key={key.name}
                      setting={key}
                      value={draft[key.name] ?? key.value}
                      error={fieldErrors[key.name]}
                      onChange={(value) => {
                        setDraft((prev) => ({ ...prev, [key.name]: value }))
                        setSavedAt(null)
                      }}
                    />
                  ))}
                </CardContent>
              </Card>
              {group.name === METRICS_GROUP && (
                <div className="mt-3 flex flex-col gap-3">
                  <ClearHistory />
                  <AlertRules />
                </div>
              )}
            </TabsContent>
          ))}
          <TabsContent value={PANEL_CERT_TAB}>
            <PanelCertCard />
          </TabsContent>
        </Tabs>
      )}

      {generalError && (
        <p role="alert" className="text-sm text-fu-negative-text">
          {generalError}
        </p>
      )}

      <div
        className={
          activeTab === PANEL_CERT_TAB
            ? "hidden"
            : "bg-background/95 border-border sticky bottom-0 z-10 -mx-1 flex items-center gap-3 border-t px-1 py-3 backdrop-blur"
        }
      >
        <Button onClick={submit} disabled={dirty.length === 0 || save.isPending}>
          {save.isPending ? "Saving…" : "Save changes"}
        </Button>
        <Button
          variant="outline"
          onClick={() => {
            setDraft(effective)
            setFieldErrors({})
            save.reset()
            setSavedAt(null)
          }}
          disabled={dirty.length === 0 && Object.keys(fieldErrors).length === 0}
        >
          Discard
        </Button>
        <span className="text-muted-foreground text-xs" aria-live="polite">
          {savedAt !== null
            ? "Saved."
            : dirty.length > 0
              ? `${dirty.length} change${dirty.length === 1 ? "" : "s"} not saved`
              : ""}
        </span>
      </div>
    </div>
  )
}

/** The values in effect by setting name. */
function valuesOf(settings: SettingsResponse | undefined): Record<string, string> {
  const out: Record<string, string> = {}
  for (const group of settings?.groups ?? []) {
    for (const key of group.keys) out[key.name] = key.value
  }
  return out
}

/**
 * Maps a save failure to the row it belongs to.
 *
 * The server rejects the first bad value and says which one: the detail reads
 * `settings[3] (login.max_attempts): <reason>`. The index is in the list this
 * page sent, so it names the key the operator has to fix; anything that does
 * not match that shape stays a form-level error.
 */
export function mapSettingError(
  err: unknown,
  writes: SettingWrite[],
): { fieldErrors: Record<string, string> } {
  const fieldErrors: Record<string, string> = {}
  if (!(err instanceof ApiError) || err.code !== "invalid_setting") {
    return { fieldErrors }
  }

  const match = /^settings\[(\d+)\] \(([^)]+)\): (.*)$/.exec(err.detail)
  if (!match) return { fieldErrors }

  const index = Number.parseInt(match[1], 10)
  const name = writes[index]?.name ?? match[2]
  fieldErrors[name] = match[3]
  return { fieldErrors }
}
