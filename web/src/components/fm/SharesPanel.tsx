import { useEffect, useState } from "react"

import { ConfirmDialog } from "@/components/fm/FMDialogs"
import { fmErrorText } from "@/components/fm/FMShared"
import { CopyLinkButton } from "@/components/fm/ShareDialog"
import { Button } from "@/components/ui/button"
import { SkeletonRows } from "@/components/ui/skeleton"
import { api, type FMShare } from "@/lib/api"

/** The live public links: copy one again, or revoke it. */
export function SharesPanel() {
  const [shares, setShares] = useState<FMShare[] | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [revoking, setRevoking] = useState<FMShare | null>(null)
  const [busy, setBusy] = useState(false)

  const reload = () => {
    api
      .fmShares()
      .then((list) => {
        setShares(list)
        setLoadError(null)
      })
      .catch((err) => {
        setLoadError(fmErrorText(err, "The shared links could not be loaded."))
      })
  }

  useEffect(reload, [])

  const revoke = async (share: FMShare) => {
    setBusy(true)
    setError(null)
    try {
      await api.fmShareRevoke(share.id)
      reload()
    } catch (err) {
      setError(fmErrorText(err, "The link could not be revoked."))
    } finally {
      setRevoking(null)
      setBusy(false)
    }
  }

  if (loadError) {
    return (
      <p role="alert" className="text-destructive text-sm">
        {loadError}
      </p>
    )
  }
  if (shares === null) {
    return <SkeletonRows label="Loading the shared links…" />
  }

  return (
    <div className="flex flex-col gap-3">
      <p className="text-muted-foreground text-sm">
        {shares.length === 0
          ? "No files are shared. Use Share link in a file's menu to make a public link."
          : `${shares.length} public link${shares.length === 1 ? "" : "s"}. Anyone with a link can download its file.`}
      </p>

      {error && (
        <p role="alert" className="text-destructive text-sm">
          {error}
        </p>
      )}

      {shares.length > 0 && (
        <div className="overflow-x-auto rounded-fu-sm border">
          <table className="w-full text-sm">
            <thead className="bg-muted/50 text-muted-foreground text-left text-xs">
              <tr>
                <th scope="col" className="px-3 py-2 font-medium">File</th>
                <th scope="col" className="px-3 py-2 font-medium">Expires</th>
                <th scope="col" className="px-3 py-2 font-medium">Downloads</th>
                <th scope="col" className="px-3 py-2 font-medium">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody className="divide-border divide-y">
              {shares.map((share) => (
                <tr key={share.id}>
                  <td className="px-3 py-2 font-mono text-xs break-all">{share.path}</td>
                  <td className="px-3 py-2 whitespace-nowrap">
                    {share.expires_at === ""
                      ? "Never"
                      : new Date(share.expires_at).toLocaleString()}
                  </td>
                  <td className="px-3 py-2 whitespace-nowrap">
                    {share.downloads}
                    {share.last_download_at !== "" && (
                      <span className="text-muted-foreground text-xs">
                        {" "}
                        · last {new Date(share.last_download_at).toLocaleString()}
                      </span>
                    )}
                  </td>
                  <td className="px-3 py-2">
                    <div className="flex justify-end gap-2">
                      {share.token !== "" && (
                        <CopyLinkButton token={share.token} name={share.path} />
                      )}
                      <Button
                        size="sm"
                        variant="destructive"
                        disabled={busy}
                        onClick={() => setRevoking(share)}
                        aria-label={`Revoke link to ${share.path}`}
                      >
                        Revoke
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {revoking !== null && (
        <ConfirmDialog
          title="Revoke link?"
          description={`The link to ${revoking.path} stops working at once. The file is not touched.`}
          actionLabel="Revoke"
          busy={busy}
          error={null}
          onConfirm={() => void revoke(revoking)}
          onOpenChange={(open) => !open && setRevoking(null)}
        />
      )}
    </div>
  )
}
