import { useNavigate } from "@tanstack/react-router"
import { useState } from "react"

import { Icon, type IconName } from "@/components/ingot/icons"
import { PasswordDialog } from "@/components/PasswordDialog"
import { UsernameDialog } from "@/components/UsernameDialog"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { useLogout } from "@/lib/queries"
import { useTheme, type ThemeMode } from "@/lib/theme"
import { cn } from "@/lib/utils"

const THEMES: { mode: ThemeMode; label: string; icon: IconName }[] = [
  { mode: "system", label: "System", icon: "monitor" },
  { mode: "light", label: "Light", icon: "sun" },
  { mode: "dark", label: "Dark", icon: "moon" },
]

/**
 * The header's account control. One button opens an account dialog (appearance,
 * change username, change password, sign out) so the header stays one row high.
 */
export function UserMenu({ username }: { username: string }) {
  const navigate = useNavigate()
  const logout = useLogout()
  const [theme, setTheme] = useTheme()
  const [accountOpen, setAccountOpen] = useState(false)
  const [usernameOpen, setUsernameOpen] = useState(false)
  const [passwordOpen, setPasswordOpen] = useState(false)

  const signOut = () => {
    logout.mutate(undefined, {
      onSettled: () => {
        void navigate({ to: "/login", replace: true })
      },
    })
  }

  return (
    <>
      <button
        type="button"
        onClick={() => setAccountOpen(true)}
        aria-label={`Account: ${username}`}
        className="border-fu-line-strong bg-fu-surface text-fu-ink hover:bg-fu-hover flex h-8 items-center gap-2 rounded-fu-sm border pr-3 pl-1.5 text-xs font-medium transition-colors"
      >
        <span className="bg-fu-accent-soft text-fu-accent-text grid size-5 place-items-center rounded-fu-xs">
          <Icon name="user" size={12} />
        </span>
        {username}
      </button>

      <Dialog open={accountOpen} onOpenChange={setAccountOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{username}</DialogTitle>
            <DialogDescription>Signed in to this panel.</DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-1.5">
            <p className="text-fu-muted text-xs font-medium">Appearance</p>
            <div role="radiogroup" aria-label="Theme" className="bg-fu-sunken border-fu-line grid grid-cols-3 gap-1 rounded-fu-sm border p-1">
              {THEMES.map(({ mode, label, icon }) => (
                <button
                  key={mode}
                  type="button"
                  role="radio"
                  aria-checked={theme === mode}
                  onClick={() => setTheme(mode)}
                  className={cn(
                    "flex h-8 items-center justify-center rounded-fu-xs text-xs font-medium transition-colors",
                    theme === mode ? "bg-fu-raised text-fu-ink shadow-fu-card" : "text-fu-muted hover:text-fu-ink",
                  )}
                >
                  <Icon name={icon} size={14} className="mr-1.5" />
                  {label}
                </button>
              ))}
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <Button
              variant="outline"
              className="justify-start"
              onClick={() => {
                setAccountOpen(false)
                setUsernameOpen(true)
              }}
            >
              <Icon name="edit" size={14} />
              Change username
            </Button>
            <Button
              variant="outline"
              className="justify-start"
              onClick={() => {
                setAccountOpen(false)
                setPasswordOpen(true)
              }}
            >
              <Icon name="key" size={14} />
              Change password
            </Button>
            <Button variant="outline" className="justify-start" onClick={signOut} disabled={logout.isPending}>
              <Icon name="logout" size={14} />
              Sign out
            </Button>
          </div>
        </DialogContent>
      </Dialog>

      <UsernameDialog username={username} open={usernameOpen} onOpenChange={setUsernameOpen} />
      <PasswordDialog open={passwordOpen} onOpenChange={setPasswordOpen} />
    </>
  )
}
