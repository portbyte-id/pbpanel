import { useState } from "react"

import { fmErrorText } from "@/components/fm/FMShared"
import { Icon } from "@/components/ingot/icons"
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
import { api, type FMShare } from "@/lib/api"

const DAY = 86_400

/** The link as a visitor opens it: on the name this panel was reached by. */
export function shareUrl(token: string): string {
  return `${window.location.origin}/s/${token}`
}

/** Copies one link; the label says whether it worked. */
export function CopyLinkButton({ token, name }: { token: string; name: string }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle")
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(shareUrl(token))
      setState("copied")
    } catch {
      setState("failed")
    }
  }
  return (
    <Button
      type="button"
      size="sm"
      variant="outline"
      onClick={() => void copy()}
      aria-label={`Copy link to ${name}`}
    >
      <Icon name="copy" aria-hidden="true" />
      {state === "copied" ? "Copied" : state === "failed" ? "Copy failed" : "Copy"}
    </Button>
  )
}

/** Makes a public link to one file and shows it. */
export function ShareDialog({
  path,
  onOpenChange,
}: {
  path: string
  onOpenChange: (open: boolean) => void
}) {
  const [expiresIn, setExpiresIn] = useState(7 * DAY)
  const [share, setShare] = useState<FMShare | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const name = path.slice(path.lastIndexOf("/") + 1)

  const create = async () => {
    setBusy(true)
    setError(null)
    try {
      setShare(await api.fmShareCreate(path, expiresIn))
    } catch (err) {
      setError(fmErrorText(err, "The link could not be created."))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Share {name}</DialogTitle>
          <DialogDescription>
            Anyone who has the link can download this file without signing in.
          </DialogDescription>
        </DialogHeader>
        <form
          className="flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            void create()
          }}
        >
          {share === null ? (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="fm-share-expiry">Link expires</Label>
              <Select
                id="fm-share-expiry"
                value={String(expiresIn)}
                onChange={(e) => setExpiresIn(Number(e.target.value))}
              >
                <option value={3600}>In 1 hour</option>
                <option value={DAY}>In 1 day</option>
                <option value={7 * DAY}>In 7 days</option>
                <option value={30 * DAY}>In 30 days</option>
                <option value={0}>Never</option>
              </Select>
            </div>
          ) : (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="fm-share-url">Public link</Label>
              <div className="flex items-center gap-2">
                <Input
                  id="fm-share-url"
                  readOnly
                  value={shareUrl(share.token)}
                  onFocus={(e) => e.currentTarget.select()}
                  className="font-mono text-xs"
                />
                <CopyLinkButton token={share.token} name={name} />
              </div>
              <p className="text-muted-foreground text-xs">
                {share.expires_at === ""
                  ? "This link does not expire."
                  : `Expires ${new Date(share.expires_at).toLocaleString()}.`}{" "}
                Revoke it from the Shared links tab.
              </p>
            </div>
          )}
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              {share === null ? "Cancel" : "Done"}
            </Button>
            {share === null && (
              <Button type="submit" disabled={busy}>
                {busy ? "Creating…" : "Create link"}
              </Button>
            )}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
