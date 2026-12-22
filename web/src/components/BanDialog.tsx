import { useId, useState } from "react"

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
import { ApiError } from "@/lib/api"
import { useAddBan } from "@/lib/queries"

/** The lengths offered for a manual ban and for extending one; 0 is permanent. */
export const BAN_LENGTHS: ReadonlyArray<{ seconds: number; label: string }> = [
  { seconds: 3_600, label: "1 hour" },
  { seconds: 86_400, label: "1 day" },
  { seconds: 604_800, label: "7 days" },
  { seconds: 2_592_000, label: "30 days" },
]

/**
 * Bans one address by hand. `address` prefills it; the dialog is mounted only
 * while open, so every opening starts clean.
 */
export function BanDialog({ address = "", onClose }: { address?: string; onClose: () => void }) {
  const id = useId()
  const add = useAddBan()
  const [addr, setAddr] = useState(address)
  const [length, setLength] = useState("86400")
  const [reason, setReason] = useState("")
  const error = add.error
    ? (add.error instanceof ApiError && add.error.detail) || "The address could not be banned."
    : null

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const seconds = Number(length)
    add.mutate(
      {
        addr: addr.trim(),
        ...(seconds === 0 ? { permanent: true } : { durationSeconds: seconds }),
        ...(reason.trim() === "" ? {} : { reason: reason.trim() }),
      },
      { onSuccess: onClose },
    )
  }

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Ban an address</DialogTitle>
          <DialogDescription>
            Every connection from it is dropped, including ones already open.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${id}-addr`}>Address or CIDR</Label>
            <Input
              id={`${id}-addr`}
              value={addr}
              onChange={(e) => setAddr(e.target.value)}
              placeholder="198.51.100.7…"
              autoComplete="off"
              spellCheck={false}
              aria-invalid={error !== null}
              aria-describedby={error ? `${id}-error` : undefined}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${id}-length`}>Length</Label>
            <Select id={`${id}-length`} value={length} onChange={(e) => setLength(e.target.value)}>
              {BAN_LENGTHS.map((l) => (
                <option key={l.seconds} value={l.seconds}>
                  {l.label}
                </option>
              ))}
              <option value="0">Permanent</option>
            </Select>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${id}-reason`}>Reason</Label>
            <Input
              id={`${id}-reason`}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              autoComplete="off"
            />
          </div>
          {error && (
            <p id={`${id}-error`} role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" variant="destructive" disabled={add.isPending || addr.trim() === ""}>
              {add.isPending ? "Banning…" : "Ban address"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
